package mailsync

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
)

// Settings are the Local Operator's sync preferences, in seconds.
type Settings struct {
	PollSeconds      int       `json:"poll_seconds"`
	ReconcileSeconds int       `json:"reconcile_seconds"`
	OverlapSeconds   int       `json:"overlap_seconds"`
	OfflineSeconds   int       `json:"offline_seconds"`
	UpdatedAt        time.Time `json:"updated_at,omitzero"`
}

var ErrInvalidSettings = errors.New("poll every 1 minute to 24 hours, reconcile every 1 hour to 7 days, overlap 1 minute to 24 hours, offline threshold 5 minutes to 7 days")

func (c Settings) Poll() time.Duration      { return time.Duration(c.PollSeconds) * time.Second }
func (c Settings) Reconcile() time.Duration { return time.Duration(c.ReconcileSeconds) * time.Second }
func (c Settings) Overlap() time.Duration   { return time.Duration(c.OverlapSeconds) * time.Second }
func (c Settings) Offline() time.Duration   { return time.Duration(c.OfflineSeconds) * time.Second }

func (c Settings) valid() bool {
	return c.PollSeconds >= 60 && c.PollSeconds <= 86400 && c.ReconcileSeconds >= 3600 && c.ReconcileSeconds <= 7*86400 &&
		c.OverlapSeconds >= 60 && c.OverlapSeconds <= 86400 && c.OfflineSeconds >= 300 && c.OfflineSeconds <= 7*86400
}

func (s *Service) settings(ctx context.Context, q rowQuerier) (Settings, error) {
	var c Settings
	var updated string
	err := q.QueryRowContext(ctx, `SELECT poll_seconds,reconcile_seconds,overlap_seconds,offline_seconds,updated_at FROM mail_sync_settings WHERE id=1`).
		Scan(&c.PollSeconds, &c.ReconcileSeconds, &c.OverlapSeconds, &c.OfflineSeconds, &updated)
	c.UpdatedAt = parseTime(updated)
	return c, err
}

func (s *Service) Settings(ctx context.Context, actor access.Actor) (Settings, error) {
	if err := s.check(ctx, actor, "read", "mail-sync-config", false); err != nil {
		return Settings{}, err
	}
	return s.settings(ctx, s.db.Read)
}

// UpdateSettings validates bounds and records the change in the audit log.
func (s *Service) UpdateSettings(ctx context.Context, actor access.Actor, in Settings) (Settings, error) {
	if err := access.Check(ctx, s.db, actor, "manage", access.Resource{ID: "mail-sync-config", Scope: "local"}, false); err != nil {
		return Settings{}, err
	}
	current, err := s.settings(ctx, s.db.Read)
	if err != nil {
		return Settings{}, err
	}
	if in.OverlapSeconds == 0 {
		in.OverlapSeconds = current.OverlapSeconds
	}
	if in.OfflineSeconds == 0 {
		in.OfflineSeconds = current.OfflineSeconds
	}
	if !in.valid() {
		return Settings{}, ErrInvalidSettings
	}
	in.UpdatedAt = s.Now()
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE mail_sync_settings SET poll_seconds=?,reconcile_seconds=?,overlap_seconds=?,offline_seconds=?,updated_at=? WHERE id=1`,
			in.PollSeconds, in.ReconcileSeconds, in.OverlapSeconds, in.OfflineSeconds, timestamp(in.UpdatedAt))
		return err
	})
	if err != nil {
		return Settings{}, err
	}
	return in, audit.Append(context.WithoutCancel(ctx), s.db, audit.Record{Actor: actor.ID, Action: "manage", Scope: "local", Resource: "mail-sync-config", Outcome: "changed"})
}
