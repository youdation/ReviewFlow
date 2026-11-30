package review

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"strings"

	"reviewflow/internal/gitlab"
	"reviewflow/internal/skills"
)

// Engine 编排一次 MR 审查：拉取 diff → 静态检查 + AI → 写回 GitLab。
type Engine struct {
	gl           *gitlab.Client
	ai           *AIClient
	maxDiffLines int
	skills       *skills.Registry
}

// NewEngine 创建审查引擎。
func NewEngine(gl *gitlab.Client, ai *AIClient, maxDiffLines int, skillRegistry *skills.Registry) *Engine {
	return &Engine{gl: gl, ai: ai, maxDiffLines: maxDiffLines, skills: skillRegistry}
}

// ReviewMR 审查指定 MR。重复对同一 commit 触发时会跳过，保证幂等。
func (e *Engine) ReviewMR(ctx context.Context, project string, iid int) error {
	mr, err := e.gl.GetMR(ctx, project, iid)
	if err != nil {
		return fmt.Errorf("获取 MR !%d 失败: %w", iid, err)
	}
	if mr.Draft || mr.WorkInProgress {
		log.Printf("[reviewflow] MR !%d 是 Draft/WIP，跳过自动审查", iid)
		return nil
	}

	sha := mr.DiffRefs.HeadSHA
	if sha == "" {
		sha = mr.SHA
	}
	if sha == "" {
		sha = fallbackSHA(mr)
	}
	marker := fmt.Sprintf("<!-- reviewflow:review:%s -->", sha)

	notes, err := e.gl.ListNotes(ctx, project, iid)
	if err != nil {
		log.Printf("[reviewflow] 获取 MR !%d 评论失败，跳过幂等检查: %v", iid, err)
	} else {
		for _, n := range notes {
			if !n.System && strings.Contains(n.Body, marker) {
				log.Printf("[reviewflow] MR !%d (sha=%s) 已审查过，跳过", iid, sha)
				return nil
			}
		}
	}

	ciStatus := "unknown"
	if status, err := e.gl.CommitStatus(ctx, project, sha); err != nil {
		log.Printf("[reviewflow] 获取 CI 状态失败: %v", err)
	} else {
		ciStatus = status
	}

	staticResult := RunStaticChecks(mr, e.maxDiffLines, ciStatus)
	findings := append([]Finding(nil), staticResult.Findings...)

	paths := make([]string, 0, len(mr.Changes))
	for _, c := range mr.Changes {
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
		for _, c := range mr.Changes {
			fmt.Fprintf(&diff, "--- a/%s\n+++ b/%s\n%s\n", c.OldPath, c.NewPath, c.Diff)
		}
		result, err := e.ai.Review(ctx, AIInput{
			Title:       mr.Title,
			Description: mr.Description,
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
	validateLines(findings, mr.Changes)

	summaryBody := renderSummary(staticResult, aiSummary, findings, skillNames, marker)
	if err := e.gl.CreateDiscussion(ctx, project, iid, summaryBody, nil); err != nil {
		return fmt.Errorf("发布审查总结失败: %w", err)
	}

	var errs []string
	for _, f := range findings {
		position := positionFor(f, mr.DiffRefs)
		if err := e.gl.CreateDiscussion(ctx, project, iid, f.Body(), position); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f.Title, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("部分评论发布失败: %s", strings.Join(errs, "; "))
	}
	log.Printf("[reviewflow] MR !%d 审查完成：%d 条意见", iid, len(findings))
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
func validateLines(findings []Finding, changes []gitlab.Change) {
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

func positionFor(f Finding, refs gitlab.DiffRefs) *gitlab.Position {
	if f.File == "" || f.Line <= 0 || refs.BaseSHA == "" || refs.HeadSHA == "" || refs.StartSHA == "" {
		return nil
	}
	return &gitlab.Position{
		BaseSHA:      refs.BaseSHA,
		HeadSHA:      refs.HeadSHA,
		StartSHA:     refs.StartSHA,
		NewPath:      f.File,
		NewLine:      f.Line,
		PositionType: "text",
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

func fallbackSHA(mr *gitlab.MRDetail) string {
	h := sha256.New()
	for _, c := range mr.Changes {
		fmt.Fprintf(h, "%s%s%s", c.OldPath, c.NewPath, c.Diff)
	}
	return fmt.Sprintf("diff-%x", h.Sum(nil)[:8])
}
