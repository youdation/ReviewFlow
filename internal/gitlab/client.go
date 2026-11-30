// Package gitlab 封装 ReviewFlow 用到的 GitLab REST API。
package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const maxPages = 20

// Client 是 GitLab API v4 的轻量客户端。
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewClient 创建客户端。baseURL 形如 https://gitlab.example.com/api/v4。
func NewClient(baseURL, token string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: timeout},
	}
}

// GetMR 获取 MR 详情（含 changes 与 diff_refs）。
func (c *Client) GetMR(ctx context.Context, project string, iid int) (*MRDetail, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/changes", url.PathEscape(project), iid)
	var mr MRDetail
	if _, err := c.request(ctx, http.MethodGet, path, nil, nil, &mr); err != nil {
		return nil, err
	}
	return &mr, nil
}

// ListNotes 列出 MR 上的全部评论（自动翻页），用于幂等检查。
func (c *Client) ListNotes(ctx context.Context, project string, iid int) ([]Note, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/notes", url.PathEscape(project), iid)
	var all []Note
	for page := 1; page <= maxPages; page++ {
		params := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		var notes []Note
		header, err := c.request(ctx, http.MethodGet, path, params, nil, &notes)
		if err != nil {
			return nil, err
		}
		all = append(all, notes...)
		if header.Get("X-Next-Page") == "" {
			break
		}
	}
	return all, nil
}

// CreateDiscussion 创建一条讨论；position 非空时为行内评论。
func (c *Client) CreateDiscussion(ctx context.Context, project string, iid int, body string, position *Position) error {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/discussions", url.PathEscape(project), iid)
	payload := discussionRequest{Body: body, Position: position}
	_, err := c.request(ctx, http.MethodPost, path, nil, payload, nil)
	return err
}

// CommitStatus 返回提交的整体 CI 状态：success / failed / pending / unknown。
func (c *Client) CommitStatus(ctx context.Context, project, sha string) (string, error) {
	path := fmt.Sprintf("/projects/%s/repository/commits/%s/statuses", url.PathEscape(project), url.PathEscape(sha))
	params := url.Values{"per_page": {"100"}}
	var statuses []CommitStatus
	if _, err := c.request(ctx, http.MethodGet, path, params, nil, &statuses); err != nil {
		return "", err
	}
	if len(statuses) == 0 {
		return "unknown", nil
	}

	// 状态按时间倒序返回：同名 job 只看最新一条。
	seen := make(map[string]string)
	failed, pending := false, false
	for _, s := range statuses {
		if _, ok := seen[s.Name]; ok {
			continue
		}
		seen[s.Name] = s.Status
		switch strings.ToLower(s.Status) {
		case "failed", "canceled", "manual":
			failed = true
		case "running", "pending", "created", "waiting_for_resource":
			pending = true
		}
	}
	switch {
	case failed:
		return "failed", nil
	case pending:
		return "pending", nil
	default:
		return "success", nil
	}
}

// request 统一处理 URL、鉴权、错误响应与 JSON 解码，返回响应头供翻页使用。
func (c *Client) request(ctx context.Context, method, path string, params url.Values, body, out any) (http.Header, error) {
	target := c.baseURL + path
	if len(params) > 0 {
		target += "?" + params.Encode()
	}

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("编码请求失败: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 GitLab 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return resp.Header, fmt.Errorf("GitLab API %s %s 返回 %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.Header, fmt.Errorf("解码 GitLab 响应失败: %w", err)
		}
	}
	return resp.Header, nil
}
