// Package server 提供 GitLab MR 与 GitHub PR 的 Webhook HTTP 入口。
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"reviewflow/internal/config"
	"reviewflow/internal/github"
	"reviewflow/internal/gitlab"
	"reviewflow/internal/provider"
)

// Reviewer 由 review.Engine 实现；接口便于测试。
type Reviewer interface {
	Review(ctx context.Context, platform string, ref provider.Ref) error
}

// Server 持有配置与审查引擎。
type Server struct {
	cfg      config.Config
	reviewer Reviewer

	mu       sync.Mutex
	inFlight map[string]bool
}

// New 创建 HTTP 服务。
func New(cfg config.Config, reviewer Reviewer) *Server {
	return &Server{cfg: cfg, reviewer: reviewer, inFlight: make(map[string]bool)}
}

// Handler 返回路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhook/gitlab", s.handleGitLab)
	mux.HandleFunc("POST /webhook/github", s.handleGitHub)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	return mux
}

func (s *Server) handleGitLab(w http.ResponseWriter, r *http.Request) {
	// 来源校验：Secret Token 不匹配就不解析 body。
	token := r.Header.Get("X-Gitlab-Token")
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.WebhookSecret)) != 1 {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("X-Gitlab-Event") != "Merge Request Hook" {
		http.Error(w, "unsupported event", http.StatusBadRequest)
		return
	}

	var event gitlab.MRWebhookEvent
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&event); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if event.ObjectKind != "merge_request" || event.Project.ID == 0 || event.ObjectAttributes.IID == 0 {
		http.Error(w, "invalid merge request payload", http.StatusBadRequest)
		return
	}
	switch strings.ToLower(event.ObjectAttributes.Action) {
	case "open", "reopen", "update", "":
	default:
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if event.ObjectAttributes.Draft || event.ObjectAttributes.WorkInProgress {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	project := strconv.Itoa(event.Project.ID)
	if !s.projectAllowed(project) && !s.projectAllowed(event.Project.PathWithNamespace) {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	ref := provider.Ref{Project: project, Number: event.ObjectAttributes.IID}
	key := fmt.Sprintf("gitlab:%s:%d:%s", project, ref.Number, event.LastCommit.ID)
	s.startReview(w, key, "gitlab", ref)
}

func (s *Server) handleGitHub(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.GitHubEnabled || s.cfg.GitHubWebhookSecret == "" {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if !github.VerifySignature(s.cfg.GitHubWebhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("X-GitHub-Event") != "pull_request" {
		http.Error(w, "unsupported event", http.StatusBadRequest)
		return
	}

	var event github.PRWebhookEvent
	if err := json.Unmarshal(body, &event); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if event.Number == 0 || event.Repository.FullName == "" {
		http.Error(w, "invalid pull request payload", http.StatusBadRequest)
		return
	}
	if !github.ShouldReview(event.Action) || event.PullRequest.Draft {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !s.projectAllowed(event.Repository.FullName) {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	ref := provider.Ref{Project: event.Repository.FullName, Number: event.Number}
	key := fmt.Sprintf("github:%s:%d:%s", ref.Project, ref.Number, event.PullRequest.Head.SHA)
	s.startReview(w, key, "github", ref)
}

// startReview 做在途去重并异步执行审查，避免 Webhook 超时重试导致重复发帖。
func (s *Server) startReview(w http.ResponseWriter, key, platform string, ref provider.Ref) {
	s.mu.Lock()
	if s.inFlight[key] {
		s.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		return
	}
	s.inFlight[key] = true
	s.mu.Unlock()

	w.WriteHeader(http.StatusAccepted)

	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.inFlight, key)
			s.mu.Unlock()
		}()
		timeout := s.cfg.AITimeout + 2*s.cfg.HTTPTimeout
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := s.reviewer.Review(ctx, platform, ref); err != nil {
			log.Printf("[reviewflow] 审查 %s %s#%d 失败: %v", platform, ref.Project, ref.Number, err)
		}
	}()
}

func (s *Server) projectAllowed(project string) bool {
	if len(s.cfg.AllowedProjects) == 0 {
		return true
	}
	for _, allowed := range s.cfg.AllowedProjects {
		if allowed == project {
			return true
		}
	}
	return false
}

// Start 启动 HTTP 服务并等待信号优雅退出。
func Start(cfg config.Config, srv *Server) error {
	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.ListenAndServe() }()
	log.Printf("[reviewflow] 已启动，监听 :%s；Webhook: POST /webhook/gitlab, POST /webhook/github", cfg.Port)

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-sigCtx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}
