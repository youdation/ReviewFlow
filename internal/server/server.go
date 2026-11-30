// Package server 提供 GitLab Webhook HTTP 入口。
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
	"reviewflow/internal/gitlab"
)

// Reviewer 由 review.Engine 实现；接口便于测试。
type Reviewer interface {
	ReviewMR(ctx context.Context, project string, iid int) error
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
	mux.HandleFunc("POST /webhook/gitlab", s.handleWebhook)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	return mux
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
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
	decoder := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	if err := decoder.Decode(&event); err != nil {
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
		// close / merge / approved 等事件不需要审查。
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if event.ObjectAttributes.Draft || event.ObjectAttributes.WorkInProgress {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !s.projectAllowed(event) {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	project := strconv.Itoa(event.Project.ID)
	iid := event.ObjectAttributes.IID
	key := fmt.Sprintf("%s:%d:%s", project, iid, event.LastCommit.ID)

	s.mu.Lock()
	if s.inFlight[key] {
		s.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		return
	}
	s.inFlight[key] = true
	s.mu.Unlock()

	// Webhook 通常有 10s 超时，AI 调用可能更久，因此异步处理。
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
		if err := s.reviewer.ReviewMR(ctx, project, iid); err != nil {
			log.Printf("[reviewflow] 审查 MR !%d 失败: %v", iid, err)
		}
	}()
}

func (s *Server) projectAllowed(event gitlab.MRWebhookEvent) bool {
	if len(s.cfg.AllowedProjects) == 0 {
		return true
	}
	id := strconv.Itoa(event.Project.ID)
	for _, allowed := range s.cfg.AllowedProjects {
		if allowed == id || allowed == event.Project.PathWithNamespace {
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
	log.Printf("[reviewflow] 已启动，监听 :%s，Webhook 地址 POST /webhook/gitlab", cfg.Port)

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
