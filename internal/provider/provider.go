// Package provider 定义代码托管平台的统一模型，供审查引擎与 Webhook 层共用。
package provider

import "context"

// Ref 指向一个待审查的 MR/PR。
// Project：GitLab 为数字 ID 或 group/project；GitHub 为 owner/repo。
// Number：GitLab 为 MR iid；GitHub 为 PR number。
type Ref struct {
	Project string
	Number  int
}

// Change 是单个文件的 diff。
type Change struct {
	OldPath string
	NewPath string
	Diff    string
}

// DiffRefs 是行内评论所需的版本引用。
type DiffRefs struct {
	BaseSHA  string
	HeadSHA  string
	StartSHA string
}

// ReviewTarget 是平台无关的正常化审查对象。
type ReviewTarget struct {
	Key         string // 幂等键，通常为 head sha
	Title       string
	Description string
	URL         string
	Draft       bool
	HeadSHA     string
	Refs        DiffRefs
	Changes     []Change
}

// Position 同时携带 GitLab 与 GitHub 所需的行内评论位置字段，
// 各 Provider 只读取自己需要的部分。
type Position struct {
	BaseSHA      string // GitLab
	HeadSHA      string // GitLab
	StartSHA     string // GitLab
	NewPath      string // GitLab
	OldPath      string // GitLab
	NewLine      int    // GitLab
	OldLine      int    // GitLab
	PositionType string

	CommitID string // GitHub
	Path     string // GitHub
	Line     int    // GitHub
	Side     string // GitHub: RIGHT / LEFT
}

// Provider 是代码托管平台的最小接口。
type Provider interface {
	Name() string
	Fetch(ctx context.Context, ref Ref) (*ReviewTarget, error)
	Status(ctx context.Context, ref Ref, sha string) (string, error)
	NoteBodies(ctx context.Context, ref Ref) ([]string, error)
	Post(ctx context.Context, ref Ref, body string, pos *Position) error
}
