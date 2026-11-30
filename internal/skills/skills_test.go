package skills

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDetectLanguages(t *testing.T) {
	got := DetectLanguages([]string{"a/main.go", "web/app.tsx", "web/util.js", "README.md"})
	want := []string{"go", "javascript", "typescript"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestSelectAndRender(t *testing.T) {
	r := New(true, t.TempDir(), time.Second, 6000)
	all := r.Select([]string{"go", "typescript"})
	names := make([]string, 0, len(all))
	for _, s := range all {
		names = append(names, s.Name)
	}
	for _, want := range []string{"security-best-practices", "security-review", "golang-security", "code-review-typescript", "security-review-javascript"} {
		if !contains(names, want) {
			t.Errorf("缺少技能 %s，实际 %v", want, names)
		}
	}

	prompt, used := r.Render(all)
	if len(used) != len(all) || !strings.Contains(prompt, "security-review") || !strings.Contains(prompt, "Skill:") {
		t.Fatalf("渲染结果不完整: %q", prompt)
	}
	if len([]rune(prompt)) > 6000+200 {
		t.Errorf("提示词超出预算: %d", len([]rune(prompt)))
	}

	// 仅 Go 变更不应注入 TypeScript 技能。
	goOnly := r.Select([]string{"go"})
	for _, s := range goOnly {
		if s.Kind == KindTypeScript {
			t.Errorf("Go 变更不应启用 %s", s.Name)
		}
	}

	// 禁用时不提供任何技能。
	disabled := New(false, t.TempDir(), time.Second, 6000)
	if got := disabled.Select([]string{"go"}); len(got) != 0 {
		t.Errorf("禁用后仍返回技能: %v", got)
	}
}

func TestSyncUsesRemoteThenCacheThenFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("REMOTE SKILL BODY"))
	}))
	cacheDir := t.TempDir()

	r := New(true, cacheDir, time.Second, 6000)
	r.sources = []Source{{Name: "security-review", URL: srv.URL + "/SKILL.md", Kind: KindGeneral, Fallback: "security-review.md", SourceURL: "test"}}
	r.Sync(context.Background())
	if got := r.skills["security-review"]; !got.Remote || got.Body != "REMOTE SKILL BODY" {
		t.Fatalf("远端内容未生效: %+v", got)
	}
	if _, err := os.Stat(r.cachePath("security-review")); err != nil {
		t.Fatalf("未写入缓存: %v", err)
	}

	srv.Close() // 远端不可用时改用缓存
	r2 := New(true, cacheDir, time.Second, 6000)
	r2.sources = r.sources
	r2.Sync(context.Background())
	if got := r2.skills["security-review"]; !got.Remote || got.Body != "REMOTE SKILL BODY" {
		t.Fatalf("缓存未生效: %+v", got)
	}

	// 无缓存且远端不可用时保留内置摘要。
	r3 := New(true, t.TempDir(), time.Second, 6000)
	r3.sources = []Source{{Name: "security-review", URL: "http://127.0.0.1:1/SKILL.md", Kind: KindGeneral, Fallback: "security-review.md", SourceURL: "test"}}
	r3.Sync(context.Background())
	got := r3.skills["security-review"]
	if got.Remote || !strings.Contains(got.Body, "高置信度") {
		t.Fatalf("未回退到内置摘要: %+v", got)
	}
}
