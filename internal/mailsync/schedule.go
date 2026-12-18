package mailsync

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
)

// TickResult reports what one scheduler wake-up decided.
type TickResult struct {
	Poll      *Round `json:"poll,omitempty"`
	Reconcile *Round `json:"reconcile,omitempty"`
	// Paused names the source-wide blocker (for example reauth_required)
	// that stops automatic polling until the operator acts.
	Paused string `json:"paused,omitempty"`
}

// sourceWideBlocks pause automatic polling: retrying cannot help until the
// operator re-authenticates or fixes configuration.
var sourceWideBlocks = []string{
	string(FailureReauth), string(FailureNotConfigured), string(FailureOAuth), string(FailureWriteScope),
	string(FailureGuard), string(FailureKeychain), "mailbox_changed", "source_changed",
}

// Tick is one scheduler wake-up: it enqueues a poll round when the polling
// interval elapsed and none is active, and a reconciliation round when the
// reconciliation interval elapsed. Overlapping rounds are never started.
func (s *Service) Tick(ctx context.Context, enqueue EnqueueRoundFunc) (TickResult, error) {
	var out TickResult
	scope, err := latestScope(ctx, s.db.Read)
	if errors.Is(err, ErrNoScope) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	settings, err := s.settings(ctx, s.db.Read)
	if err != nil {
		return out, err
	}
	now := s.Now()
	last, err := s.rounds(ctx, ` WHERE r.scope_id=? AND r.kind IN ('poll','baseline')`, 1, scope.ID)
	if err != nil {
		return out, err
	}
	pollDue := len(last) == 0
	if len(last) == 1 {
		switch l := last[0]; {
		case l.State == "queued" || l.State == "running" || l.State == "retry_wait":
		case l.State == "blocked" && slices.Contains(sourceWideBlocks, l.Reason) && !l.UpdatedAt.Before(s.startedAt):
			// Paused until the operator fixes the cause. Re-authentication
			// and configuration changes need the instance lock, so they
			// happen across a restart: a block from before this process
			// started gets exactly one fresh attempt (story 37), never a loop.
			out.Paused = l.Reason
		case l.State == "blocked" && slices.Contains(sourceWideBlocks, l.Reason):
			pollDue = true
		default:
			pollDue = now.Sub(l.QueuedAt) >= settings.Poll()
		}
	}
	if out.Paused != "" {
		return out, nil
	}
	if pollDue {
		trigger := "schedule"
		round, err := s.startRound(ctx, RoundRequest{Kind: RoundPoll, Trigger: trigger}, enqueue)
		switch {
		case err == nil:
			out.Poll = &round
		case !errors.Is(err, ErrFoldersBlocked):
			return out, err
		}
	}
	// Targeted reconciliations (one folder after a 410, a narrow manual
	// range) never postpone the full scheduled one.
	lastReconcile, err := s.rounds(ctx, ` WHERE r.scope_id=? AND r.kind='reconcile' AND r.trigger='schedule'`, 1, scope.ID)
	if err != nil {
		return out, err
	}
	reconcileDue := false
	if len(lastReconcile) == 0 {
		var baselines int
		if err := s.db.Read.QueryRowContext(ctx, `SELECT count(*) FROM mail_sync_checkpoints WHERE scope_id=? AND baseline_established_at<>''`, scope.ID).Scan(&baselines); err != nil {
			return out, err
		}
		reconcileDue = baselines > 0
	} else if l := lastReconcile[0]; l.State != "queued" && l.State != "running" && l.State != "retry_wait" {
		reconcileDue = now.Sub(l.QueuedAt) >= settings.Reconcile()
	}
	if reconcileDue {
		round, err := s.startRound(ctx, RoundRequest{Kind: RoundReconcile, Trigger: "schedule"}, enqueue)
		if err != nil {
			return out, err
		}
		out.Reconcile = &round
	}
	return out, nil
}

// FolderHealth is one selected folder's Sync Checkpoint status.
type FolderHealth struct {
	FolderID       string     `json:"folder_id"`
	SyncMode       string     `json:"sync_mode"`
	Generation     int        `json:"generation"`
	State          string     `json:"state"`
	Reason         string     `json:"reason,omitempty"`
	BaselineAt     *time.Time `json:"baseline_established_at"`
	LastCompleteAt *time.Time `json:"last_complete_at"`
	Stale          bool       `json:"stale"`
	OpenGaps       int        `json:"open_gaps"`
}

// Boundary describes the Observation Boundary.
type Boundary struct {
	SourceMode  string    `json:"source_mode"`
	ScopeID     string    `json:"scope_id"`
	FolderIDs   []string  `json:"folder_ids"`
	Days        int       `json:"days"`
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `json:"window_end"`
	Backfills   []Range   `json:"backfills"`
	Settings    Settings  `json:"schedule"`
	// Unobservable states the structural limit from owner decision E2.
	Unobservable string `json:"unobservable"`
}

// SyncHealth separates Sync Freshness & Completeness from the Observation
// Boundary. The Processing Backlog is composed by the app from job queues.
type SyncHealth struct {
	Folders  []FolderHealth `json:"folders"`
	OpenGaps []Gap          `json:"open_gaps"`
	// HistoricalGaps are unresolved gaps entirely before the current
	// rolling window: still uncertain history, not a current-boundary alert.
	HistoricalGaps  []Gap    `json:"historical_gaps"`
	RecentRounds    []Round  `json:"recent_rounds"`
	LatestReconcile *Round   `json:"latest_reconcile"`
	Coverage        Coverage `json:"coverage"`
	Paused          string   `json:"paused,omitempty"`
	Incomplete      bool     `json:"data_may_be_incomplete"`
	Warnings        []string `json:"warnings"`
	Boundary        Boundary `json:"-"`
}

const unobservableNote = "Only mail in the selected folders of this mailbox is observable. Replies sent privately from other mailboxes or outside these folders are never observed, so a missing reply is not proof that none was sent."

func (s *Service) Health(ctx context.Context, actor access.Actor) (SyncHealth, error) {
	if err := s.check(ctx, actor, "read", "mail-health", false); err != nil {
		return SyncHealth{}, err
	}
	out := SyncHealth{Folders: []FolderHealth{}, OpenGaps: []Gap{}, HistoricalGaps: []Gap{}, RecentRounds: []Round{}, Warnings: []string{}}
	settings, err := s.settings(ctx, s.db.Read)
	if err != nil {
		return out, err
	}
	now := s.Now()
	out.Boundary = Boundary{Settings: settings, FolderIDs: []string{}, Backfills: []Range{}, Unobservable: unobservableNote, SourceMode: "unconfigured"}
	if s.source != nil {
		out.Boundary.SourceMode = s.source.syncMode()
	}
	scope, err := latestScope(ctx, s.db.Read)
	if errors.Is(err, ErrNoScope) {
		out.Incomplete = true
		out.Warnings = append(out.Warnings, "no mail scope configured")
		out.Coverage = Coverage{Status: CoverageUnknown, Folders: []FolderCoverage{}, Gaps: []Gap{}}
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Boundary.ScopeID, out.Boundary.FolderIDs, out.Boundary.Days, out.Boundary.Backfills = scope.ID, scope.FolderIDs, scope.Days, scope.Backfills
	out.Boundary.WindowStart, out.Boundary.WindowEnd = now.AddDate(0, 0, -scope.Days), now
	unresolved, err := s.gaps(ctx, ` WHERE g.scope_id=? AND x.gap_id IS NULL`, scope.ID)
	if err != nil {
		return out, err
	}
	inBackfill := func(g Gap) bool {
		for _, b := range scope.Backfills {
			if g.Start.Before(b.End) && g.End.After(b.Start) {
				return true
			}
		}
		return false
	}
	for _, g := range unresolved {
		// Historical: entirely before the rolling window and outside every
		// Backfill range, so outside today's Observation Boundary.
		if g.End != nil && !g.End.After(out.Boundary.WindowStart) && !inBackfill(g) {
			out.HistoricalGaps = append(out.HistoricalGaps, g)
		} else {
			out.OpenGaps = append(out.OpenGaps, g)
		}
	}
	coveredTo, unsynced := now, false
	for _, folder := range scope.FolderIDs {
		f := FolderHealth{FolderID: folder, State: "baseline_pending", Stale: true}
		var baseline, last string
		err := s.db.Read.QueryRowContext(ctx, `SELECT sync_mode,generation,state,reason,baseline_established_at,last_complete_at FROM mail_sync_checkpoints WHERE scope_id=? AND folder_id=?`, scope.ID, folder).
			Scan(&f.SyncMode, &f.Generation, &f.State, &f.Reason, &baseline, &last)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if t := parseTime(baseline); !t.IsZero() {
			f.BaselineAt = &t
		}
		if t := parseTime(last); !t.IsZero() {
			f.LastCompleteAt = &t
			f.Stale = now.Sub(t) > 3*settings.Poll()
			coveredTo = minTime(coveredTo, t)
		} else {
			unsynced = true
		}
		for _, g := range out.OpenGaps {
			if g.FolderID == folder {
				f.OpenGaps++
			}
		}
		if f.Stale {
			out.Warnings = append(out.Warnings, "folder "+folder+" has a stale or missing Sync Checkpoint")
		}
		if f.State == "blocked" {
			out.Warnings = append(out.Warnings, "folder "+folder+" is blocked: "+f.Reason)
		}
		out.Folders = append(out.Folders, f)
	}
	if out.RecentRounds, err = s.rounds(ctx, ` WHERE r.scope_id=?`, 20, scope.ID); err != nil {
		return out, err
	}
	for i := range out.RecentRounds {
		if out.RecentRounds[i].Kind == RoundReconcile && out.RecentRounds[i].State == "complete" {
			out.LatestReconcile = &out.RecentRounds[i]
			break
		}
	}
	for _, r := range out.RecentRounds {
		if pollClass(r.Kind) {
			if r.State == "blocked" {
				out.Warnings = append(out.Warnings, "latest sync round is blocked: "+r.Reason)
				if slices.Contains(sourceWideBlocks, r.Reason) && !r.UpdatedAt.Before(s.startedAt) {
					out.Paused = r.Reason
				}
			} else if r.State == "retry_wait" {
				out.Warnings = append(out.Warnings, "latest sync round is waiting to retry: "+r.Reason)
			}
			break
		}
	}
	if len(out.OpenGaps) > 0 {
		out.Warnings = append(out.Warnings, "open Sync Gaps exist")
	}
	start := out.Boundary.WindowStart
	if unsynced || !coveredTo.After(start) {
		coveredTo = now
	}
	if out.Coverage, err = s.coverage(ctx, Mailbox{}, Range{Start: start, End: coveredTo}, now); err != nil {
		return out, err
	}
	out.Incomplete = len(out.Warnings) > 0 || out.Coverage.Status != CoverageCovered
	return out, nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
