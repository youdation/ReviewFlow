// Package github 实现 GitHub PR 的 provider.Provider。
package github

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

	"reviewflow/internal/provider"
)

const (
	defaultBaseURL = "https://api.github.com"
	acceptJSON     = "application/vnd.github+json"
	maxPages       = 30
)

// Client 是 GitHub REST API 的轻量客户端。
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewClient 创建客户端；baseURL 为空时使用 https://api.github.com。
func NewClient(baseURL, token string, timeout time.Duration) *Client {
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: timeout},
	}
}

// Name 实现 provider.Provider。
func (c *Client) Name() string { return "github" }

type pullRequest struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Draft   bool   `json:"draft"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
	Head    struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"base"`
}

type prFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Patch            string `json:"patch"`
	Status           string `json:"status"`
}

// Fetch 实现 provider.Provider：读取 PR 详情与文件 patch，转成统一模型。
func (c *Client) Fetch(ctx context.Context, ref provider.Ref) (*provider.ReviewTarget, error) {
	repo, err := repoPath(ref)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("%s/pulls/%d", repo, ref.Number)

	var pr pullRequest
	if err := c.request(ctx, http.MethodGet, path, nil, nil, &pr, acceptJSON); err != nil {
		return nil, err
	}

	files, err := c.files(ctx, repo, ref.Number)
	if err != nil {
		return nil, err
	}
	changes := make([]provider.Change, 0, len(files))
	for _, f := range files {
		oldPath := f.PreviousFilename
		if oldPath == "" {
			oldPath = f.Filename
		}
		diff := ""
		if f.Patch != "" {
			// GitHub 的 patch 不含 ---/+++ 头，补上后即可复用 unified diff 解析。
			diff = fmt.Sprintf("--- a/%s\n+++ b/%s\n%s\n", oldPath, f.Filename, f.Patch)
		}
		changes = append(changes, provider.Change{OldPath: oldPath, NewPath: f.Filename, Diff: diff})
	}

	sha := pr.Head.SHA
	if sha == "" {
		sha = fmt.Sprintf("pr-%d", ref.Number)
	}
	return &provider.ReviewTarget{
		Key:         sha,
		Title:       pr.Title,
		Description: pr.Body,
		URL:         pr.HTMLURL,
		Draft:       pr.Draft || strings.EqualFold(pr.State, "draft"),
		HeadSHA:     sha,
		Refs: provider.DiffRefs{
			BaseSHA:  pr.Base.SHA,
			HeadSHA:  pr.Head.SHA,
			StartSHA: pr.Base.SHA, // GitHub 行内评论只需要 commit_id + path + line
		},
		Changes: changes,
	}, nil
}

func (c *Client) files(ctx context.Context, repo string, number int) ([]prFile, error) {
	path := fmt.Sprintf("%s/pulls/%d/files", repo, number)
	var all []prFile
	for page := 1; page <= maxPages; page++ {
		params := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		var batch []prFile
		if err := c.request(ctx, http.MethodGet, path, params, nil, &batch, acceptJSON); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// Status 实现 provider.Provider：综合 commit status 与 check runs。
func (c *Client) Status(ctx context.Context, ref provider.Ref, sha string) (string, error) {
	repo, err := repoPath(ref)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("%s/commits/%s/status", repo, url.PathEscape(sha))

	var combined struct {
		State string `json:"state"`
	}
	if err := c.request(ctx, http.MethodGet, path, nil, nil, &combined, acceptJSON); err != nil {
		return "unknown", err
	}

	state := "unknown"
	switch strings.ToLower(combined.State) {
	case "success":
		state = "success"
	case "pending":
		state = "pending"
	case "failure", "error":
		state = "failed"
	}

	// GitHub Actions 等检查通常只体现在 check runs 中。
	var checks struct {
		CheckRuns []struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"check_runs"`
	}
	checkPath := fmt.Sprintf("%s/commits/%s/check-runs", repo, url.PathEscape(sha))
	if err := c.request(ctx, http.MethodGet, checkPath, url.Values{"per_page": {"100"}}, nil, &checks, acceptJSON); err == nil {
		for _, run := range checks.CheckRuns {
			switch strings.ToLower(run.Conclusion) {
			case "failure", "cancelled", "timed_out", "action_required":
				state = "failed"
			default:
				if strings.ToLower(run.Status) != "completed" && state != "failed" {
					state = "pending"
				}
			}
		}
	}
	return state, nil
}

// NoteBodies 实现 provider.Provider：收集 issue 评论、review 评论与 review 正文。
func (c *Client) NoteBodies(ctx context.Context, ref provider.Ref) ([]string, error) {
	repo, err := repoPath(ref)
	if err != nil {
		return nil, err
	}
	paths := []string{
		fmt.Sprintf("%s/issues/%d/comments", repo, ref.Number),
		fmt.Sprintf("%s/pulls/%d/comments", repo, ref.Number),
		fmt.Sprintf("%s/pulls/%d/reviews", repo, ref.Number),
	}
	var bodies []string
	for _, path := range paths {
		for page := 1; page <= maxPages; page++ {
			params := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
			var batch []struct {
				Body string `json:"body"`
			}
			if err := c.request(ctx, http.MethodGet, path, params, nil, &batch, acceptJSON); err != nil {
				return nil, err
			}
			for _, item := range batch {
				if item.Body != "" {
					bodies = append(bodies, item.Body)
				}
			}
			if len(batch) < 100 {
				break
			}
		}
	}
	return bodies, nil
}

// Post 实现 provider.Provider：普通评论走 issues/comments，行内评论走 pulls/comments。
func (c *Client) Post(ctx context.Context, ref provider.Ref, body string, pos *provider.Position) error {
	repo, err := repoPath(ref)
	if err != nil {
		return err
	}
	if pos == nil || pos.Path == "" || pos.Line <= 0 || pos.CommitID == "" {
		path := fmt.Sprintf("%s/issues/%d/comments", repo, ref.Number)
		return c.request(ctx, http.MethodPost, path, nil, map[string]string{"body": body}, nil, acceptJSON)
	}
	path := fmt.Sprintf("%s/pulls/%d/comments", repo, ref.Number)
	payload := map[string]any{
		"body":      body,
		"commit_id": pos.CommitID,
		"path":      pos.Path,
		"line":      pos.Line,
		"side":      "RIGHT",
	}
	return c.request(ctx, http.MethodPost, path, nil, payload, nil, acceptJSON)
}

func repoPath(ref provider.Ref) (string, error) {
	parts := strings.SplitN(strings.Trim(ref.Project, "/"), "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("GitHub 项目格式应为 owner/repo，实际为 %q", ref.Project)
	}
	return fmt.Sprintf("/repos/%s/%s", url.PathEscape(parts[0]), url.PathEscape(parts[1])), nil
}

func (c *Client) request(ctx context.Context, method, path string, params url.Values, body, out any, accept string) error {
	target := c.baseURL + path
	if len(params) > 0 {
		target += "?" + params.Encode()
	}

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("编码 GitHub 请求失败: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("构造 GitHub 请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("请求 GitHub 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("GitHub API %s %s 返回 %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("解码 GitHub 响应失败: %w", err)
		}
	}
	return nil
}
