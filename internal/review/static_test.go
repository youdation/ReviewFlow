package review

import (
	"testing"

	"reviewflow/internal/provider"
)

func TestParseDiffLines(t *testing.T) {
	diff := "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n old\n-old\n+new line\n+debugger;\n"
	got := ParseDiffLines(diff)
	want := []DiffLine{
		{Path: "main.go", Line: 2, Content: "new line"},
		{Path: "main.go", Line: 3, Content: "debugger;"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCheckDescription(t *testing.T) {
	full := "Why: 修复登录问题。\nWhat: 改了校验逻辑。\nHow to test: 用错误密码登录。"
	if got := checkDescription(full); len(got) != 0 {
		t.Fatalf("完整描述不应缺字段，got %v", got)
	}
	if got := checkDescription("背景：历史原因。变更：新增字段。"); len(got) != 1 || got[0] != "How to test（如何验证）" {
		t.Fatalf("应只缺 How to test，got %v", got)
	}
}

func TestRunStaticChecks(t *testing.T) {
	mr := &provider.ReviewTarget{
		Description: "Why: 修复 bug。 What: 改了逻辑。",
		Changes: []provider.Change{
			{
				NewPath: "main.go",
				Diff:    "--- a/main.go\n+++ b/main.go\n@@ -1,0 +1,2 @@\n+password := \"supersecret123\"\n+console.log(\"x\")\n",
			},
			{
				NewPath: "main_test.go",
				Diff:    "--- a/main_test.go\n+++ b/main_test.go\n@@ -1,0 +1,1 @@\n+func TestX(t *testing.T) {}\n",
			},
		},
	}

	result := RunStaticChecks(mr, 2, "failed")
	if result.Stats.Added != 3 || result.Stats.Files != 2 || !result.Stats.HasTests {
		t.Fatalf("stats 不正确: %+v", result.Stats)
	}

	found := map[string]Finding{}
	for _, f := range result.Findings {
		found[f.Title] = f
	}
	for _, title := range []string{"MR 描述不完整", "未关联 Issue", "MR 过大，建议拆分", "疑似遗留调试代码", "疑似硬编码敏感信息", "CI 未通过"} {
		if _, ok := found[title]; !ok {
			t.Errorf("缺少 finding: %s", title)
		}
	}
	if _, ok := found["未发现测试文件变更"]; ok {
		t.Error("存在测试文件变更时不应提示缺少测试")
	}
	if f := found["疑似硬编码敏感信息"]; f.Severity != Blocker || f.File != "main.go" || f.Line != 1 {
		t.Errorf("敏感信息处理错误: %+v", f)
	}
	if f := found["疑似遗留调试代码"]; f.File != "main.go" || f.Line != 2 {
		t.Errorf("调试代码行号错误: %+v", f)
	}
}
