// Package skills 管理审查技能：远端自动同步、本地兜底、按语言选择并注入 AI 提示词。
package skills

import (
	"context"
	"embed"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 本地兜底摘要；远端不可用时使用，保证离线也能审查。
//
//go:embed data/*.md
var fallbackFS embed.FS

// Kind 表示技能适用的语言范围。
type Kind string

const (
	KindGeneral    Kind = "general"
	KindGo         Kind = "go"
	KindTypeScript Kind = "typescript"
)

// Skill 是一条注入 AI 提示词的技能指导。
type Skill struct {
	Name   string
	Source string
	Kind   Kind
	Body   string
	Remote bool // 内容是否来自远端（而非本地兜底）
}

// Source 描述一个可同步的技能文件。
type Source struct {
	Name      string
	URL       string
	Kind      Kind
	Fallback  string // data/ 下的兜底文件名
	SourceURL string // 用于提示词中标注出处
}

// defaultSources 是用户指定的四个技能 + 一个 JS/TS 安全参考。
var defaultSources = []Source{
	{
		Name:      "security-best-practices",
		URL:       "https://raw.githubusercontent.com/openai/skills/main/skills/.curated/security-best-practices/SKILL.md",
		Kind:      KindGeneral,
		Fallback:  "security-best-practices.md",
		SourceURL: "openai/skills",
	},
	{
		Name:      "security-review",
		URL:       "https://raw.githubusercontent.com/getsentry/skills/main/skills/security-review/SKILL.md",
		Kind:      KindGeneral,
		Fallback:  "security-review.md",
		SourceURL: "getsentry/skills",
	},
	{
		Name:      "golang-security",
		URL:       "https://raw.githubusercontent.com/openai/skills/main/skills/.curated/security-best-practices/references/golang-general-backend-security.md",
		Kind:      KindGo,
		Fallback:  "golang-security.md",
		SourceURL: "openai/skills (golang security spec)",
	},
	{
		Name:      "code-review-typescript",
		URL:       "https://raw.githubusercontent.com/Exploration-labs/typescript-code-review/main/SKILL.md",
		Kind:      KindTypeScript,
		Fallback:  "code-review-typescript.md",
		SourceURL: "Exploration-labs/typescript-code-review",
	},
	{
		Name:      "security-review-javascript",
		URL:       "https://raw.githubusercontent.com/getsentry/skills/main/skills/security-review/languages/javascript.md",
		Kind:      KindTypeScript,
		Fallback:  "code-review-typescript.md",
		SourceURL: "getsentry/skills (javascript)",
	},
}

// Registry 在内存中持有技能内容，并定期从远端刷新。
type Registry struct {
	mu       sync.RWMutex
	skills   map[string]Skill
	sources  []Source
	cacheDir string
	enabled  bool
	maxRunes int
	http     *http.Client
	lastSync time.Time
}

// New 创建注册表并立即加载本地兜底内容。enabled=false 时不参与审查。
func New(enabled bool, cacheDir string, timeout time.Duration, maxRunes int) *Registry {
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "reviewflow-skills")
	}
	if maxRunes <= 0 {
		maxRunes = 12000
	}
	r := &Registry{
		skills:   make(map[string]Skill),
		sources:  defaultSources,
		cacheDir: cacheDir,
		enabled:  enabled,
		maxRunes: maxRunes,
		http:     &http.Client{Timeout: timeout},
	}
	r.loadFallback()
	return r
}

func (r *Registry) loadFallback() {
	cache := make(map[string]string)
	for _, src := range r.sources {
		body, ok := cache[src.Fallback]
		if !ok {
			b, err := fallbackFS.ReadFile("data/" + src.Fallback)
			if err != nil {
				log.Printf("[reviewflow] 读取内置技能 %s 失败: %v", src.Fallback, err)
				continue
			}
			body = string(b)
			cache[src.Fallback] = body
		}
		r.skills[src.Name] = Skill{
			Name:   src.Name,
			Source: src.SourceURL,
			Kind:   src.Kind,
			Body:   body,
		}
	}
}

// StartPeriodic 立即同步一次，并按 interval 周期刷新。
// 同步失败不会中断服务：保留上次缓存或内置摘要。
func (r *Registry) StartPeriodic(ctx context.Context, interval time.Duration) {
	if !r.enabled {
		return
	}
	r.Sync(ctx)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.Sync(ctx)
			}
		}
	}()
}

// Sync 从远端拉取全部技能；单个失败独立降级。
func (r *Registry) Sync(ctx context.Context) {
	updated := 0
	for _, src := range r.sources {
		body, remote, err := r.fetch(ctx, src)
		if err != nil || strings.TrimSpace(body) == "" {
			log.Printf("[reviewflow] 技能 %s 同步失败，使用本地版本: %v", src.Name, err)
			continue
		}
		r.mu.Lock()
		r.skills[src.Name] = Skill{Name: src.Name, Source: src.SourceURL, Kind: src.Kind, Body: body, Remote: remote}
		r.mu.Unlock()
		updated++
	}
	r.mu.Lock()
	r.lastSync = time.Now()
	r.mu.Unlock()
	log.Printf("[reviewflow] 技能同步完成：%d/%d 个来源可用", updated, len(r.sources))
}

func (r *Registry) fetch(ctx context.Context, src Source) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return "", false, err
	}
	resp, err := r.http.Do(req)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
			if readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
				if writeErr := r.writeCache(src.Name, raw); writeErr != nil {
					log.Printf("[reviewflow] 缓存技能 %s 失败: %v", src.Name, writeErr)
				}
				return string(raw), true, nil
			}
		}
	}
	if cached, err := os.ReadFile(r.cachePath(src.Name)); err == nil && len(strings.TrimSpace(string(cached))) > 0 {
		return string(cached), true, nil
	}
	return "", false, fmt.Errorf("远端请求失败且无缓存")
}

func (r *Registry) cachePath(name string) string {
	return filepath.Join(r.cacheDir, name+".md")
}

func (r *Registry) writeCache(name string, body []byte) error {
	if err := os.MkdirAll(r.cacheDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(r.cachePath(name), body, 0o644)
}

// Select 按变更语言选择技能：通用安全技能总是启用，语言技能按文件后缀匹配。
func (r *Registry) Select(languages []string) []Skill {
	if !r.enabled {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []Skill
	add := func(name string) {
		if s, ok := r.skills[name]; ok && strings.TrimSpace(s.Body) != "" {
			out = append(out, s)
		}
	}
	for _, name := range []string{"security-best-practices", "security-review"} {
		add(name)
	}
	if contains(languages, "go") {
		add("golang-security")
	}
	if contains(languages, "typescript") || contains(languages, "javascript") {
		add("code-review-typescript")
		add("security-review-javascript")
	}
	return out
}

// Render 把技能渲染为提示词片段，并返回使用的技能名。单个技能按预算截断。
func (r *Registry) Render(selected []Skill) (string, []string) {
	if len(selected) == 0 {
		return "", nil
	}
	budget := r.maxRunes / len(selected)
	var b strings.Builder
	names := make([]string, 0, len(selected))
	for _, s := range selected {
		names = append(names, s.Name)
		fmt.Fprintf(&b, "### Skill: %s（来源：%s）\n%s\n\n", s.Name, s.Source, clip(s.Body, budget))
	}
	return clip(b.String(), r.maxRunes), names
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func clip(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "\n…（已截断）"
}
