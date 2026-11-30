package review

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"strings"

	"reviewflow/internal/provider"
	"reviewflow/internal/skills"
)

// Engine 编排一次审查：拉取 diff → 静态检查 + 技能 + AI → 写回平台。
type Engine struct {
	providers    map[string]provider.Provider
	ai           *AIClient
	maxDiffLines int
	skills       *skills.Registry
}

// NewEngine 创建审查引擎，providers 以平台名（gitlab / github）为键。
func NewEngine(providers map[string]provider.Provider, ai *AIClient, maxDiffLines int, skillRegistry *skills.Registry) *Engine {
	return &Engine{providers: providers, ai: ai, maxDiffLines: maxDiffLines, skills: skillRegistry}
}

// Review 审查指定平台的 MR/PR。同一 commit 重复触发会跳过，保证幂等。
func (e *Engine) Review(ctx context.Context, platform string, ref provider.Ref) error {
	p, ok := e.providers[platform]
	if !ok {
		return fmt.Errorf("未知平台 %q", platform)
	}

	target, err := p.Fetch(ctx, ref)
	if err != nil {
		return fmt.Errorf("获取 %s %s#%d 失败: %w", platform, ref.Project, ref.Number, err)
	}
	if target.Draft {
		log.Printf("[reviewflow] %s %s#%d 是 Draft，跳过自动审查", platform, ref.Project, ref.Number)
		return nil
	}

	sha := target.Key
	if sha == "" {
		sha = fallbackSHA(target)
	}
	marker := fmt.Sprintf("<!-- reviewflow:review:%s -->", sha)

	bodies, err := p.NoteBodies(ctx, ref)
	if err != nil {
		log.Printf("[reviewflow] 获取 %s %s#%d 评论失败，跳过幂等检查: %v", platform, ref.Project, ref.Number, err)
	} else {
		for _, body := range bodies {
			if strings.Contains(body, marker) {
				log.Printf("[reviewflow] %s %s#%d (sha=%s) 已审查过，跳过", platform, ref.Project, ref.Number, sha)
				return nil
			}
		}
	}

	ciStatus := "unknown"
	if status, err := p.Status(ctx, ref, target.HeadSHA); err != nil {
		log.Printf("[reviewflow] 获取 CI 状态失败: %v", err)
	} else {
		ciStatus = status
	}

	staticResult := RunStaticChecks(target, e.maxDiffLines, ciStatus)
	findings := append([]Finding(nil), staticResult.Findings...)

	paths := make([]string, 0, len(target.Changes))
	for _, c := range target.Changes {
		paths = append(paths, c.NewPath)
	}
	skillPrompt, skillNames := e.selectSkills(paths)

	var aiSummary string
	if e.ai.Enabled() {
		notes := make([]string, 0, len(staticResult.Summary))
		for _, item := range staticResult.Summary {
			if !item.Pass && item.Message != "" {
				notes = append(notes, item.Name+"："+item.Message)
			}
		}
		var diff strings.Builder
		for _, c := range target.Changes {
			fmt.Fprintf(&diff, "--- a/%s\n+++ b/%s\n%s\n", c.OldPath, c.NewPath, c.Diff)
		}
		result, err := e.ai.Review(ctx, AIInput{
			Title:       target.Title,
			Description: target.Description,
			Diff:        diff.String(),
			StaticNotes: notes,
			Skills:      skillPrompt,
		})
		if err != nil {
			log.Printf("[reviewflow] AI 审查失败，仅使用静态检查: %v", err)
			aiSummary = "AI 审查暂不可用：" + err.Error()
		} else {
			aiSummary = result.Summary
			findings = append(findings, toFindings(result)...)
		}
	}

	findings = dedupeFindings(findings)
	validateLines(findings, target.Changes)

	summaryBody := renderSummary(staticResult, aiSummary, findings, skillNames, marker)
	if err := p.Post(ctx, ref, summaryBody, nil); err != nil {
		return fmt.Errorf("发布审查总结失败: %w", err)
	}

	var errs []string
	for _, f := range findings {
		if err := p.Post(ctx, ref, f.Body(), positionFor(f, target)); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f.Title, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("部分评论发布失败: %s", strings.Join(errs, "; "))
	}
	log.Printf("[reviewflow] %s %s#%d 审查完成：%d 条意见", platform, ref.Project, ref.Number, len(findings))
	return nil
}

// selectSkills 根据变更文件选择技能并渲染为提示词片段。
func (e *Engine) selectSkills(paths []string) (string, []string) {
	if e.skills == nil {
		return "", nil
	}
	selected := e.skills.Select(skills.DetectLanguages(paths))
	return e.skills.Render(selected)
}

// validateLines 丢弃模型臆造的行号：只有 diff 中真实新增的 (文件, 行号) 才允许行内评论。
func validateLines(findings []Finding, changes []provider.Change) {
	valid := make(map[string]bool)
	for _, c := range changes {
		for _, l := range ParseDiffLines(c.Diff) {
			valid[fmt.Sprintf("%s:%d", l.Path, l.Line)] = true
		}
	}
	for i := range findings {
		if findings[i].File == "" || findings[i].Line <= 0 {
			findings[i].Line = 0
			continue
		}
		if !valid[fmt.Sprintf("%s:%d", findings[i].File, findings[i].Line)] {
			findings[i].File, findings[i].Line = "", 0
		}
	}
}

// positionFor 同时填充 GitLab 与 GitHub 的位置字段，由各 Provider 取用所需部分。
func positionFor(f Finding, target *provider.ReviewTarget) *provider.Position {
	if f.File == "" || f.Line <= 0 {
		return nil
	}
	return &provider.Position{
		BaseSHA:      target.Refs.BaseSHA,
		HeadSHA:      target.Refs.HeadSHA,
		StartSHA:     target.Refs.StartSHA,
		NewPath:      f.File,
		NewLine:      f.Line,
		PositionType: "text",
		CommitID:     target.HeadSHA,
		Path:         f.File,
		Line:         f.Line,
		Side:         "RIGHT",
	}
}

func dedupeFindings(findings []Finding) []Finding {
	seen := make(map[string]bool)
	out := make([]Finding, 0, len(findings))
	for _, f := range findings {
		key := fmt.Sprintf("%s|%s|%s|%d", f.Severity, f.Title, f.File, f.Line)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	return out
}

func renderSummary(result StaticResult, aiSummary string, findings []Finding, skillsUsed []string, marker string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### 🤖 ReviewFlow 自动检视\n\n> 自动审查仅作辅助，合并决定仍由人工 reviewer 负责。\n\n")
	fmt.Fprintf(&b, "**变更统计**：%d 个文件，+%d/-%d，共 %d 行\n\n",
		result.Stats.Files, result.Stats.Added, result.Stats.Deleted, result.Stats.Added+result.Stats.Deleted)

	counts := map[Severity]int{}
	for _, f := range findings {
		counts[f.Severity]++
	}
	fmt.Fprintf(&b, "**结果**：BLOCKER %d · SUGGESTION %d · NIT %d · Question %d\n\n",
		counts[Blocker], counts[Suggestion], counts[Nit], counts[Question])

	if aiSummary != "" {
		fmt.Fprintf(&b, "**AI 总结**：%s\n\n", strings.ReplaceAll(aiSummary, "\n", " "))
	}
	if len(skillsUsed) > 0 {
		fmt.Fprintf(&b, "**启用的审查技能**：%s\n\n", strings.Join(skillsUsed, "、"))
	}

	b.WriteString("| Checklist | 结果 | 说明 |\n| --- | --- | --- |\n")
	for _, item := range result.Summary {
		icon := "⚠️"
		if item.Pass {
			icon = "✅"
		}
		msg := strings.NewReplacer("|", "\\|", "\n", " ").Replace(item.Message)
		fmt.Fprintf(&b, "| %s | %s | %s |\n", strings.ReplaceAll(item.Name, "|", "\\|"), icon, msg)
	}
	fmt.Fprintf(&b, "\n共 %d 条意见，已按 thread 分别发布。\n\n%s", len(findings), marker)
	return b.String()
}

func fallbackSHA(target *provider.ReviewTarget) string {
	h := sha256.New()
	for _, c := range target.Changes {
		fmt.Fprintf(h, "%s%s%s", c.OldPath, c.NewPath, c.Diff)
	}
	return fmt.Sprintf("diff-%x", h.Sum(nil)[:8])
}
