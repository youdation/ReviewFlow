package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// PRWebhookEvent 是 GitHub "pull_request" 事件所需的最小字段集。
type PRWebhookEvent struct {
	Action     string `json:"action"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Number      int `json:"number"`
	PullRequest struct {
		Draft bool `json:"draft"`
		Head  struct {
			SHA string `json:"sha"`
		} `json:"head"`
		HTMLURL string `json:"html_url"`
	} `json:"pull_request"`
}

// VerifySignature 校验 X-Hub-Signature-256（HMAC-SHA256）。
func VerifySignature(secret string, body []byte, header string) bool {
	if secret == "" || !strings.HasPrefix(header, "sha256=") {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(header, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hmac.Equal(mac.Sum(nil), got)
}

// ShouldReview 判断 PR action 是否需要触发审查。
func ShouldReview(action string) bool {
	switch strings.ToLower(action) {
	case "opened", "reopened", "synchronize", "ready_for_review":
		return true
	default:
		return false
	}
}
