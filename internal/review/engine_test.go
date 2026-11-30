package review

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"reviewflow/internal/gitlab"
	"reviewflow/internal/skills"
)

type capturedDiscussion struct {
	Body     string           `json:"body"`
	Position *gitlab.Position `json:"position"`
}

func fakeGitLab(t *testing.T, notesJSON string, posted *[]capturedDiscussion) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/42/merge_requests/7/changes", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"iid":7,"title":"修复登录",
			"description":"Why: 修复 bug。\nWhat: 改了逻辑。\nHow to test: 重新登录。关联 #12",
			"diff_refs":{"base_sha":"base","head_sha":"headsha","start_sha":"start"},
			"changes":[{"old_path":"main.go","new_path":"main.go","diff":"--- a/main.go\n+++ b/main.go\n@@ -1,0 +1,2 @@\n+console.log(\"x\")\n+return nil\n"}]
		}`))
	})
	mux.HandleFunc("/api/v4/projects/42/merge_requests/7/notes", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(notesJSON))
	})
	mux.HandleFunc("/api/v4/projects/42/repository/commits/headsha/statuses", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"unit","status":"success"}]`))
	})
	mux.HandleFunc("/api/v4/projects/42/merge_requests/7/discussions", func(w http.ResponseWriter, r *http.Request) {
		var d capturedDiscussion
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			t.Errorf("解码 discussion 失败: %v", err)
		}
		*posted = append(*posted, d)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func fakeAI(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := `{"summary":"整体看起来不错","findings":[{"severity":"Question","title":"确认边界","detail":"请确认空输入行为","file":"main.go","line":999}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestReviewMRPostsSummaryAndInlineFindings(t *testing.T) {
	var posted []capturedDiscussion
	glSrv := fakeGitLab(t, `[]`, &posted)
	aiSrv := fakeAI(t)

	engine := NewEngine(
		gitlab.NewClient(glSrv.URL+"/api/v4", "token", 5*time.Second),
		NewAIClient(aiSrv.URL, "key", "test-model", 5*time.Second),
		400,
		skills.New(true, t.TempDir(), time.Second, 6000),
	)

	if err := engine.ReviewMR(context.Background(), "42", 7); err != nil {
		t.Fatalf("ReviewMR 失败: %v", err)
	}

	// 1 条总结 + 2 条静态意见 + 1 条 AI 意见。
	if len(posted) != 4 {
		t.Fatalf("got %d discussions, want 4: %+v", len(posted), posted)
	}
	if !strings.Contains(posted[0].Body, "ReviewFlow 自动检视") || !strings.Contains(posted[0].Body, "reviewflow:review:headsha") {
		t.Errorf("总结内容不正确: %s", posted[0].Body)
	}

	var debugFinding, aiFinding *capturedDiscussion
	for i := range posted {
		if strings.Contains(posted[i].Body, "疑似遗留调试代码") {
			debugFinding = &posted[i]
		}
		if strings.Contains(posted[i].Body, "确认边界") {
			aiFinding = &posted[i]
		}
	}
	if debugFinding == nil || debugFinding.Position == nil || debugFinding.Position.NewLine != 1 || debugFinding.Position.NewPath != "main.go" {
		t.Fatalf("静态意见应作为行内评论: %+v", debugFinding)
	}
	if aiFinding == nil {
		t.Fatal("缺少 AI 意见")
	}
	if aiFinding.Position != nil {
		t.Errorf("AI 臆造的行号 999 应降级为普通评论，got %+v", aiFinding.Position)
	}
}

func TestReviewMRIsIdempotent(t *testing.T) {
	var posted []capturedDiscussion
	notes := `[{"id":1,"body":"之前的结果 <!-- reviewflow:review:headsha -->","system":false}]`
	glSrv := fakeGitLab(t, notes, &posted)

	engine := NewEngine(gitlab.NewClient(glSrv.URL+"/api/v4", "token", 5*time.Second), nil, 400, skills.New(false, t.TempDir(), time.Second, 6000))
	if err := engine.ReviewMR(context.Background(), "42", 7); err != nil {
		t.Fatalf("ReviewMR 失败: %v", err)
	}
	if len(posted) != 0 {
		t.Fatalf("已审查过的 MR 不应重复发帖，got %d", len(posted))
	}
}
