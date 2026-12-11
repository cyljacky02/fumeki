package app

import (
	"context"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/jobs"
	"github.com/cyljacky02/fumeki/internal/mailsync"
)

// Backlog is the local Processing Backlog: evidence, exclusion and Codex
// analysis work queued, retrying or needing attention, separate from
// upstream sync health.
type Backlog struct {
	Kinds     []jobs.KindBacklog `json:"kinds"`
	Attention []jobs.Job         `json:"attention"`
}

// Health is the System Health view. Its three parts are kept separate so an
// operator can tell upstream sync problems, local backlog and folder scope
// apart (story 44).
type Health struct {
	Sync     mailsync.SyncHealth `json:"sync"`
	Backlog  Backlog             `json:"processing_backlog"`
	Boundary mailsync.Boundary   `json:"observation_boundary"`
}

func (a *App) Health(ctx context.Context, actor access.Actor) (Health, error) {
	if err := access.Check(ctx, a.DB, actor, "read", access.Resource{Scope: "local", ID: "health"}, false); err != nil {
		return Health{}, err
	}
	sync, err := a.Mail.Health(ctx, actor)
	if err != nil {
		return Health{}, err
	}
	out := Health{Sync: sync, Boundary: sync.Boundary, Backlog: Backlog{Attention: []jobs.Job{}}}
	if out.Backlog.Kinds, err = jobs.Backlog(ctx, a.DB); err != nil {
		return Health{}, err
	}
	list, err := jobs.List(ctx, a.DB)
	if err != nil {
		return Health{}, err
	}
	for _, j := range list {
		if j.State == "needs_attention" || j.State == "retry_wait" {
			out.Backlog.Attention = append(out.Backlog.Attention, j)
		}
	}
	return out, nil
}
