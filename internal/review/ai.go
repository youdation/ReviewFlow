package review

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxAIFindings  = 15
	maxAIDiffRunes = 24000
	maxFieldRunes  = 800
)

// AIClient 调用 OpenAI 兼容的 Chat Completions 接口。
type AIClient struct {
	baseURL string
	apiKey  string
	model   string
	http    *http.Client
}

// NewAIClient 创建 AI 客户端；apiKey 为空时 Enabled() 返回 false。
func NewAIClient(baseURL, apiKey, model string, timeout time.Duration) *AIClient {
	return &AIClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		http:    &http.Client{Timeout: timeout},
	}
}

// Enabled 报告是否配置了可用的 AI key。
func (c *AIClient) Enabled() bool { return c != nil && c.apiKey != "" }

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

const systemPrompt = `你是一名资深代码审查专家，按 GitLab MR 最佳实践审查代码变更。
审查维度：正确性、安全性、可读性与命名、性能、可维护性、边界情况与异常处理、测试覆盖、文档/注释是否需要同步。
分级规则（必须严格使用）：
- BLOCKER：必须修复才能合并（逻辑错误、安全漏洞、数据丢失、破坏性变更、CI 失败）。
- SUGGESTION：建议改进（设计、边界处理、缺少测试、命名不清）。
- NIT：可选的小问题（风格、拼写、轻微冗余）。
- Question：需要作者澄清的疑问。

只输出合法 JSON，不要 markdown 代码块，不要任何额外解释。格式：
{"summary":"整体评价，1-3 句","findings":[{"severity":"SUGGESTION","title":"一句话标题","detail":"问题及其原因","file":"diff 中的新文件路径或空字符串","line":123,"suggestion":"具体修改建议或代码片段"}]}

约束：
1. 只依据提供的 diff 与描述，不臆测未展示的代码。
2. 每个问题单独一条，最多 15 条，按严重程度从高到低排序。
3. file/line 必须来自 diff 中 @@ 头的新文件行号；不确定时 file 与 line 置空。
4. 好的地方在 summary 中肯定，不要为凑数捏造问题。
5. 不要重复以下已由确定性静态检查覆盖的问题：`

// Review 调用模型并返回审查结果。
func (c *AIClient) Review(ctx context.Context, input AIInput) (*AIResult, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("AI 未配置")
	}

	var content strings.Builder
	fmt.Fprintf(&content, "MR 标题：%s\n\nMR 描述：\n%s\n\n", input.Title, input.Description)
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
	payload := map[string]any{
		"model": c.model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": content.String()},
		},
		"temperature": 0.1,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("编码 AI 请求失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造 AI 请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用 AI 失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 AI 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("AI 返回 %d: %s", resp.StatusCode, clip(strings.TrimSpace(string(raw)), 300))
	}

	var chat chatResponse
	if err := json.Unmarshal(raw, &chat); err != nil {
		return nil, fmt.Errorf("解析 AI 响应失败: %w", err)
	}
	if len(chat.Choices) == 0 {
		return nil, fmt.Errorf("AI 响应中没有 choices")
	}

	result, err := parseAIResult(chat.Choices[0].Message.Content)
	if err != nil {
		return nil, err
	}
	return result, nil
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
