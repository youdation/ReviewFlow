package main

import (
	"context"
	"log"
	"time"

	"reviewflow/internal/config"
	"reviewflow/internal/github"
	"reviewflow/internal/gitlab"
	"reviewflow/internal/provider"
	"reviewflow/internal/review"
	"reviewflow/internal/server"
	"reviewflow/internal/skills"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	if !cfg.AIEnabled {
		log.Printf("AI 已禁用（OpenAI 后端缺少 key，或 RF_AI_ENABLED=false），仅执行静态检查")
	}

	providers := map[string]provider.Provider{
		"gitlab": gitlab.NewClient(cfg.GitLabBaseURL, cfg.GitLabToken, cfg.HTTPTimeout),
	}
	if cfg.GitHubEnabled {
		providers["github"] = github.NewClient(cfg.GitHubBaseURL, cfg.GitHubToken, cfg.HTTPTimeout)
		log.Printf("GitHub PR 审查已启用：%s", cfg.GitHubBaseURL)
	}

	ai := review.NewClient(review.Config{
		Backend:            review.Backend(cfg.AIBackend),
		BaseURL:            cfg.AIBaseURL,
		APIKey:             cfg.AIAPIKey,
		Model:              cfg.AIModel,
		Timeout:            cfg.AITimeout,
		OpenCodeBaseURL:    cfg.OpenCodeBaseURL,
		OpenCodeProviderID: cfg.OpenCodeProviderID,
		OpenCodeModelID:    cfg.OpenCodeModelID,
		OpenCodeVariant:    cfg.OpenCodeVariant,
		OpenCodePassword:   cfg.OpenCodePassword,
		OpenCodeAgent:      cfg.OpenCodeAgent,
		OpenCodeCLI:        cfg.OpenCodeCLI,
		OpenCodeModelRef:   cfg.OpenCodeModelRef,
	})
	switch cfg.AIBackend {
	case "opencode":
		log.Printf("AI 后端：OpenCode HTTP（%s，模型 %s/%s）", cfg.OpenCodeBaseURL, cfg.OpenCodeProviderID, cfg.OpenCodeModelID)
	case "opencode-cli":
		log.Printf("AI 后端：本机 OpenCode CLI（模型 %s）", cfg.OpenCodeModelRef)
	}
	registry := skills.New(cfg.SkillsEnabled, cfg.SkillsCacheDir, cfg.SkillsTimeout, cfg.SkillsMaxRunes)
	registry.StartPeriodic(context.Background(), 24*time.Hour)
	engine := review.NewEngine(providers, ai, cfg.MaxDiffLines, registry)

	if err := server.Start(cfg, server.New(cfg, engine)); err != nil {
		log.Fatalf("服务退出: %v", err)
	}
}
