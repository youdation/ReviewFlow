package review

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxAIFindings  = 15
	maxAIDiffRunes = 24000
	maxFieldRunes  = 800
)

// Backend 是 AI 提供方类型。
type Backend string

const (
	BackendOpenAI      Backend = "openai"
	BackendOpenCode    Backend = "opencode"
	BackendOpenCodeCLI Backend = "opencode-cli"
)

// Config 是 AI 客户端配置。opencode 后端复用 OpenCode 服务中已配置的模型与凭据，
// 不需要单独的 API key。
type Config struct {
	Backend Backend
	BaseURL string
	APIKey  string
	Model   string
	Timeout time.Duration

	OpenCodeBaseURL    string
	OpenCodeProviderID string
	OpenCodeModelID    string
	OpenCodeVariant    string
	OpenCodePassword   string
	OpenCodeAgent      string

	// CLI 后端：本机 opencode 可执行文件路径（留空自动查找）与模型引用。
	OpenCodeCLI      string
	OpenCodeModelRef string
}

// AIClient 负责生成审查结果，支持 OpenAI 兼容接口与 OpenCode 服务。
type AIClient struct {
	cfg  Config
	http *http.Client
}

// NewClient 创建 AI 客户端。
func NewClient(cfg Config) *AIClient {
	if cfg.Backend == "" {
		cfg.Backend = BackendOpenAI
	}
	if cfg.OpenCodeBaseURL == "" {
		cfg.OpenCodeBaseURL = "http://127.0.0.1:4096"
	}
	if cfg.OpenCodeProviderID == "" {
		cfg.OpenCodeProviderID = "opencode"
	}
	if cfg.OpenCodeAgent == "" {
		cfg.OpenCodeAgent = "plan"
	}
	return &AIClient{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}
}

// NewAIClient 是 OpenAI 兼容后端的便捷构造函数（保持旧调用方式）。
func NewAIClient(baseURL, apiKey, model string, timeout time.Duration) *AIClient {
	return NewClient(Config{
		Backend: BackendOpenAI,
		BaseURL: baseURL,
		APIKey:  apiKey,
		Model:   model,
		Timeout: timeout,
	})
}

// Enabled 报告是否有可用的 AI 后端。
func (c *AIClient) Enabled() bool {
	if c == nil {
		return false
	}
	if c.cfg.Backend == BackendOpenCode || c.cfg.Backend == BackendOpenCodeCLI {
		return true
	}
	return c.cfg.APIKey != ""
}

// AIInput 是发给模型的审查上下文。
type AIInput struct {
	Title       string
	Description string
	Diff        string
	StaticNotes []string
	Skills      string // 由 skills.Registry 渲染的技能指导
}

// AIFinding 是模型输出的单条原始意见。
type AIFinding struct {
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	File       string `json:"file"`
	Line       any    `json:"line"`
	Suggestion string `json:"suggestion"`
}

// AIResult 是模型输出的整体结果。
type AIResult struct {
	Summary  string      `json:"summary"`
	Findings []AIFinding `json:"findings"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

const systemPrompt = `你是一名资深代码审查专家，按 GitLab MR / GitHub PR 最佳实践审查代码变更。
审查维度：正确性、安全性、可读性与命名、性能、可维护性、边界情况与异常处理、测试覆盖、文档/注释是否需要同步。
分级规则（必须严格使用）：
- BLOCKER：必须修复才能合并（逻辑错误、安全漏洞、数据丢失、破坏性变更、CI 失败）。
- SUGGESTION：建议改进（设计、边界处理、缺少测试、命名不清）。
- NIT：可选的小问题（风格、拼写、轻微冗余）。
- Question：需要作者澄清的疑问。

只输出合法 JSON，不要 markdown 代码块，不要任何额外解释，也不要调用任何工具。格式：
{"summary":"整体评价，1-3 句","findings":[{"severity":"SUGGESTION","title":"一句话标题","detail":"问题及其原因","file":"diff 中的新文件路径或空字符串","line":123,"suggestion":"具体修改建议或代码片段"}]}

约束：
1. 只依据提供的 diff 与描述，不臆测未展示的代码。
2. 每个问题单独一条，最多 15 条，按严重程度从高到低排序。
3. file/line 必须来自 diff 中 @@ 头的新文件行号；不确定时 file 与 line 置空。
4. 好的地方在 summary 中肯定，不要为凑数捏造问题。
5. 不要重复以下已由确定性静态检查覆盖的问题：`

// Review 调用配置的 AI 后端并返回标准化后的审查结果。
func (c *AIClient) Review(ctx context.Context, input AIInput) (*AIResult, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("AI 未配置")
	}

	var content strings.Builder
	fmt.Fprintf(&content, "MR/PR 标题：%s\n\n描述：\n%s\n\n", input.Title, input.Description)
	if len(input.StaticNotes) > 0 {
		content.WriteString("已覆盖的静态检查：\n- " + strings.Join(input.StaticNotes, "\n- ") + "\n\n")
	}
	content.WriteString("Diff（unified format，新增行的行号来自 @@ 头）：\n")
	content.WriteString(clip(input.Diff, maxAIDiffRunes))

	system := systemPrompt
	if input.Skills != "" {
		system += "\n\n以下是本次审查启用的技能（Skill）指导，必须严格遵循；与输出格式要求冲突时，以 JSON 输出要求为准：\n" + input.Skills
	}
	if len(input.StaticNotes) > 0 {
		system += "\n已由静态检查覆盖的问题（不要重复报告）：" + strings.Join(input.StaticNotes, "；")
	}

	var raw string
	var err error
	switch c.cfg.Backend {
	case BackendOpenCode:
		raw, err = c.generateOpenCode(ctx, system+"\n\n"+content.String())
	case BackendOpenCodeCLI:
		raw, err = c.generateOpenCodeCLI(ctx, system+"\n\n"+content.String())
	default:
		raw, err = c.generateOpenAI(ctx, system, content.String())
	}
	if err != nil {
		return nil, err
	}
	return parseAIResult(raw)
}

// generateOpenAI 调用 OpenAI 兼容的 Chat Completions 接口。
func (c *AIClient) generateOpenAI(ctx context.Context, system, user string) (string, error) {
	payload := map[string]any{
		"model": c.cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"temperature": 0.1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("编码 AI 请求失败: %w", err)
	}
	target := strings.TrimRight(c.cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("构造 AI 请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用 AI 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", fmt.Errorf("读取 AI 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("AI 返回 %d: %s", resp.StatusCode, clip(strings.TrimSpace(string(raw)), 300))
	}
	var chat chatResponse
	if err := json.Unmarshal(raw, &chat); err != nil {
		return "", fmt.Errorf("解析 AI 响应失败: %w", err)
	}
	if len(chat.Choices) == 0 {
		return "", fmt.Errorf("AI 响应中没有 choices")
	}
	return chat.Choices[0].Message.Content, nil
}

// generateOpenCodeCLI 直接调用本机 opencode run：提示词走 stdin，
// 输出使用 --format json 的 JSONL 事件，提取其中的 text 片段。
func (c *AIClient) generateOpenCodeCLI(ctx context.Context, prompt string) (string, error) {
	exe := c.cfg.OpenCodeCLI
	if exe == "" {
		exe = findOpenCodeCLI()
	}
	if exe == "" {
		return "", fmt.Errorf("找不到本机 opencode CLI，请设置 RF_OPENCODE_CLI 可执行文件路径")
	}

	args := []string{"run", "--format", "json", "--archived"}
	if model := openCodeModelRef(c.cfg); model != "" {
		args = append(args, "--model", model)
	}
	if c.cfg.OpenCodeAgent != "" {
		args = append(args, "--agent", c.cfg.OpenCodeAgent)
	}

	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("opencode CLI 执行失败: %v: %s", err, clip(strings.TrimSpace(stderr.String()), 300))
	}

	text := parseOpenCodeCLIOutput(stdout.String())
	if text == "" {
		return "", fmt.Errorf("opencode CLI 未返回文本回复: %s", clip(strings.TrimSpace(stdout.String()), 300))
	}
	return text, nil
}

// findOpenCodeCLI 优先查找 Windows 的 .cmd shim，避免被执行策略拦截的 .ps1。
func findOpenCodeCLI() string {
	for _, name := range []string{"opencode.cmd", "opencode"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

// openCodeModelRef 生成 provider/model#variant 引用。
func openCodeModelRef(cfg Config) string {
	if cfg.OpenCodeModelRef != "" {
		return cfg.OpenCodeModelRef
	}
	if cfg.OpenCodeProviderID == "" || cfg.OpenCodeModelID == "" {
		return ""
	}
	ref := cfg.OpenCodeProviderID + "/" + cfg.OpenCodeModelID
	if cfg.OpenCodeVariant != "" {
		ref += "#" + cfg.OpenCodeVariant
	}
	return ref
}

// parseOpenCodeCLIOutput 从 opencode run --format json 的 JSONL 输出中提取文本。
func parseOpenCodeCLIOutput(output string) string {
	var text strings.Builder
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var event struct {
			Type string `json:"type"`
			Part struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"part"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}
		if event.Type == "text" && event.Part.Text != "" {
			text.WriteString(event.Part.Text)
		}
	}
	return text.String()
}

// generateOpenCode 通过 OpenCode 服务创建一个只读 plan session，
// 使用 OpenCode 中配置的模型与凭据生成文本，结束后删除 session。
func (c *AIClient) generateOpenCode(ctx context.Context, prompt string) (string, error) {
	sessionID, err := c.ocCreateSession(ctx)
	if err != nil {
		return "", err
	}
	defer c.ocDeleteSession(sessionID)

	if err := c.ocPrompt(ctx, sessionID, prompt); err != nil {
		return "", err
	}
	if err := c.ocWait(ctx, sessionID); err != nil {
		return "", err
	}
	msgs, err := c.ocMessages(ctx, sessionID)
	if err != nil {
		return "", err
	}
	for _, m := range msgs {
		if m.Type != "assistant" {
			continue
		}
		var text strings.Builder
		for _, part := range m.Content {
			if part.Type == "text" && part.Text != "" {
				text.WriteString(part.Text)
			}
		}
		if text.Len() > 0 {
			return text.String(), nil
		}
	}
	return "", fmt.Errorf("OpenCode 未返回文本回复")
}

type ocMessage struct {
	Type    string `json:"type"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func (c *AIClient) ocCreateSession(ctx context.Context) (string, error) {
	payload := map[string]any{"agent": c.cfg.OpenCodeAgent}
	if c.cfg.OpenCodeProviderID != "" && c.cfg.OpenCodeModelID != "" {
		model := map[string]string{
			"providerID": c.cfg.OpenCodeProviderID,
			"id":         c.cfg.OpenCodeModelID,
		}
		if c.cfg.OpenCodeVariant != "" {
			model["variant"] = c.cfg.OpenCodeVariant
		}
		payload["model"] = model
	}
	var resp struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.ocRequest(ctx, http.MethodPost, "/api/session", payload, &resp); err != nil {
		return "", err
	}
	if resp.Data.ID == "" {
		return "", fmt.Errorf("OpenCode 创建 session 未返回 id")
	}
	return resp.Data.ID, nil
}

func (c *AIClient) ocPrompt(ctx context.Context, sessionID, text string) error {
	path := "/api/session/" + url.PathEscape(sessionID) + "/prompt"
	return c.ocRequest(ctx, http.MethodPost, path, map[string]string{"text": text}, nil)
}

func (c *AIClient) ocWait(ctx context.Context, sessionID string) error {
	path := "/api/experimental/session/" + url.PathEscape(sessionID) + "/wait"
	return c.ocRequest(ctx, http.MethodPost, path, nil, nil)
}

func (c *AIClient) ocMessages(ctx context.Context, sessionID string) ([]ocMessage, error) {
	params := url.Values{"type": {"assistant"}, "order": {"desc"}, "limit": {"10"}}
	path := "/api/session/" + url.PathEscape(sessionID) + "/message?" + params.Encode()
	var resp struct {
		Data []ocMessage `json:"data"`
	}
	if err := c.ocRequest(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

func (c *AIClient) ocDeleteSession(sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path := "/api/session/" + url.PathEscape(sessionID)
	_ = c.ocRequest(ctx, http.MethodDelete, path, nil, nil)
}

// ocRequest 统一处理 OpenCode 服务的鉴权与响应。密码优先取配置，其次读取
// ~/.config/opencode/service.json 或 OPENCODE_PASSWORD 环境变量。
func (c *AIClient) ocRequest(ctx context.Context, method, path string, body, out any) error {
	target := strings.TrimRight(c.cfg.OpenCodeBaseURL, "/") + path
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("编码 OpenCode 请求失败: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("构造 OpenCode 请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if password := c.ocPassword(); password != "" {
		credential := base64.StdEncoding.EncodeToString([]byte("opencode:" + password))
		req.Header.Set("Authorization", "Basic "+credential)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("请求 OpenCode 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("读取 OpenCode 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("OpenCode API %s %s 返回 %d: %s", method, path, resp.StatusCode, clip(strings.TrimSpace(string(raw)), 300))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析 OpenCode 响应失败: %w", err)
		}
	}
	return nil
}

func (c *AIClient) ocPassword() string {
	if c.cfg.OpenCodePassword != "" {
		return c.cfg.OpenCodePassword
	}
	if v := os.Getenv("OPENCODE_PASSWORD"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return readServicePassword(filepath.Join(home, ".config", "opencode", "service.json"))
}

func readServicePassword(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var file struct {
		Password string `json:"password"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return ""
	}
	return file.Password
}

// parseAIResult 从模型输出中提取 JSON，容忍 ```json 代码块和前后说明文字。
func parseAIResult(content string) (*AIResult, error) {
	text := strings.TrimSpace(content)
	if strings.HasPrefix(text, "```") {
		if end := strings.LastIndex(text, "```"); end > 3 {
			text = strings.TrimSpace(text[3:end])
		}
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("AI 输出中未找到 JSON 对象")
	}
	var result AIResult
	if err := json.Unmarshal([]byte(text[start:end+1]), &result); err != nil {
		return nil, fmt.Errorf("解析 AI JSON 失败: %w", err)
	}
	return &result, nil
}

// toFindings 把 AI 输出收敛为标准 Finding 并限制长度与数量。
func toFindings(result *AIResult) []Finding {
	if result == nil {
		return nil
	}
	out := make([]Finding, 0, len(result.Findings))
	for _, raw := range result.Findings {
		if len(out) >= maxAIFindings {
			break
		}
		title := strings.TrimSpace(clip(raw.Title, 200))
		if title == "" {
			continue
		}
		out = append(out, Finding{
			Severity:   NormalizeSeverity(raw.Severity),
			Title:      title,
			Detail:     strings.TrimSpace(clip(raw.Detail, maxFieldRunes)),
			File:       strings.TrimSpace(clip(raw.File, 300)),
			Line:       toInt(raw.Line),
			Suggestion: strings.TrimSpace(clip(raw.Suggestion, maxFieldRunes)),
			Source:     "ai",
		})
	}
	return out
}

func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return 0
		}
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		if i < 0 {
			return 0
		}
		return int(i)
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0
		}
		return i
	default:
		return 0
	}
}

func clip(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "\n…（已截断）"
}
