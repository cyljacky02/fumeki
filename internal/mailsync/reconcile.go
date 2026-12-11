package mailsync

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// maxReconcileFetches bounds targeted metadata fetches per folder per round;
// the remainder is recorded as unresolved rather than silently dropped.
const maxReconcileFetches = 200

// reconcilePage runs ID-set Mail Reconciliation for one folder in two
// durable phases: enumerate source IDs through the independent path, then
// compare against local active memberships, fetch missing items, record
// removals, and open or resolve Sync Gaps. It never touches the checkpoint.
func (s *Service) reconcilePage(ctx context.Context, r *roundRun, pc pageContext) error {
	p := pc.progress
	if p.state != "enumerated" {
		refs, next, err := pc.src.enumerate(ctx, pc.mailbox, p.folder, pc.scope.field(p.folder), r.WindowStart, r.WindowEnd, p.next)
		if err != nil {
			return s.folderFailure(ctx, r, p.folder, err)
		}
		return s.db.Write(ctx, func(tx *sql.Tx) error {
			for _, ref := range refs {
				if _, err := tx.ExecContext(ctx, `INSERT INTO mail_reconcile_seen(round_id,folder_id,source_id) VALUES(?,?,?) ON CONFLICT DO NOTHING`, r.ID, p.folder, ref.ID); err != nil {
					return err
				}
			}
			state := "enumerating"
			if next == "" {
				state = "enumerated"
			}
			_, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET next_link=?,pages=pages+1,items=items+?,state=? WHERE round_id=? AND folder_id=?`, next, len(refs), state, r.ID, p.folder)
			return err
		})
	}
	seen, err := s.stringSet(ctx, `SELECT source_id FROM mail_reconcile_seen WHERE round_id=? AND folder_id=?`, r.ID, p.folder)
	if err != nil {
		return err
	}
	local, err := s.activeInWindow(ctx, pc.mailbox, p.folder, pc.scope.field(p.folder), r.WindowStart, r.WindowEnd, r.CutoffAt)
	if err != nil {
		return err
	}
	var missing []string
	var extra []removal
	matched := 0
	for id := range seen {
		if _, ok := local[id]; ok {
			matched++
		} else {
			missing = append(missing, id)
		}
	}
	for id, version := range local {
		if !seen[id] {
			// Removed only if the membership is unchanged at commit (P02).
			extra = append(extra, removal{sourceID: id, version: version})
		}
	}
	slices.Sort(missing)
	unresolved := 0
	if len(missing) > maxReconcileFetches {
		unresolved = len(missing) - maxReconcileFetches
	}
	fetched := make(map[string][]graphMessage)
	observedAt := s.Now()
	for _, id := range missing[:min(len(missing), maxReconcileFetches)] {
		msg, err := pc.src.item(ctx, pc.mailbox, id)
		var failure *Failure
		switch {
		case err == nil:
		case errors.As(err, &failure) && failure.Kind == FailureMissing:
			continue // deleted since enumeration: nothing to observe
		case errors.As(err, &failure) && failure.Retryable(), ctx.Err() != nil:
			return s.pageFailure(ctx, r.ID, err)
		default:
			unresolved++
			continue
		}
		folder := p.folder
		if msg.ParentFolderID != "" && msg.ParentFolderID != p.folder {
			if !slices.Contains(pc.scope.FolderIDs, msg.ParentFolderID) {
				continue // moved out of the selected folders since enumeration
			}
			folder = msg.ParentFolderID
		}
		fetched[folder] = append(fetched[folder], msg)
	}
	var all []graphMessage
	for _, msgs := range fetched {
		all = append(all, msgs...)
	}
	rebind, err := s.detectMoves(ctx, pc.src, pc.mailbox, all)
	if err != nil {
		return s.folderFailure(ctx, r, p.folder, err)
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		added, updated := 0, 0
		for folder, msgs := range fetched {
			a, u, err := s.commitObserved(ctx, tx, r, pc, folder, msgs, rebind, observedAt)
			if err != nil {
				return err
			}
			added, updated = added+a, updated+u
		}
		// Absence was observed by the listing, which started after the
		// round's cutoff; stamping the cutoff lets any later observation of
		// the item supersede this removal (P02).
		removed, err := s.commitRemoved(ctx, tx, r, pc, p.folder, extra, r.CutoffAt)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET done=1,state='complete',completed_at=?,added=added+?,updated=updated+?,removed=removed+?,missing=?,unresolved=?,matched=? WHERE round_id=? AND folder_id=?`,
			timestamp(s.Now()), added, updated, removed, len(missing), unresolved, matched, r.ID, p.folder); err != nil {
			return err
		}
		if err := s.refreshWindowState(ctx, tx, pc.scope, p.folder); err != nil {
			return err
		}
		if unresolved > 0 {
			return s.openGapTx(ctx, tx, r, p.folder, "reconcile_unresolved", r.WindowStart, r.WindowEnd, "reconciliation left differences unresolved", false)
		}
		if !r.cacheOK {
			return nil
		}
		return s.resolveGapsTx(ctx, tx, r, p.folder, []string{"rebaseline_410", "offline_unverifiable", "reconcile_unresolved", "filter_cap", "outlook_cache_unsynced"},
			&coverWindow{Range: Range{Start: r.WindowStart, End: r.WindowEnd}, cutoff: r.CutoffAt})
	})
}

// activeInWindow maps source IDs with an active membership in folder whose
// folder event time falls in [start,end] and that were last seen no later
// than cutoff, to their membership version ("last_seen_at|last_round_id").
func (s *Service) activeInWindow(ctx context.Context, mailbox Mailbox, folder, field string, start, end, cutoff time.Time) (map[string]string, error) {
	column := "m.received_at"
	if field == EventSent {
		column = "m.sent_at"
	}
	rows, err := s.db.Read.QueryContext(ctx, `SELECT m.immutable_id,f.last_seen_at||'|'||f.last_round_id FROM mail_folder_memberships f JOIN mailbox_items m ON m.id=f.item_id
		WHERE f.folder_id=? AND f.removed_at='' AND m.tenant_id=? AND m.mailbox_id=? AND f.last_seen_at<=? AND `+column+`>=? AND `+column+`<=?`,
		folder, mailbox.TenantID, mailbox.ID, timestamp(cutoff), timestamp(start), timestamp(end))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var id, version string
		if err := rows.Scan(&id, &version); err != nil {
			return nil, err
		}
		out[id] = version
	}
	return out, rows.Err()
}

func (s *Service) stringSet(ctx context.Context, query string, args ...any) (map[string]bool, error) {
	rows, err := s.db.Read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}
