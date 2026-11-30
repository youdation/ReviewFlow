package gitlab

import (
	"context"
	"fmt"

	"reviewflow/internal/provider"
)

// Name 实现 provider.Provider。
func (c *Client) Name() string { return "gitlab" }

// Fetch 实现 provider.Provider。
func (c *Client) Fetch(ctx context.Context, ref provider.Ref) (*provider.ReviewTarget, error) {
	mr, err := c.GetMR(ctx, ref.Project, ref.Number)
	if err != nil {
		return nil, err
	}
	sha := mr.DiffRefs.HeadSHA
	if sha == "" {
		sha = mr.SHA
	}
	if sha == "" {
		sha = fmt.Sprintf("mr-%d", ref.Number)
	}
	changes := make([]provider.Change, 0, len(mr.Changes))
	for _, ch := range mr.Changes {
		changes = append(changes, provider.Change{OldPath: ch.OldPath, NewPath: ch.NewPath, Diff: ch.Diff})
	}
	return &provider.ReviewTarget{
		Key:         sha,
		Title:       mr.Title,
		Description: mr.Description,
		URL:         mr.WebURL,
		Draft:       mr.Draft || mr.WorkInProgress,
		HeadSHA:     sha,
		Refs: provider.DiffRefs{
			BaseSHA:  mr.DiffRefs.BaseSHA,
			HeadSHA:  mr.DiffRefs.HeadSHA,
			StartSHA: mr.DiffRefs.StartSHA,
		},
		Changes: changes,
	}, nil
}

// Status 实现 provider.Provider。
func (c *Client) Status(ctx context.Context, ref provider.Ref, sha string) (string, error) {
	return c.CommitStatus(ctx, ref.Project, sha)
}

// NoteBodies 实现 provider.Provider。
func (c *Client) NoteBodies(ctx context.Context, ref provider.Ref) ([]string, error) {
	notes, err := c.ListNotes(ctx, ref.Project, ref.Number)
	if err != nil {
		return nil, err
	}
	bodies := make([]string, 0, len(notes))
	for _, n := range notes {
		if !n.System {
			bodies = append(bodies, n.Body)
		}
	}
	return bodies, nil
}

// Post 实现 provider.Provider。
func (c *Client) Post(ctx context.Context, ref provider.Ref, body string, pos *provider.Position) error {
	var position *Position
	if pos != nil && pos.BaseSHA != "" && pos.HeadSHA != "" && pos.StartSHA != "" && pos.NewPath != "" && pos.NewLine > 0 {
		position = &Position{
			BaseSHA:      pos.BaseSHA,
			HeadSHA:      pos.HeadSHA,
			StartSHA:     pos.StartSHA,
			NewPath:      pos.NewPath,
			NewLine:      pos.NewLine,
			PositionType: "text",
		}
	}
	return c.CreateDiscussion(ctx, ref.Project, ref.Number, body, position)
}
