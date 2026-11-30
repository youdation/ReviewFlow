package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"reviewflow/internal/config"
	"reviewflow/internal/provider"
)

type reviewCall struct {
	platform string
	project  string
	number   int
}

type fakeReviewer struct {
	calls chan reviewCall
}

func (f *fakeReviewer) Review(_ context.Context, platform string, ref provider.Ref) error {
	f.calls <- reviewCall{platform, ref.Project, ref.Number}
	return nil
}

func testConfig() config.Config {
	return config.Config{
		WebhookSecret:       "secret",
		GitHubEnabled:       true,
		GitHubWebhookSecret: "ghsecret",
		HTTPTimeout:         time.Second,
		AITimeout:           time.Second,
	}
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func glPayload(action string, draft bool) string {
	return `{
		"object_kind":"merge_request",
		"project":{"id":42,"path_with_namespace":"acme/app"},
		"object_attributes":{"iid":7,"action":"` + action + `","draft":` + boolString(draft) + `},
		"last_commit":{"id":"abc123"}
	}`
}

func ghPayload(action string, draft bool) string {
	return `{
		"action":"` + action + `",
		"repository":{"full_name":"acme/app"},
		"number":9,
		"pull_request":{"draft":` + boolString(draft) + `,"head":{"sha":"abc123"},"html_url":"https://github.com/acme/app/pull/9"}
	}`
}

func postWebhook(t *testing.T, srv *httptest.Server, path, token, event, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if path == "/webhook/gitlab" {
		req.Header.Set("X-Gitlab-Token", token)
		req.Header.Set("X-Gitlab-Event", event)
	} else {
		mac := hmac.New(sha256.New, []byte(token))
		_, _ = mac.Write([]byte(body))
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("X-GitHub-Event", event)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestGitLabWebhookTriggersReview(t *testing.T) {
	reviewer := &fakeReviewer{calls: make(chan reviewCall, 1)}
	srv := httptest.NewServer(New(testConfig(), reviewer).Handler())
	defer srv.Close()

	if code := postWebhook(t, srv, "/webhook/gitlab", "secret", "Merge Request Hook", glPayload("open", false)); code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	select {
	case call := <-reviewer.calls:
		if call.platform != "gitlab" || call.project != "42" || call.number != 7 {
			t.Errorf("call = %+v", call)
		}
	case <-time.After(time.Second):
		t.Fatal("未触发审查")
	}
}

func TestGitHubWebhookTriggersReview(t *testing.T) {
	reviewer := &fakeReviewer{calls: make(chan reviewCall, 1)}
	srv := httptest.NewServer(New(testConfig(), reviewer).Handler())
	defer srv.Close()

	code := postWebhook(t, srv, "/webhook/github", "ghsecret", "pull_request", ghPayload("synchronize", false))
	if code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	select {
	case call := <-reviewer.calls:
		if call.platform != "github" || call.project != "acme/app" || call.number != 9 {
			t.Errorf("call = %+v", call)
		}
	case <-time.After(time.Second):
		t.Fatal("未触发审查")
	}
}

func TestWebhookRejectsInvalidAndSkipsIrrelevant(t *testing.T) {
	reviewer := &fakeReviewer{calls: make(chan reviewCall, 10)}
	srv := httptest.NewServer(New(testConfig(), reviewer).Handler())
	defer srv.Close()

	// GitLab：错误 token、错误事件。
	if code := postWebhook(t, srv, "/webhook/gitlab", "wrong", "Merge Request Hook", glPayload("open", false)); code != http.StatusUnauthorized {
		t.Errorf("GitLab 错误 token 应返回 401，got %d", code)
	}
	if code := postWebhook(t, srv, "/webhook/gitlab", "secret", "Push Hook", glPayload("open", false)); code != http.StatusBadRequest {
		t.Errorf("非 MR 事件应返回 400，got %d", code)
	}
	// GitHub：错误签名、错误事件。
	if code := postWebhook(t, srv, "/webhook/github", "wrong", "pull_request", ghPayload("opened", false)); code != http.StatusUnauthorized {
		t.Errorf("GitHub 错误签名应返回 401，got %d", code)
	}
	if code := postWebhook(t, srv, "/webhook/github", "ghsecret", "push", ghPayload("opened", false)); code != http.StatusBadRequest {
		t.Errorf("非 PR 事件应返回 400，got %d", code)
	}

	for _, body := range []string{glPayload("close", false), glPayload("open", true)} {
		if code := postWebhook(t, srv, "/webhook/gitlab", "secret", "Merge Request Hook", body); code != http.StatusAccepted {
			t.Errorf("GitLab 跳过场景应返回 202，got %d", code)
		}
	}
	for _, body := range []string{ghPayload("closed", false), ghPayload("opened", true), ghPayload("labeled", false)} {
		if code := postWebhook(t, srv, "/webhook/github", "ghsecret", "pull_request", body); code != http.StatusAccepted {
			t.Errorf("GitHub 跳过场景应返回 202，got %d", code)
		}
	}

	select {
	case call := <-reviewer.calls:
		t.Errorf("不应触发审查: %+v", call)
	case <-time.After(100 * time.Millisecond):
	}
}
