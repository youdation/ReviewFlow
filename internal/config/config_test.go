package config

import "testing"

func TestLoad(t *testing.T) {
	t.Setenv("RF_GITLAB_TOKEN", "tok")
	t.Setenv("RF_WEBHOOK_SECRET", "sec")
	t.Setenv("RF_AI_API_KEY", "key")
	t.Setenv("RF_AI_ENABLED", "false")
	t.Setenv("RF_ALLOWED_PROJECTS", " acme/app, 42 ")
	t.Setenv("RF_MAX_DIFF_LINES", "300")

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
}

func TestValidateRequiresSecret(t *testing.T) {
	t.Setenv("RF_GITLAB_TOKEN", "tok")
	t.Setenv("RF_WEBHOOK_SECRET", "")
	if _, err := Load(); err == nil {
		t.Fatal("缺少 Webhook secret 应报错")
	}
}
