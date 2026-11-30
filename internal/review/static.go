package review

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"reviewflow/internal/provider"
)

// Stats 是 diff 的统计信息。
type Stats struct {
	Files    int
	Added    int
	Deleted  int
	HasTests bool
}

// StaticResult 是无需 AI 即可确定性得到的检查结果。
type StaticResult struct {
	Findings []Finding
	Summary  []SummaryItem
	Stats    Stats
}

type debugPattern struct {
	name string
	re   *regexp.Regexp
}

var (
	hunkHeaderRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)
	issueRe      = regexp.MustCompile(`(?i)(#\d+|/issues/\d+)`)
	whyRe        = regexp.MustCompile(`(?i)(why|背景|为什么|动机|原因|motivation)`)
	whatRe       = regexp.MustCompile(`(?i)(what|改动|变更|做了什么|内容)`)
	testRe       = regexp.MustCompile(`(?i)(how\s*to\s*test|如何验证|验证步骤|测试步骤|测试方法)`)
	testFileRe   = regexp.MustCompile(`(?i)(_test\.|\.test\.|\.spec\.|(^|/)tests?/|(^|/)spec/)`)

	debugPatterns = []debugPattern{
		{"console.log", regexp.MustCompile(`console\.log\s*\(`)},
		{"debugger", regexp.MustCompile(`\bdebugger\s*;`)},
		{"fmt.Println/Printf", regexp.MustCompile(`\bfmt\.(Print|Printf|Println)\s*\(`)},
		{"print/println", regexp.MustCompile(`\bprint(?:ln)?\s*\(`)},
		{"pdb breakpoint", regexp.MustCompile(`\bpdb\.set_trace\s*\(`)},
	}

	secretPatterns = []struct {
		name string
		re   *regexp.Regexp
	}{
		{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
		{"aws access key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
		{"hardcoded credential", regexp.MustCompile(`(?i)(api[_-]?key|secret|password|passwd|token)\s*:?=\s*["'][^"']{8,}["']`)},
	}
)

// DiffLine 表示 diff 中一个新增行及其在新文件中的行号。
type DiffLine struct {
	Path    string
	Line    int
	Content string
}

// ParseDiffLines 从 unified diff 中提取新增行及行号。
// GitLab 返回的 diff 带 @@ -x,y +a,b @@ 头，行号从此推进。
func ParseDiffLines(diff string) []DiffLine {
	var out []DiffLine
	path := ""
	line := 0

	for _, raw := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(raw, "+++ "):
			p := strings.TrimSpace(strings.TrimPrefix(raw, "+++ "))
			if p != "/dev/null" {
				path = strings.TrimPrefix(p, "b/")
			}
		case strings.HasPrefix(raw, "@@"):
			if m := hunkHeaderRe.FindStringSubmatch(raw); m != nil {
				line, _ = strconv.Atoi(m[1])
			}
		case strings.HasPrefix(raw, "\\"): // "\ No newline at end of file"
			continue
		case strings.HasPrefix(raw, "+"):
			out = append(out, DiffLine{Path: path, Line: line, Content: strings.TrimPrefix(raw, "+")})
			line++
		case strings.HasPrefix(raw, "-"):
			// 删除行不推进新文件行号。
		default:
			line++
		}
	}
	return out
}

func diffStats(mr *provider.ReviewTarget) Stats {
	stats := Stats{Files: len(mr.Changes)}
	for _, c := range mr.Changes {
		if testFileRe.MatchString(c.NewPath) || testFileRe.MatchString(c.OldPath) {
			stats.HasTests = true
		}
		for _, raw := range strings.Split(c.Diff, "\n") {
			switch {
			case strings.HasPrefix(raw, "+++"), strings.HasPrefix(raw, "---"):
				continue
			case strings.HasPrefix(raw, "+"):
				stats.Added++
			case strings.HasPrefix(raw, "-"):
				stats.Deleted++
			}
		}
	}
	return stats
}

func checkDescription(desc string) []string {
	missing := make([]string, 0, 3)
	if whyRe.FindString(desc) == "" {
		missing = append(missing, "Why（为什么做）")
	}
	if whatRe.FindString(desc) == "" {
		missing = append(missing, "What（改了什么）")
	}
	if testRe.FindString(desc) == "" {
		missing = append(missing, "How to test（如何验证）")
	}
	return missing
}

// RunStaticChecks 执行基于规则和 diff 的确定性检查。
func RunStaticChecks(mr *provider.ReviewTarget, maxDiffLines int, ciStatus string) StaticResult {
	result := StaticResult{Stats: diffStats(mr)}
	total := result.Stats.Added + result.Stats.Deleted

	// 1. 描述完整性。
	missing := checkDescription(mr.Description)
	if len(missing) == 0 {
		result.Summary = append(result.Summary, SummaryItem{"MR 描述完整（Why/What/How to test）", true, ""})
	} else {
		result.Summary = append(result.Summary, SummaryItem{"MR 描述完整（Why/What/How to test）", false, "缺少 " + strings.Join(missing, "、")})
		result.Findings = append(result.Findings, Finding{
			Severity:   Suggestion,
			Title:      "MR 描述不完整",
			Detail:     "描述中缺少：" + strings.Join(missing, "、") + "。完整描述能显著加快审查速度。",
			Suggestion: "补充 Why（动机）、What（改动内容）、How to test（验证步骤/截图/测试数据）。",
			Source:     "static",
		})
	}

	// 2. 关联 Issue。
	linked := issueRe.MatchString(mr.Description)
	result.Summary = append(result.Summary, SummaryItem{"关联 Issue", linked, map[bool]string{true: "", false: "未发现 #123 或 /issues/123 引用"}[linked]})
	if !linked {
		result.Findings = append(result.Findings, Finding{
			Severity: Question,
			Title:    "未关联 Issue",
			Detail:   "描述中没有发现 Issue 引用，变更背景和验收标准可能难以追溯。",
			Source:   "static",
		})
	}

	// 3. 变更量：聚焦的小 MR 更容易被充分审查。
	sizeOK := total <= maxDiffLines
	result.Summary = append(result.Summary, SummaryItem{
		fmt.Sprintf("变更量 ≤ %d 行", maxDiffLines),
		sizeOK,
		fmt.Sprintf("实际 +%d/-%d，共 %d 行，涉及 %d 个文件", result.Stats.Added, result.Stats.Deleted, total, result.Stats.Files),
	})
	if !sizeOK {
		result.Findings = append(result.Findings, Finding{
			Severity:   Suggestion,
			Title:      "MR 过大，建议拆分",
			Detail:     fmt.Sprintf("本次变更 %d 行（+%d/-%d），超过建议的 %d 行。过大的 MR 会明显降低审查质量。", total, result.Stats.Added, result.Stats.Deleted, maxDiffLines),
			Suggestion: "按功能/修复/重构拆成多个小 MR，或使用 Feature Flag、Stacked MRs 分批交付。",
			Source:     "static",
		})
	}

	// 4. 测试文件是否同步变更。
	hasTests := result.Stats.HasTests || result.Stats.Added == 0
	result.Summary = append(result.Summary, SummaryItem{"包含测试变更", hasTests, map[bool]string{true: "", false: "修改了源码但未发现测试文件变更"}[hasTests]})
	if !hasTests {
		result.Findings = append(result.Findings, Finding{
			Severity:   Suggestion,
			Title:      "未发现测试文件变更",
			Detail:     "本次修改了代码但没有测试文件变更，请确认关键路径和边界情况已被覆盖。",
			Suggestion: "补充单元测试或集成测试，覆盖新增/修改的逻辑与边界条件。",
			Source:     "static",
		})
	}

	// 5~6. 逐新增行扫描调试代码与敏感信息。
	var added []DiffLine
	for _, c := range mr.Changes {
		added = append(added, ParseDiffLines(c.Diff)...)
	}

	debugCount, secretCount := 0, 0
	for _, l := range added {
		for _, p := range debugPatterns {
			if p.re.MatchString(l.Content) && debugCount < 10 {
				debugCount++
				result.Findings = append(result.Findings, Finding{
					Severity:   Suggestion,
					Title:      "疑似遗留调试代码",
					Detail:     fmt.Sprintf("%s:%d 命中 %s。", l.Path, l.Line, p.name),
					Suggestion: "提交前删除调试输出/断点。",
					File:       l.Path,
					Line:       l.Line,
					Source:     "static",
				})
				break
			}
		}
		for _, p := range secretPatterns {
			if p.re.MatchString(l.Content) && secretCount < 10 {
				secretCount++
				result.Findings = append(result.Findings, Finding{
					Severity:   Blocker,
					Title:      "疑似硬编码敏感信息",
					Detail:     fmt.Sprintf("%s:%d 命中 %s 规则，请确认是否为真实凭据。", l.Path, l.Line, p.name),
					Suggestion: "改用环境变量或密钥管理服务，并立即轮换可能泄露的凭据。",
					File:       l.Path,
					Line:       l.Line,
					Source:     "static",
				})
				break
			}
		}
	}
	result.Summary = append(result.Summary, SummaryItem{"无遗留调试代码", debugCount == 0, map[bool]string{true: "", false: fmt.Sprintf("发现 %d 处", debugCount)}[debugCount == 0]})
	result.Summary = append(result.Summary, SummaryItem{"无硬编码敏感信息", secretCount == 0, map[bool]string{true: "", false: fmt.Sprintf("发现 %d 处疑似凭据", secretCount)}[secretCount == 0]})

	// 7. CI 状态。
	ciOK := ciStatus == "success" || ciStatus == "unknown"
	ciMessage := map[string]string{
		"success": "流水线通过",
		"failed":  "流水线失败",
		"pending": "流水线仍在运行",
		"unknown": "未获取到流水线状态",
	}[ciStatus]
	if ciMessage == "" {
		ciMessage = "状态：" + ciStatus
	}
	result.Summary = append(result.Summary, SummaryItem{"CI 通过", ciOK, ciMessage})
	if ciStatus == "failed" {
		result.Findings = append(result.Findings, Finding{
			Severity: Blocker,
			Title:    "CI 未通过",
			Detail:   "流水线的至少一项检查失败，需修复后重新请求审查。",
			Source:   "static",
		})
	}

	return result
}
