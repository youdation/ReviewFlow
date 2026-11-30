package review

import (
	"strings"
	"testing"
)

func TestParseAIResultWithFence(t *testing.T) {
	content := "下面是结果：\n```json\n{\"summary\":\"整体不错\",\"findings\":[{\"severity\":\"MUST FIX\",\"title\":\"空指针\",\"detail\":\"可能 panic\",\"file\":\"a.go\",\"line\":42}]}\n```\n谢谢"
	result, err := parseAIResult(content)
	if err != nil {
		t.Fatalf("parseAIResult 失败: %v", err)
	}
	if result.Summary != "整体不错" || len(result.Findings) != 1 {
		t.Fatalf("解析结果错误: %+v", result)
	}

	findings := toFindings(result)
	if len(findings) != 1 || findings[0].Severity != Blocker || findings[0].Line != 42 {
		t.Fatalf("标准化结果错误: %+v", findings)
	}
}

func TestToFindingsLimitsAndAliases(t *testing.T) {
	result := &AIResult{
		Findings: []AIFinding{
			{Severity: "optional", Title: "小问题", Line: float64(3)},
			{Severity: "Question", Title: "确认一下", Line: "7"},
			{Severity: "blocker", Title: "  ", Line: 1}, // 空标题应丢弃
			{Severity: "nit", Title: strings.Repeat("长", 300), Detail: strings.Repeat("细", 900)},
		},
	}
	got := toFindings(result)
	if len(got) != 3 {
		t.Fatalf("got %d findings, want 3", len(got))
	}
	if got[0].Severity != Nit || got[0].Line != 3 {
		t.Errorf("第一项: %+v", got[0])
	}
	if got[1].Severity != Question || got[1].Line != 7 {
		t.Errorf("第二项: %+v", got[1])
	}
	if len([]rune(got[2].Title)) > 210 || !strings.HasPrefix(got[2].Title, strings.Repeat("长", 200)) {
		t.Errorf("标题截断失败: %+v", got[2])
	}
	if len([]rune(got[2].Detail)) > 810 || !strings.HasPrefix(got[2].Detail, strings.Repeat("细", 800)) {
		t.Errorf("详情截断失败: %+v", got[2])
	}
}

func TestNormalizeSeverity(t *testing.T) {
	cases := map[string]Severity{
		"MUST FIX":   Blocker,
		"optional":   Nit,
		"question":   Question,
		"unknown":    Suggestion,
		"suggestion": Suggestion,
	}
	for in, want := range cases {
		if got := NormalizeSeverity(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
