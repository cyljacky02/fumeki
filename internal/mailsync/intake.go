package mailsync

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
)

const roundSelect = `SELECT r.id,r.scope_id,r.window_start,r.window_end,e.state,e.reason,e.retry_at,
  coalesce((SELECT sum(p.pages) FROM mail_folder_progress p WHERE p.round_id=r.id),0),
  coalesce((SELECT sum(p.items) FROM mail_folder_progress p WHERE p.round_id=r.id),0)
  FROM mail_intake_rounds r JOIN mail_intake_events e ON e.seq=(SELECT seq FROM mail_intake_events WHERE round_id=r.id ORDER BY seq DESC LIMIT 1)`

type rowScanner interface{ Scan(...any) error }

func scanRound(row rowScanner) (Round, error) {
	var r Round
	var start, end, retry string
	err := row.Scan(&r.ID, &r.ScopeID, &start, &end, &r.State, &r.Reason, &retry, &r.Pages, &r.Items)
	if errors.Is(err, sql.ErrNoRows) {
		return Round{}, ErrNotFound
	}
	r.WindowStart, r.WindowEnd = parseTime(start), parseTime(end)
	if t := parseTime(retry); !t.IsZero() {
		r.RetryAt = &t
	}
	return r, err
}

func readRound(ctx context.Context, q rowQuerier, id string) (Round, error) {
	return scanRound(q.QueryRowContext(ctx, roundSelect+` WHERE r.id=?`, id))
}

func (s *Service) Rounds(ctx context.Context, actor access.Actor, limit int) ([]Round, error) {
	if err := s.check(ctx, actor, "read", "mail-intake", false); err != nil {
		return nil, err
	}
	rows, err := s.db.Read.QueryContext(ctx, roundSelect+` ORDER BY r.seq DESC LIMIT ?`, boundedLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Round, 0)
	for rows.Next() {
		round, err := scanRound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, round)
	}
	return out, rows.Err()
}

// StartIntake creates a round and durable worker job in the same transaction.
// Repeated clicks return the active round and reapply the idempotent enqueue.
func (s *Service) StartIntake(ctx context.Context, actor access.Actor, enqueue EnqueueIntakeFunc) (Round, error) {
	if err := s.check(ctx, actor, "manage", "mail-intake", false); err != nil {
		return Round{}, err
	}
	return s.startIntake(ctx, enqueue)
}

func (s *Service) startIntake(ctx context.Context, enqueue EnqueueIntakeFunc) (Round, error) {
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	var result Round
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		scope, err := latestScope(ctx, tx)
		if err != nil {
			return err
		}
		result, err = scanRound(tx.QueryRowContext(ctx, roundSelect+` WHERE r.scope_id=? AND e.state IN ('queued','running','retry_wait') ORDER BY r.seq DESC LIMIT 1`, scope.ID))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if errors.Is(err, ErrNotFound) {
			now := time.Now().UTC()
			result = Round{ID: opaqueID(), ScopeID: scope.ID, State: "queued", WindowStart: now.AddDate(0, 0, -scope.Days), WindowEnd: now}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mail_intake_rounds(id,scope_id,window_start,window_end) VALUES(?,?,?,?)`, result.ID, result.ScopeID, timestamp(result.WindowStart), timestamp(result.WindowEnd)); err != nil {
				return err
			}
			if err := recordRound(ctx, tx, result.ID, "queued", "", time.Time{}); err != nil {
				return err
			}
			if err := s.enqueueScopeExclusions(ctx, tx, scope, now); err != nil {
				return err
			}
			for _, id := range scope.FolderIDs {
				if _, err := tx.ExecContext(ctx, `INSERT INTO mail_folder_progress(round_id,folder_id) VALUES(?,?)`, result.ID, id); err != nil {
					return err
				}
			}
		}
		if enqueue != nil {
			return enqueue(ctx, tx, result.ID)
		}
		return nil
	})
	if err != nil {
		return Round{}, err
	}
	return result, nil
}

// Intake is the synchronous entry point. A queue worker uses RunIntake with a
// specific round ID so a delayed job cannot adopt a replacement scope.
func (s *Service) Intake(ctx context.Context, actor access.Actor) (Round, error) {
	if err := s.check(ctx, actor, "manage", "mail-intake", false); err != nil {
		return Round{}, err
	}
	r, err := s.startIntake(ctx, nil)
	if err != nil {
		return Round{}, err
	}
	return s.runIntake(ctx, r.ID)
}

func (s *Service) RunIntake(ctx context.Context, actor access.Actor, roundID string) (Round, error) {
	if err := s.check(ctx, actor, "work", roundID, false); err != nil {
		return Round{}, err
	}
	return s.runIntake(ctx, roundID)
}

func (s *Service) runIntake(ctx context.Context, roundID string) (Round, error) {
	if !s.intakeMu.TryLock() {
		return Round{}, ErrIntakeBusy
	}
	defer s.intakeMu.Unlock()
	r, err := readRound(ctx, s.db.Read, roundID)
	if err != nil {
		return Round{}, err
	}
	switch r.State {
	case "complete", "superseded", "blocked":
		return r, nil
	case "retry_wait":
		if r.RetryAt != nil && time.Until(*r.RetryAt) > 0 {
			return r, &Failure{Kind: FailureKind(r.Reason), RetryAfter: time.Until(*r.RetryAt)}
		}
	}
	if err := s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := readRound(ctx, tx, roundID)
		if err != nil {
			return err
		}
		if current.State == "superseded" || current.State == "running" {
			return nil
		}
		return recordRound(ctx, tx, roundID, "running", "", time.Time{})
	}); err != nil {
		return r, err
	}
	for {
		complete, err := s.runPage(ctx, r)
		if err != nil || complete {
			final, readErr := readRound(ctx, s.db.Read, roundID)
			if readErr == nil {
				r = final
			}
			return r, err
		}
	}
}

func recordRound(ctx context.Context, tx *sql.Tx, roundID, state, reason string, retry time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO mail_intake_events(round_id,state,reason,recorded_at,retry_at) VALUES(?,?,?,?,?)`, roundID, state, reason, timestamp(time.Now()), timestamp(retry))
	return err
}

func (s *Service) runPage(ctx context.Context, r Round) (bool, error) {
	// Scope changes are serialized with a single page fetch and commit. A
	// queued job never starts a page after its scope revision is superseded.
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	scope, err := latestScope(ctx, s.db.Read)
	if err != nil {
		return false, err
	}
	if scope.ID != r.ScopeID {
		return true, nil
	}
	var folder, next string
	var pages int
	err = s.db.Read.QueryRowContext(ctx, `SELECT folder_id,next_link,pages FROM mail_folder_progress WHERE round_id=? AND done=0 ORDER BY rowid LIMIT 1`, r.ID).Scan(&folder, &next, &pages)
	if errors.Is(err, sql.ErrNoRows) {
		return true, s.db.Write(ctx, func(tx *sql.Tx) error { return recordRound(ctx, tx, r.ID, "complete", "", time.Time{}) })
	}
	if err != nil {
		return false, err
	}
	if pages >= 1000 {
		return false, s.pageFailure(ctx, r.ID, &Failure{Kind: FailureInvalid})
	}
	src, err := s.activeSource()
	if err != nil {
		return false, s.pageFailure(ctx, r.ID, err)
	}
	// MailSource binds requests to scope.mailbox (DeviceAuth bearer or pinned Outlook Store).
	m, err := src.mailbox(ctx)
	if err != nil {
		return false, s.pageFailure(ctx, r.ID, err)
	}
	if scope.mailbox != m {
		return false, s.pageFailure(ctx, r.ID, ErrMailboxChanged)
	}
	messages, continuation, err := src.messages(ctx, m, folder, r.WindowStart, r.WindowEnd, next)
	if err != nil {
		return false, s.pageFailure(ctx, r.ID, err)
	}
	for _, msg := range messages {
		if !validGraphID(msg.ID) {
			return false, s.pageFailure(ctx, r.ID, &Failure{Kind: FailureInvalid})
		}
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		now := time.Now()
		for _, msg := range messages {
			item, err := persistItem(ctx, tx, m, r, folder, msg, now)
			if err != nil {
				return err
			}
			if s.enqueue != nil {
				if err := s.enqueue(ctx, tx, item.ID, item.Fingerprint, item.Reason, msg.Headers); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET next_link=?,done=?,pages=pages+1,items=items+? WHERE round_id=? AND folder_id=?`, continuation, continuation == "", len(messages), r.ID, folder)
		return err
	})
	return false, err
}

func (s *Service) pageFailure(ctx context.Context, roundID string, cause error) error {
	var failure *Failure
	reason, state, retry := "mailbox_changed", "blocked", time.Time{}
	switch {
	case errors.As(cause, &failure):
		safe := *failure
		reason = string(safe.Kind)
		if safe.Retryable() {
			state = "retry_wait"
			if safe.RetryAfter <= 0 {
				safe.RetryAfter = 15 * time.Second
			}
			retry = time.Now().Add(safe.RetryAfter)
		}
		cause = &safe
	case !errors.Is(cause, ErrMailboxChanged):
		return cause
	}
	if err := s.db.Write(ctx, func(tx *sql.Tx) error { return recordRound(ctx, tx, roundID, state, reason, retry) }); err != nil {
		return err
	}
	return cause
}
