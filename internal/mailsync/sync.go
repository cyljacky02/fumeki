package mailsync

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// filterCap is Graph's documented cap on date-filtered message delta (Q70).
const filterCap = 5000

var errSuperseded = errors.New("page superseded by a newer checkpoint generation or scope")

type checkpoint struct {
	generation   int
	cursor       string
	lastComplete time.Time
	baselineFrom time.Time
	state        string
}

func readCheckpoint(ctx context.Context, q rowQuerier, scopeID, folder string) (checkpoint, error) {
	var cp checkpoint
	var last, from string
	err := q.QueryRowContext(ctx, `SELECT generation,cursor,last_complete_at,baseline_window_start,state FROM mail_sync_checkpoints WHERE scope_id=? AND folder_id=?`, scopeID, folder).
		Scan(&cp.generation, &cp.cursor, &last, &from, &cp.state)
	cp.lastComplete, cp.baselineFrom = parseTime(last), parseTime(from)
	return cp, err
}

// pollPage advances one folder by one page of its incremental cursor. The
// page's items, memberships, removals, downstream jobs and next checkpoint
// commit in one immediate transaction behind the generation guard.
func (s *Service) pollPage(ctx context.Context, r *roundRun, pc pageContext) error {
	p := pc.progress
	cp, err := readCheckpoint(ctx, s.db.Read, r.ScopeID, p.folder)
	if err != nil {
		return err
	}
	if cp.generation != p.generation {
		return s.supersedeFolder(ctx, r, p.folder)
	}
	settings, err := s.settings(ctx, s.db.Read)
	if err != nil {
		return err
	}
	cursor := p.next
	if cursor == "" {
		if cursor, err = pc.src.beginSync(p.folder, cp.cursor, r.WindowStart, settings.Overlap()); err != nil {
			return s.folderFailure(ctx, r, p.folder, err)
		}
	}
	observedAt := s.Now()
	page, err := pc.src.syncPage(ctx, pc.mailbox, p.folder, pc.scope.field(p.folder), cursor, r.WindowStart)
	var failure *Failure
	if errors.As(err, &failure) && failure.Kind == FailureResync {
		return s.rebaseline(ctx, r, pc, cp)
	}
	if err != nil {
		return s.folderFailure(ctx, r, p.folder, err)
	}
	rebind, err := s.detectMoves(ctx, pc.src, pc.mailbox, page.Messages)
	if err != nil {
		return s.folderFailure(ctx, r, p.folder, err)
	}
	// Graph reports removals as @removed tombstones. A COM watermark scan
	// cannot see deletions, so the final page compares the folder's current
	// ID set (Table enumeration) with active local memberships (story 9).
	removals := make([]removal, 0, len(page.Removed))
	for _, id := range page.Removed {
		removals = append(removals, removal{sourceID: id}) // authoritative tombstone
	}
	if page.Final != "" && !pc.src.stableIDs() {
		gone, err := s.vanished(ctx, r, pc)
		if err != nil {
			return s.folderFailure(ctx, r, p.folder, err)
		}
		removals = append(removals, gone...)
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := readCheckpoint(ctx, tx, r.ScopeID, p.folder)
		if err != nil {
			return err
		}
		scope, err := latestScope(ctx, tx)
		if err != nil {
			return err
		}
		if current.generation != p.generation || scope.ID != r.ScopeID {
			return errSuperseded
		}
		added, updated, err := s.commitObserved(ctx, tx, r, pc, p.folder, page.Messages, rebind, observedAt)
		if err != nil {
			return err
		}
		removed, err := s.commitRemoved(ctx, tx, r, pc, p.folder, removals, observedAt)
		if err != nil {
			return err
		}
		now := timestamp(s.Now())
		if page.Final == "" {
			_, err = tx.ExecContext(ctx, `UPDATE mail_folder_progress SET next_link=?,pages=pages+1,items=items+?,added=added+?,updated=updated+?,removed=removed+? WHERE round_id=? AND folder_id=?`,
				page.Next, len(page.Messages), added, updated, removed, r.ID, p.folder)
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET next_link='',done=1,state='complete',completed_at=?,pages=pages+1,items=items+?,added=added+?,updated=updated+?,removed=removed+? WHERE round_id=? AND folder_id=?`,
			now, len(page.Messages), added, updated, removed, r.ID, p.folder); err != nil {
			return err
		}
		// The checkpoint's last-complete time advances only together with
		// the final cursor of a full round (story 5).
		if _, err := tx.ExecContext(ctx, `UPDATE mail_sync_checkpoints SET cursor=?,last_complete_at=?,last_window_end=?,state='ok',reason='',retry_at='',
			baseline_established_at=CASE WHEN ? THEN ? ELSE baseline_established_at END,
			baseline_window_start=CASE WHEN ? THEN ? ELSE baseline_window_start END WHERE scope_id=? AND folder_id=?`,
			page.Final, now, now, p.baseline, now, p.baseline, timestamp(r.WindowStart), r.ScopeID, p.folder); err != nil {
			return err
		}
		if err := s.resolveGapsTx(ctx, tx, r, p.folder, []string{"permission_denied", "folder_unavailable"}, nil); err != nil {
			return err
		}
		if p.baseline && pc.src.syncMode() == SyncModeGraphDelta && p.items+len(page.Messages) >= filterCap {
			if err := s.openGapTx(ctx, tx, r, p.folder, "filter_cap", r.WindowStart, s.Now(), "date-filtered delta baseline reached the 5,000-item cap", false); err != nil {
				return err
			}
			if err := s.queueReconcileTx(ctx, tx, []string{p.folder}, "filter_cap"); err != nil {
				return err
			}
		}
		return s.refreshWindowState(ctx, tx, pc.scope, p.folder)
	})
	if errors.Is(err, errSuperseded) {
		return s.supersedeFolder(ctx, r, p.folder)
	}
	return err
}

// vanished lists source IDs that are active locally in the folder's window
// but no longer present in the source folder.
func (s *Service) vanished(ctx context.Context, r *roundRun, pc pageContext) ([]removal, error) {
	end := s.Now()
	field := pc.scope.field(pc.progress.folder)
	// Snapshot local state before enumerating, so an item observed after
	// the snapshot keeps its membership (the version check at commit).
	local, err := s.activeInWindow(ctx, pc.mailbox, pc.progress.folder, field, r.WindowStart, end, r.CutoffAt)
	if err != nil {
		return nil, err
	}
	refs, _, err := pc.src.enumerate(ctx, pc.mailbox, pc.progress.folder, field, r.WindowStart, end, "")
	if err != nil {
		return nil, err
	}
	present := make(map[string]bool, len(refs))
	for _, ref := range refs {
		present[ref.ID] = true
	}
	var gone []removal
	for id, version := range local {
		if !present[id] {
			gone = append(gone, removal{sourceID: id, version: version})
		}
	}
	return gone, nil
}

// supersedeFolder retires an in-flight folder page from an older generation
// or scope: it is rejected rather than committed.
func (s *Service) supersedeFolder(ctx context.Context, r *roundRun, folder string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET done=1,state='superseded',completed_at=? WHERE round_id=? AND folder_id=?`, timestamp(s.Now()), r.ID, folder)
		return err
	})
}

// rebaseline handles Graph 410 / syncStateNotFound: bump the generation, drop
// the invalid cursor, open a Sync Gap for the uncertain interval, restart the
// folder as a Sync Baseline in this round, and enqueue reconciliation.
func (s *Service) rebaseline(ctx context.Context, r *roundRun, pc pageContext, cp checkpoint) error {
	p := pc.progress
	settings, err := s.settings(ctx, s.db.Read)
	if err != nil {
		return err
	}
	now := s.Now()
	windowStart := now.AddDate(0, 0, -pc.scope.Days)
	cursor, err := pc.src.beginSync(p.folder, "", windowStart, 0)
	if err != nil {
		return s.folderFailure(ctx, r, p.folder, err)
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		var generation int
		err := tx.QueryRowContext(ctx, `UPDATE mail_sync_checkpoints SET generation=generation+1,cursor='',state='baseline_pending',reason=? WHERE scope_id=? AND folder_id=? AND generation=? RETURNING generation`,
			string(FailureResync), r.ScopeID, p.folder, cp.generation).Scan(&generation)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // another writer already rebaselined this generation
		}
		if err != nil {
			return err
		}
		// Being offline is only a gap when catch-up cannot vouch for the
		// interval; an expired cursor after a long sleep cannot.
		kind := "rebaseline_410"
		since := cp.lastComplete
		if since.IsZero() {
			since = cp.baselineFrom
		}
		if !cp.lastComplete.IsZero() && now.Sub(cp.lastComplete) > settings.Offline() {
			kind = "offline_unverifiable"
		}
		if err := s.openGapTx(ctx, tx, r, p.folder, kind, since, now, "delta cursor expired (HTTP 410); folder rebaselined", false); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET next_link=?,generation=?,baseline=1 WHERE round_id=? AND folder_id=?`, cursor, generation, r.ID, p.folder); err != nil {
			return err
		}
		return s.queueReconcileTx(ctx, tx, []string{p.folder}, "rebaseline")
	})
}

// queueReconcileTx creates and durably enqueues a reconciliation round over
// the rolling window for the given folders.
func (s *Service) queueReconcileTx(ctx context.Context, tx *sql.Tx, folders []string, trigger string) error {
	round, err := s.createRoundTx(ctx, tx, RoundRequest{Kind: RoundReconcile, Trigger: trigger, FolderIDs: folders})
	if err != nil || s.queueRound == nil {
		return err
	}
	return s.queueRound(ctx, tx, round.Kind, round.ID)
}

// checkCache reads Classic Outlook's connection state once per round (P2).
// While Outlook is disconnected, offline or headers-only, the local cache
// cannot vouch for completeness: an outlook_cache_unsynced gap stays open.
func (s *Service) checkCache(ctx context.Context, r *roundRun) error {
	src, err := s.activeSource()
	if err != nil {
		return nil // reported by the first page
	}
	reporter, ok := src.(cacheReporter)
	if !ok {
		return nil
	}
	synced, mode, err := reporter.cacheState(ctx)
	if err != nil {
		return s.pageFailure(ctx, r.ID, err)
	}
	r.cacheOK = synced
	if synced {
		return nil
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT folder_id FROM mail_folder_progress WHERE round_id=?`, r.ID)
		if err != nil {
			return err
		}
		var folders []string
		for rows.Next() {
			var f string
			if err := rows.Scan(&f); err != nil {
				rows.Close()
				return err
			}
			folders = append(folders, f)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, folder := range folders {
			since := time.Time{}
			if cp, err := readCheckpoint(ctx, tx, r.ScopeID, folder); err == nil {
				since = cp.lastComplete
			}
			if err := s.openGapTx(ctx, tx, r, folder, "outlook_cache_unsynced", since, time.Time{}, "Classic Outlook is "+mode, true); err != nil {
				return err
			}
		}
		return nil
	})
}

// afterReconnectTx runs when a poll round completes with Outlook connected.
// Items that arrived while the cache was unsynchronised can carry modification
// times behind the committed watermark, so the gap closes only after an
// independent reconciliation over its interval succeeds.
func (s *Service) afterReconnectTx(ctx context.Context, tx *sql.Tx, r *roundRun) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT g.folder_id FROM mail_sync_gaps g WHERE g.scope_id=? AND g.kind='outlook_cache_unsynced'
		AND NOT EXISTS (SELECT 1 FROM mail_sync_gap_resolutions x WHERE x.gap_id=g.id)`, r.ScopeID)
	if err != nil {
		return err
	}
	var folders []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			rows.Close()
			return err
		}
		folders = append(folders, f)
	}
	if err := rows.Close(); err != nil || len(folders) == 0 {
		return err
	}
	return s.queueReconcileTx(ctx, tx, folders, "cache_reconnected")
}
