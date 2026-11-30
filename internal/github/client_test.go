package github

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"reviewflow/internal/provider"
)

func fakeGitHub(t *testing.T, posts *[]map[string]any) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/app/pulls/9", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"number":9,"title":"修复登录","body":"Why: 修复 bug",
			"state":"open","draft":false,"html_url":"https://github.com/acme/app/pull/9",
			"head":{"sha":"headsha","ref":"fix"},"base":{"sha":"basesha","ref":"main"}
		}`))
	})
	mux.HandleFunc("/repos/acme/app/pulls/9/files", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"filename":"main.go","previous_filename":"main.go","patch":"@@ -1,0 +1,2 @@\n+console.log(\"x\")\n+return nil\n"}]`))
	})
	mux.HandleFunc("/repos/acme/app/commits/headsha/status", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"state":"success"}`))
	})
	mux.HandleFunc("/repos/acme/app/commits/headsha/check-runs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"check_runs":[{"status":"completed","conclusion":"success"}]}`))
	})
	mux.HandleFunc("/repos/acme/app/issues/9/comments", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			payload["_endpoint"] = "issues"
			*posts = append(*posts, payload)
			w.WriteHeader(http.StatusCreated)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("/repos/acme/app/pulls/9/comments", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			payload["_endpoint"] = "pulls"
			*posts = append(*posts, payload)
			w.WriteHeader(http.StatusCreated)
			return
		}
		_, _ = w.Write([]byte(`[{"body":"之前的结果 <!-- reviewflow:review:headsha -->"}]`))
	})
	mux.HandleFunc("/repos/acme/app/pulls/9/reviews", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"body":"LGTM"}]`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchStatusAndNotes(t *testing.T) {
	var posts []map[string]any
	srv := fakeGitHub(t, &posts)
	c := NewClient(srv.URL, "tok", 5*time.Second)
	ref := provider.Ref{Project: "acme/app", Number: 9}

	target, err := c.Fetch(context.Background(), ref)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if target.Key != "headsha" || target.Title != "修复登录" || target.Draft || len(target.Changes) != 1 {
		t.Fatalf("target = %+v", target)
	}
	if !strings.Contains(target.Changes[0].Diff, "+++ b/main.go") || !strings.Contains(target.Changes[0].Diff, "@@ -1,0 +1,2 @@") {
		t.Errorf("patch 转换失败: %q", target.Changes[0].Diff)
	}
	if target.Refs.HeadSHA != "headsha" || target.Refs.BaseSHA != "basesha" {
		t.Errorf("refs = %+v", target.Refs)
	}

	status, err := c.Status(context.Background(), ref, "headsha")
	if err != nil || status != "success" {
		t.Fatalf("Status = %q, %v", status, err)
	}

	bodies, err := c.NoteBodies(context.Background(), ref)
	if err != nil || len(bodies) != 2 {
		t.Fatalf("NoteBodies = %v, %v", bodies, err)
	}
	if !strings.Contains(bodies[0], "reviewflow:review:headsha") {
		t.Errorf("未找到幂等标记: %v", bodies)
	}
}

func TestPostGeneralAndInline(t *testing.T) {
	var posts []map[string]any
	srv := fakeGitHub(t, &posts)
	c := NewClient(srv.URL, "tok", 5*time.Second)
	ref := provider.Ref{Project: "acme/app", Number: 9}

	if err := c.Post(context.Background(), ref, "总结", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Post(context.Background(), ref, "行内意见", &provider.Position{
		CommitID: "headsha", Path: "main.go", Line: 1, Side: "RIGHT",
	}); err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 {
		t.Fatalf("posts = %+v", posts)
	}
	if posts[0]["_endpoint"] != "issues" || posts[0]["body"] != "总结" {
		t.Errorf("普通评论 = %+v", posts[0])
	}
	inline := posts[1]
	if inline["_endpoint"] != "pulls" || inline["path"] != "main.go" || inline["line"] != float64(1) || inline["side"] != "RIGHT" {
		t.Errorf("行内评论 = %+v", inline)
	}
}

func TestVerifySignatureAndActions(t *testing.T) {
	secret, body := "sec", []byte(`{"action":"opened"}`)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !VerifySignature(secret, body, sig) || VerifySignature("wrong", body, sig) || VerifySignature(secret, body, "sha256=bad") {
		t.Error("签名校验不正确")
	}
	for _, action := range []string{"opened", "reopened", "synchronize", "ready_for_review"} {
		if !ShouldReview(action) {
			t.Errorf("%s 应触发审查", action)
		}
	}
	for _, action := range []string{"closed", "labeled", "edited"} {
		if ShouldReview(action) {
			t.Errorf("%s 不应触发审查", action)
		}
	}
}
