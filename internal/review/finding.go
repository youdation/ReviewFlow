package review

import (
	"fmt"
	"strings"
)

// Severity 是评论优先级，与团队实践中的前缀一一对应。
type Severity string

const (
	Blocker    Severity = "BLOCKER"
	Suggestion Severity = "SUGGESTION"
	Nit        Severity = "NIT"
	Question   Severity = "QUESTION"
)

// Finding 是一条审查意见。File/Line 非空且有效时会作为行内评论发出。
type Finding struct {
	Severity   Severity
	Title      string
	Detail     string
	File       string
	Line       int
	Suggestion string
	Source     string // static / ai
}

// NormalizeSeverity 把 AI 可能输出的各种别名收敛到四种标准级别。
func NormalizeSeverity(raw string) Severity {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "BLOCKER", "MUST FIX", "MUST_FIX", "CRITICAL", "严重":
		return Blocker
	case "NIT", "OPTIONAL", "MINOR", "风格":
		return Nit
	case "QUESTION", "疑问":
		return Question
	default:
		return Suggestion
	}
}

// Body 渲染成 GitLab Markdown 评论。
func (f Finding) Body() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** — %s\n\n", f.Severity, f.Title)
	if f.Detail != "" {
		b.WriteString(f.Detail)
		b.WriteString("\n")
	}
	if f.Suggestion != "" {
		b.WriteString("\n**建议**：\n```text\n")
		b.WriteString(f.Suggestion)
		b.WriteString("\n```\n")
	}
	fmt.Fprintf(&b, "\n<!-- reviewflow:finding:%s -->", f.Source)
	return b.String()
}

// SummaryItem 是 Checklist 中的一项检查结果。
type SummaryItem struct {
	Name    string
	Pass    bool
	Message string
}
