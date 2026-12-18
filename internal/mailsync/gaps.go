package mailsync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
)

// Gap is an explicit Sync Gap: an interval where completeness cannot be
// guaranteed. End is nil while the gap is still open-ended.
type Gap struct {
	ID                string     `json:"id"`
	ScopeID           string     `json:"scope_id"`
	FolderID          string     `json:"folder_id"`
	Kind              string     `json:"kind"`
	Start             time.Time  `json:"interval_start"`
	End               *time.Time `json:"interval_end"`
	OpenedAt          time.Time  `json:"opened_at"`
	RoundID           string     `json:"round_id"`
	Detail            string     `json:"detail"`
	ResolvedAt        *time.Time `json:"resolved_at"`
	ResolutionRoundID string     `json:"resolution_round_id,omitempty"`
	ResolutionDetail  string     `json:"resolution_detail,omitempty"`
}

const gapSelect = `SELECT g.id,g.scope_id,g.folder_id,g.kind,g.interval_start,g.interval_end,g.opened_at,g.round_id,g.detail,
  coalesce(x.resolved_at,''),coalesce(x.resolution_round_id,''),coalesce(x.detail,'')
  FROM mail_sync_gaps g LEFT JOIN mail_sync_gap_resolutions x ON x.gap_id=g.id`

func scanGap(row rowScanner) (Gap, error) {
	var g Gap
	var start, end, opened, resolved string
	if err := row.Scan(&g.ID, &g.ScopeID, &g.FolderID, &g.Kind, &start, &end, &opened, &g.RoundID, &g.Detail, &resolved, &g.ResolutionRoundID, &g.ResolutionDetail); err != nil {
		return Gap{}, err
	}
	g.Start, g.OpenedAt = parseTime(start), parseTime(opened)
	if t := parseTime(end); !t.IsZero() {
		g.End = &t
	}
	if t := parseTime(resolved); !t.IsZero() {
		g.ResolvedAt = &t
	}
	return g, nil
}

func (s *Service) gaps(ctx context.Context, where string, args ...any) ([]Gap, error) {
	rows, err := s.db.Read.QueryContext(ctx, gapSelect+where+` ORDER BY g.seq DESC LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Gap, 0)
	for rows.Next() {
		g, err := scanGap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Gaps lists open and historical Sync Gaps with their resolution state.
func (s *Service) Gaps(ctx context.Context, actor access.Actor) ([]Gap, error) {
	if err := s.check(ctx, actor, "read", "mail-gaps", false); err != nil {
		return nil, err
	}
	return s.gaps(ctx, ``)
}

// openGapTx records a Sync Gap unless an overlapping gap of the same kind is
// already open for the folder. A zero start defaults to the rolling window
// start; an explicit start (for example a historical reconciliation range,
// long-offline 410 rebaseline, or cache disconnect) is preserved so historical
// gaps are never inverted or silently dropped from SyncCoverage.
func (s *Service) openGapTx(ctx context.Context, tx *sql.Tx, r *roundRun, folder, kind string, start, end time.Time, detail string, openEnded bool) error {
	scope, err := latestScope(ctx, tx)
	if err != nil {
		return err
	}
	now := s.Now()
	if start.IsZero() {
		start = now.AddDate(0, 0, -scope.Days)
	}
	if openEnded {
		end = time.Time{}
	} else if end.IsZero() {
		end = now
	}
	if !end.IsZero() && start.After(end) {
		return nil
	}
	// Deduplicate only against an open gap of the same kind whose interval
	// overlaps this one; a historical remainder never hides a new gap.
	newEnd := "9999"
	if !end.IsZero() {
		newEnd = timestamp(end)
	}
	var open int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM mail_sync_gaps g WHERE g.scope_id=? AND g.folder_id=? AND g.kind=?
		AND NOT EXISTS (SELECT 1 FROM mail_sync_gap_resolutions x WHERE x.gap_id=g.id)
		AND g.interval_start < ? AND (g.interval_end='' OR g.interval_end > ?)`, r.ScopeID, folder, kind, newEnd, timestamp(start)).Scan(&open); err != nil || open > 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mail_sync_gaps(id,tenant_id,mailbox_id,scope_id,folder_id,kind,interval_start,interval_end,opened_at,round_id,detail) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		opaqueID(), scope.mailbox.TenantID, scope.mailbox.ID, r.ScopeID, folder, kind, timestamp(start), timestamp(end), timestamp(now), r.ID, detail)
	return err
}

// resolveGapsTx resolves open gaps of the given kinds for a folder. When
// covering is set, only gaps whose in-boundary interval the round covered
// are resolved; their history is retained.
func (s *Service) resolveGapsTx(ctx context.Context, tx *sql.Tx, r *roundRun, folder string, kinds []string, covering *coverWindow) error {
	rows, err := tx.QueryContext(ctx, gapSelect+` WHERE g.scope_id=? AND g.folder_id=? AND x.gap_id IS NULL`, r.ScopeID, folder)
	if err != nil {
		return err
	}
	var resolve, split []Gap
	for rows.Next() {
		g, err := scanGap(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if !slices.Contains(kinds, g.Kind) {
			continue
		}
		switch {
		case covering == nil || covering.covers(g):
			resolve = append(resolve, g)
		case covering.coversTail(g):
			split = append(split, g)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	now := timestamp(s.Now())
	detail := "folder synced successfully"
	if covering != nil {
		detail = "independent reconciliation covered the interval with zero unresolved differences"
	}
	for _, g := range resolve {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_sync_gap_resolutions(gap_id,resolved_at,resolution_round_id,detail) VALUES(?,?,?,?)`, g.ID, now, r.ID, detail); err != nil {
			return err
		}
	}
	// A reconciliation that observed only the tail of a gap proves nothing
	// about the head: resolve the gap for the verified tail and carry the
	// unverified head forward as a new gap, so history stays auditable and
	// SyncCoverage never certifies an unobserved interval.
	for _, g := range split {
		remainder := opaqueID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_sync_gaps(id,tenant_id,mailbox_id,scope_id,folder_id,kind,interval_start,interval_end,opened_at,round_id,detail)
			SELECT ?,tenant_id,mailbox_id,scope_id,folder_id,kind,interval_start,?,?,?,? FROM mail_sync_gaps WHERE id=?`,
			remainder, timestamp(covering.Start), now, r.ID, "unverified remainder of gap "+g.ID, g.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_sync_gap_resolutions(gap_id,resolved_at,resolution_round_id,detail) VALUES(?,?,?,?)`,
			g.ID, now, r.ID, "reconciliation verified from "+timestamp(covering.Start)+"; the earlier part remains open as gap "+remainder); err != nil {
			return err
		}
	}
	return nil
}

type coverWindow struct {
	Range
	cutoff time.Time
}

// gapEnd is a gap's effective end for a round: an open-ended gap ends at
// the round's cutoff.
func (w coverWindow) gapEnd(g Gap) (time.Time, bool) {
	end := w.cutoff
	if g.End != nil {
		end = *g.End
	}
	return end, !g.OpenedAt.After(w.cutoff) && !end.After(w.End)
}

// covers reports whether a completed reconciliation observed the whole gap.
func (w coverWindow) covers(g Gap) bool {
	_, ok := w.gapEnd(g)
	return ok && !g.Start.Before(w.Start)
}

// coversTail reports whether the round observed only the gap's later part.
func (w coverWindow) coversTail(g Gap) bool {
	end, ok := w.gapEnd(g)
	return ok && g.Start.Before(w.Start) && end.After(w.Start)
}

// Coverage answers SyncCoverage(source, interval, knownAt).
type Coverage struct {
	Status   string           `json:"status"` // covered | partial | unknown
	Interval Range            `json:"interval"`
	KnownAt  time.Time        `json:"known_at"`
	Reason   string           `json:"reason,omitempty"`
	Folders  []FolderCoverage `json:"folders"`
	Gaps     []Gap            `json:"gaps"`
}

type FolderCoverage struct {
	FolderID     string    `json:"folder_id"`
	Status       string    `json:"status"`
	ObservedFrom time.Time `json:"observed_from"`
	ObservedTo   time.Time `json:"observed_to"`
}

const (
	CoverageCovered = "covered"
	CoveragePartial = "partial"
	CoverageUnknown = "unknown"
)

// SyncCoverage reports, as of knownAt, whether interval was completely
// covered, partially covered with Sync Gaps, or unknown. Only facts recorded
// at or before knownAt contribute, so a later backfill never rewrites what
// was known at an earlier cutoff.
func (s *Service) SyncCoverage(ctx context.Context, actor access.Actor, source Mailbox, interval Range, knownAt time.Time) (Coverage, error) {
	if err := s.check(ctx, actor, "read", "mail-coverage", false); err != nil {
		return Coverage{}, err
	}
	return s.coverage(ctx, source, interval, knownAt)
}

func (s *Service) coverage(ctx context.Context, source Mailbox, interval Range, knownAt time.Time) (Coverage, error) {
	out := Coverage{Status: CoverageUnknown, Interval: interval, KnownAt: knownAt, Folders: make([]FolderCoverage, 0), Gaps: make([]Gap, 0)}
	if !interval.Start.Before(interval.End) {
		return out, ErrInvalidRange
	}
	var scopeID, ids, tenant, mailbox string
	err := s.db.Read.QueryRowContext(ctx, `SELECT id,folder_ids,tenant_id,mailbox_id FROM mail_scope_versions WHERE recorded_at<=? ORDER BY seq DESC LIMIT 1`, timestamp(knownAt)).Scan(&scopeID, &ids, &tenant, &mailbox)
	if errors.Is(err, sql.ErrNoRows) {
		out.Reason = "no scope configured as of known_at"
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if (source != Mailbox{} && source != Mailbox{TenantID: tenant, ID: mailbox}) {
		out.Reason = "source is not the bound mailbox"
		return out, nil
	}
	rows, err := s.db.Read.QueryContext(ctx, `SELECT p.folder_id,
		coalesce(min(CASE WHEN p.baseline=1 THEN r.window_start END),''), coalesce(max(p.completed_at),'')
		FROM mail_folder_progress p JOIN mail_intake_rounds r ON r.id=p.round_id
		WHERE r.scope_id=? AND r.kind IN ('poll','baseline') AND p.state='complete' AND p.completed_at<>'' AND p.completed_at<=?
		GROUP BY p.folder_id`, scopeID, timestamp(knownAt))
	if err != nil {
		return out, err
	}
	spans := make(map[string]FolderCoverage)
	for rows.Next() {
		var f FolderCoverage
		var from, to string
		if err := rows.Scan(&f.FolderID, &from, &to); err != nil {
			rows.Close()
			return out, err
		}
		f.ObservedFrom, f.ObservedTo = parseTime(from), parseTime(to)
		spans[f.FolderID] = f
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	var folders []string
	if err := json.Unmarshal([]byte(ids), &folders); err != nil {
		return out, err
	}
	gaps, err := s.gaps(ctx, ` WHERE g.scope_id=? AND g.opened_at<=?`, scopeID, timestamp(knownAt))
	if err != nil {
		return out, err
	}
	return evaluateCoverage(out, folders, spans, gaps), nil
}

// evaluateCoverage is the pure interval math behind SyncCoverage.
func evaluateCoverage(out Coverage, folders []string, spans map[string]FolderCoverage, gaps []Gap) Coverage {
	a, b, knownAt := out.Interval.Start, out.Interval.End, out.KnownAt
	unknown := false
	for _, folder := range folders {
		f, ok := spans[folder]
		if !ok {
			f = FolderCoverage{FolderID: folder}
		}
		f.Status = CoverageCovered
		if f.ObservedFrom.IsZero() || f.ObservedFrom.After(a) || f.ObservedTo.Before(b) {
			f.Status, unknown = CoverageUnknown, true
		}
		out.Folders = append(out.Folders, f)
	}
	for _, g := range gaps {
		if !slices.Contains(folders, g.FolderID) || (g.ResolvedAt != nil && !g.ResolvedAt.After(knownAt)) {
			continue
		}
		end := knownAt
		if g.End != nil && g.End.Before(end) {
			end = *g.End
		}
		if g.Start.Before(b) && end.After(a) {
			out.Gaps = append(out.Gaps, g)
			for i := range out.Folders {
				if out.Folders[i].FolderID == g.FolderID && out.Folders[i].Status == CoverageCovered {
					out.Folders[i].Status = CoveragePartial
				}
			}
		}
	}
	switch {
	case unknown || len(folders) == 0:
		out.Status = CoverageUnknown
	case len(out.Gaps) > 0:
		out.Status = CoveragePartial
	default:
		out.Status = CoverageCovered
	}
	return out
}
