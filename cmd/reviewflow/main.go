package main

import (
	"log"

	"reviewflow/internal/config"
	"reviewflow/internal/gitlab"
	"reviewflow/internal/review"
	"reviewflow/internal/server"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	if !cfg.AIEnabled {
		log.Printf("未配置 RF_AI_API_KEY 或已禁用 AI，仅执行静态检查")
	}

	gl := gitlab.NewClient(cfg.GitLabBaseURL, cfg.GitLabToken, cfg.HTTPTimeout)
	ai := review.NewAIClient(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, cfg.AITimeout)
	engine := review.NewEngine(gl, ai, cfg.MaxDiffLines)

	if err := server.Start(cfg, server.New(cfg, engine)); err != nil {
		log.Fatalf("服务退出: %v", err)
	}
}
