// Package config 从环境变量加载 ReviewFlow 配置。
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 是服务运行所需配置。所有配置项通过 RF_ 前缀的环境变量提供。
type Config struct {
	Port            string
	GitLabBaseURL   string // 例如 https://gitlab.example.com/api/v4
	GitLabToken     string // 具备 api scope 的 Personal/Project Access Token
	WebhookSecret   string // GitLab Webhook Secret Token
	AllowedProjects []string

	GitHubToken         string // GitHub PAT（repo / pull_requests 权限）
	GitHubBaseURL       string
	GitHubWebhookSecret string
	GitHubEnabled       bool

	AIBaseURL string // OpenAI 兼容的 /v1 地址
	AIAPIKey  string
	AIModel   string
	AIEnabled bool
	AIBackend string // openai（默认）或 opencode（复用 OpenCode 中配置的模型）

	OpenCodeBaseURL    string
	OpenCodeProviderID string
	OpenCodeModelID    string
	OpenCodeVariant    string
	OpenCodePassword   string
	OpenCodeAgent      string
	OpenCodeCLI        string
	OpenCodeModelRef   string

	MaxDiffLines int
	HTTPTimeout  time.Duration
	AITimeout    time.Duration

	SkillsEnabled  bool
	SkillsCacheDir string
	SkillsTimeout  time.Duration
	SkillsMaxRunes int
}

// Load 读取环境变量并校验配置。
func Load() (Config, error) {
	c := Config{
		Port:          envDefault("RF_PORT", "8080"),
		GitLabBaseURL: strings.TrimRight(envDefault("RF_GITLAB_BASE_URL", "https://gitlab.com/api/v4"), "/"),
		GitLabToken:   os.Getenv("RF_GITLAB_TOKEN"),
		WebhookSecret: os.Getenv("RF_WEBHOOK_SECRET"),

		GitHubToken:         os.Getenv("RF_GITHUB_TOKEN"),
		GitHubBaseURL:       strings.TrimRight(envDefault("RF_GITHUB_BASE_URL", "https://api.github.com"), "/"),
		GitHubWebhookSecret: os.Getenv("RF_GITHUB_WEBHOOK_SECRET"),
		GitHubEnabled:       os.Getenv("RF_GITHUB_TOKEN") != "",

		AIBaseURL: strings.TrimRight(envDefault("RF_AI_BASE_URL", "https://api.openai.com/v1"), "/"),
		AIAPIKey:  os.Getenv("RF_AI_API_KEY"),
		AIModel:   envDefault("RF_AI_MODEL", "gpt-4o-mini"),
		AIBackend: strings.ToLower(envDefault("RF_AI_BACKEND", "openai")),

		OpenCodeBaseURL:    envDefault("RF_OPENCODE_BASE_URL", "http://127.0.0.1:4096"),
		OpenCodeProviderID: envDefault("RF_OPENCODE_PROVIDER_ID", "opencode"),
		OpenCodeModelID:    envDefault("RF_OPENCODE_MODEL_ID", "hy4-flash-free"),
		OpenCodeVariant:    os.Getenv("RF_OPENCODE_VARIANT"),
		OpenCodePassword:   os.Getenv("RF_OPENCODE_PASSWORD"),
		OpenCodeAgent:      envDefault("RF_OPENCODE_AGENT", "plan"),
		OpenCodeCLI:        strings.TrimSpace(os.Getenv("RF_OPENCODE_CLI")),
		OpenCodeModelRef:   strings.TrimSpace(os.Getenv("RF_OPENCODE_MODEL")),

		MaxDiffLines: envInt("RF_MAX_DIFF_LINES", 400),
		HTTPTimeout:  envDuration("RF_HTTP_TIMEOUT", 30*time.Second),
		AITimeout:    envDuration("RF_AI_TIMEOUT", 90*time.Second),

		SkillsEnabled:  envBool("RF_SKILLS_ENABLED", true),
		SkillsCacheDir: strings.TrimSpace(os.Getenv("RF_SKILLS_CACHE_DIR")),
		SkillsTimeout:  envDuration("RF_SKILLS_TIMEOUT", 15*time.Second),
		SkillsMaxRunes: envInt("RF_SKILLS_MAX_RUNES", 12000),
	}

	// OpenAI 后端需要有 key；OpenCode 后端复用 OpenCode 自身凭据，无需 key。
	c.AIEnabled = c.AIBackend == "opencode" || c.AIBackend == "opencode-cli" || c.AIAPIKey != ""
	if raw, ok := os.LookupEnv("RF_AI_ENABLED"); ok {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return c, fmt.Errorf("RF_AI_ENABLED 必须是布尔值: %w", err)
		}
		c.AIEnabled = enabled && c.AIEnabled
	}

	for _, p := range strings.Split(os.Getenv("RF_ALLOWED_PROJECTS"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			c.AllowedProjects = append(c.AllowedProjects, p)
		}
	}

	return c, c.Validate()
}

// Validate 校验必填项，避免服务启动后调用 API 才失败。
func (c Config) Validate() error {
	if c.GitLabToken == "" {
		return fmt.Errorf("缺少 RF_GITLAB_TOKEN")
	}
	if c.WebhookSecret == "" {
		return fmt.Errorf("缺少 RF_WEBHOOK_SECRET（Webhook 必须校验来源）")
	}
	switch c.AIBackend {
	case "openai", "opencode", "opencode-cli":
	default:
		return fmt.Errorf("RF_AI_BACKEND 只能是 openai / opencode / opencode-cli，实际为 %q", c.AIBackend)
	}
	if c.GitHubEnabled && c.GitHubWebhookSecret == "" {
		return fmt.Errorf("启用 GitHub 时必须设置 RF_GITHUB_WEBHOOK_SECRET")
	}
	if c.MaxDiffLines <= 0 {
		return fmt.Errorf("RF_MAX_DIFF_LINES 必须大于 0")
	}
	if c.HTTPTimeout <= 0 || c.AITimeout <= 0 {
		return fmt.Errorf("RF_HTTP_TIMEOUT / RF_AI_TIMEOUT 必须大于 0")
	}
	if c.SkillsEnabled && (c.SkillsTimeout <= 0 || c.SkillsMaxRunes <= 0) {
		return fmt.Errorf("RF_SKILLS_TIMEOUT / RF_SKILLS_MAX_RUNES 必须大于 0")
	}
	for name, raw := range map[string]string{
		"RF_GITLAB_BASE_URL":   c.GitLabBaseURL,
		"RF_GITHUB_BASE_URL":   c.GitHubBaseURL,
		"RF_AI_BASE_URL":       c.AIBaseURL,
		"RF_OPENCODE_BASE_URL": c.OpenCodeBaseURL,
	} {
		u, err := url.ParseRequestURI(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("%s 不是合法的绝对 URL: %q", name, raw)
		}
	}
	return nil
}

func envDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return v
}

func envBool(key string, fallback bool) bool {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return v
}

func envDuration(key string, fallback time.Duration) time.Duration {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	v, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return v
}
