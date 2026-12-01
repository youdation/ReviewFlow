package config

import (
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Setenv("RF_GITLAB_TOKEN", "tok")
	t.Setenv("RF_WEBHOOK_SECRET", "sec")
	t.Setenv("RF_AI_API_KEY", "key")
	t.Setenv("RF_AI_ENABLED", "false")
	t.Setenv("RF_ALLOWED_PROJECTS", " acme/app, 42 ")
	t.Setenv("RF_MAX_DIFF_LINES", "300")
	t.Setenv("RF_SKILLS_ENABLED", "false")

	c, err := Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.AIEnabled {
		t.Error("RF_AI_ENABLED=false 应禁用 AI")
	}
	if len(c.AllowedProjects) != 2 || c.AllowedProjects[0] != "acme/app" || c.AllowedProjects[1] != "42" {
		t.Errorf("AllowedProjects = %v", c.AllowedProjects)
	}
	if c.MaxDiffLines != 300 || c.GitLabBaseURL != "https://gitlab.com/api/v4" {
		t.Errorf("配置错误: %+v", c)
	}
	if c.SkillsEnabled || c.SkillsMaxRunes != 12000 || c.SkillsTimeout != 15*time.Second {
		t.Errorf("技能配置错误: %+v", c)
	}
}

func TestValidateRequiresSecret(t *testing.T) {
	t.Setenv("RF_GITLAB_TOKEN", "tok")
	t.Setenv("RF_WEBHOOK_SECRET", "")
	if _, err := Load(); err == nil {
		t.Fatal("缺少 Webhook secret 应报错")
	}
}

func TestAIBackend(t *testing.T) {
	t.Setenv("RF_GITLAB_TOKEN", "tok")
	t.Setenv("RF_WEBHOOK_SECRET", "sec")
	t.Setenv("RF_AI_API_KEY", "")
	t.Setenv("RF_AI_BACKEND", "opencode")
	c, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !c.AIEnabled || c.OpenCodeModelID != "hy4-flash-free" || c.OpenCodeAgent != "plan" {
		t.Fatalf("OpenCode 配置错误: %+v", c)
	}

	t.Setenv("RF_AI_BACKEND", "opencode-cli")
	t.Setenv("RF_OPENCODE_MODEL", "opencode/hy4-flash-free")
	c, err = Load()
	if err != nil || !c.AIEnabled || c.OpenCodeModelRef != "opencode/hy4-flash-free" {
		t.Fatalf("opencode-cli 配置错误: %+v, %v", c, err)
	}

	t.Setenv("RF_AI_BACKEND", "bad")
	if _, err := Load(); err == nil {
		t.Fatal("非法 AI 后端应报错")
	}
}

func TestValidateGitHubRequiresSecret(t *testing.T) {
	t.Setenv("RF_GITLAB_TOKEN", "tok")
	t.Setenv("RF_WEBHOOK_SECRET", "sec")
	t.Setenv("RF_GITHUB_TOKEN", "ghp_tok")
	t.Setenv("RF_GITHUB_WEBHOOK_SECRET", "")
	if _, err := Load(); err == nil {
		t.Fatal("启用 GitHub 但缺少 Webhook secret 应报错")
	}
}
