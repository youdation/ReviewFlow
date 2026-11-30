package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"reviewflow/internal/config"
)

type reviewCall struct {
	project string
	iid     int
}

type fakeReviewer struct {
	calls chan reviewCall
}

func (f *fakeReviewer) ReviewMR(_ context.Context, project string, iid int) error {
	f.calls <- reviewCall{project, iid}
	return nil
}

func testConfig() config.Config {
	return config.Config{
		WebhookSecret: "secret",
		HTTPTimeout:   time.Second,
		AITimeout:     time.Second,
	}
}

func payload(action string, draft bool) string {
	return `{
		"object_kind":"merge_request",
		"project":{"id":42,"path_with_namespace":"acme/app"},
		"object_attributes":{"iid":7,"action":"` + action + `","draft":` + boolString(draft) + `},
		"last_commit":{"id":"abc123"}
	}`
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func postWebhook(t *testing.T, srv *httptest.Server, token, event, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/webhook/gitlab", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Gitlab-Token", token)
	}
	if event != "" {
		req.Header.Set("X-Gitlab-Event", event)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestWebhookTriggersReview(t *testing.T) {
	reviewer := &fakeReviewer{calls: make(chan reviewCall, 1)}
	srv := httptest.NewServer(New(testConfig(), reviewer).Handler())
	defer srv.Close()

	if code := postWebhook(t, srv, "secret", "Merge Request Hook", payload("open", false)); code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	select {
	case call := <-reviewer.calls:
		if call.project != "42" || call.iid != 7 {
			t.Errorf("call = %+v, want project=42 iid=7", call)
		}
	case <-time.After(time.Second):
		t.Fatal("未触发审查")
	}
}

func TestWebhookRejectsInvalidAndSkipsIrrelevant(t *testing.T) {
	reviewer := &fakeReviewer{calls: make(chan reviewCall, 10)}
	srv := httptest.NewServer(New(testConfig(), reviewer).Handler())
	defer srv.Close()

	if code := postWebhook(t, srv, "wrong", "Merge Request Hook", payload("open", false)); code != http.StatusUnauthorized {
		t.Errorf("错误 token 应返回 401，got %d", code)
	}
	if code := postWebhook(t, srv, "secret", "Push Hook", payload("open", false)); code != http.StatusBadRequest {
		t.Errorf("非 MR 事件应返回 400，got %d", code)
	}
	for _, body := range []string{payload("close", false), payload("open", true)} {
		if code := postWebhook(t, srv, "secret", "Merge Request Hook", body); code != http.StatusAccepted {
			t.Errorf("跳过场景应返回 202，got %d", code)
		}
	}
	select {
	case call := <-reviewer.calls:
		t.Errorf("不应触发审查: %+v", call)
	case <-time.After(100 * time.Millisecond):
	}
}
