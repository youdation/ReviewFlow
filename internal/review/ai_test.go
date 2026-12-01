package review

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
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

func TestOpenCodeBackend(t *testing.T) {
	var createBody map[string]any
	var promptText string
	var auth string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/session", func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&createBody)
		_, _ = w.Write([]byte(`{"data":{"id":"ses_test"}}`))
	})
	mux.HandleFunc("/api/session/ses_test/prompt", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		promptText = body.Text
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/api/experimental/session/ses_test/wait", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/api/session/ses_test/message", func(w http.ResponseWriter, r *http.Request) {
		text := `{"summary":"整体不错","findings":[{"severity":"BLOCKER","title":"空指针","file":"a.go","line":7}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{
				"type":    "assistant",
				"content": []any{map[string]string{"type": "text", "text": text}},
			}},
		})
	})
	mux.HandleFunc("/api/session/ses_test", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewClient(Config{
		Backend:            BackendOpenCode,
		OpenCodeBaseURL:    srv.URL,
		OpenCodePassword:   "pwd",
		OpenCodeProviderID: "opencode",
		OpenCodeModelID:    "hy4-flash-free",
		OpenCodeAgent:      "plan",
		Timeout:            5 * time.Second,
	})
	result, err := client.Review(context.Background(), AIInput{
		Title: "修复登录", Description: "Why: 修复", Diff: "@@ -0,0 +1 @@\n+x\n",
	})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("opencode:pwd"))
	if auth != wantAuth {
		t.Errorf("Authorization = %q, want %q", auth, wantAuth)
	}
	model, ok := createBody["model"].(map[string]any)
	if !ok || model["id"] != "hy4-flash-free" || createBody["agent"] != "plan" {
		t.Errorf("创建 session 参数错误: %+v", createBody)
	}
	if !strings.Contains(promptText, "修复登录") || !strings.Contains(promptText, "BLOCKER") {
		t.Errorf("prompt 内容不完整: %q", promptText)
	}
	if result.Summary != "整体不错" || len(result.Findings) != 1 {
		t.Fatalf("结果错误: %+v", result)
	}
}

func TestOpenCodeCLIHelpers(t *testing.T) {
	output := strings.Join([]string{
		`{"type":"step_start","part":{"type":"step-start"}}`,
		`{"type":"text","part":{"type":"text","text":"{\"summary\":\"ok\"}"}}`,
		`{"type":"text","part":{"type":"text","text":"，已找到 1 个问题"}}`,
		`{"type":"step_finish","part":{"type":"step-finish"}}`,
	}, "\n")
	if got := parseOpenCodeCLIOutput(output); got != `{"summary":"ok"}，已找到 1 个问题` {
		t.Errorf("parseOpenCodeCLIOutput = %q", got)
	}

	cfg := Config{OpenCodeProviderID: "opencode", OpenCodeModelID: "hy4-flash-free"}
	if got := openCodeModelRef(cfg); got != "opencode/hy4-flash-free" {
		t.Errorf("model ref = %q", got)
	}
	cfg.OpenCodeVariant = "low"
	if got := openCodeModelRef(cfg); got != "opencode/hy4-flash-free#low" {
		t.Errorf("variant model ref = %q", got)
	}
	cfg.OpenCodeModelRef = "custom/model"
	if got := openCodeModelRef(cfg); got != "custom/model" {
		t.Errorf("explicit model ref = %q", got)
	}
}

func TestReadServicePassword(t *testing.T) {
	path := t.TempDir() + "/service.json"
	if err := os.WriteFile(path, []byte(`{"password":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readServicePassword(path); got != "secret" {
		t.Errorf("password = %q", got)
	}
	if got := readServicePassword(path + ".missing"); got != "" {
		t.Errorf("缺失文件应返回空，got %q", got)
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
