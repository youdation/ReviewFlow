package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientTokenPaginationAndProjectEscaping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("PRIVATE-TOKEN"); got != "tok" {
			t.Errorf("PRIVATE-TOKEN = %q, want tok", got)
		}
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/a%2Fb/merge_requests/3/changes":
			_, _ = w.Write([]byte(`{"iid":3,"changes":[{"new_path":"x.go","diff":"@@ -0,0 +1 @@\n+x\n"}]}`))
		case "/api/v4/projects/a%2Fb/merge_requests/3/notes":
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("X-Next-Page", "2")
				_, _ = w.Write([]byte(`[{"id":1}]`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":2}]`))
		case "/api/v4/projects/a%2Fb/repository/commits/abc/statuses":
			_, _ = w.Write([]byte(`[{"name":"lint","status":"success"},{"name":"test","status":"success"},{"name":"test","status":"failed"}]`))
		default:
			t.Errorf("未预期路径: %s", r.URL.EscapedPath())
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/api/v4", "tok", time.Second)

	mr, err := c.GetMR(context.Background(), "a/b", 3)
	if err != nil || mr.IID != 3 || len(mr.Changes) != 1 {
		t.Fatalf("GetMR: %+v, %v", mr, err)
	}
	notes, err := c.ListNotes(context.Background(), "a/b", 3)
	if err != nil || len(notes) != 2 || notes[1].ID != 2 {
		t.Fatalf("ListNotes: %+v, %v", notes, err)
	}
	status, err := c.CommitStatus(context.Background(), "a/b", "abc")
	if err != nil || status != "success" {
		t.Fatalf("CommitStatus = %q, %v; want success", status, err)
	}
}

func TestCreateDiscussionPayload(t *testing.T) {
	var got discussionRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/api/v4", "tok", time.Second)
	pos := &Position{BaseSHA: "b", HeadSHA: "h", StartSHA: "s", NewPath: "a.go", NewLine: 9, PositionType: "text"}
	if err := c.CreateDiscussion(context.Background(), "1", 2, "hello", pos); err != nil {
		t.Fatal(err)
	}
	if got.Body != "hello" || got.Position == nil || got.Position.NewLine != 9 {
		t.Fatalf("payload = %+v", got)
	}
}
