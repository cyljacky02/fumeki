package mailsync

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
)

// Round kinds. Only poll-class rounds (poll, baseline) own and advance a
// folder's Sync Checkpoint (Q73); backfill and reconcile write items,
// memberships and Sync Gaps idempotently and never touch the checkpoint.
const (
	RoundPoll      = "poll"
	RoundBaseline  = "baseline"
	RoundBackfill  = "backfill"
	RoundReconcile = "reconcile"
)

var (
	ErrInvalidRange   = errors.New("choose a date range of at most 90 days within the last 365 days, ending no later than one hour from now")
	ErrFoldersBlocked = errors.New("every selected folder is blocked; fix the blocker and trigger a manual sync")
	ErrSourceChanged  = errors.New("this data directory is bound to a different mail source (Classic Outlook COM vs Graph); switching sources on an existing data directory is not supported, use a new data directory")
)

func pollClass(kind string) bool { return kind == RoundPoll || kind == RoundBaseline }

func lockClass(kind string) string {
	if pollClass(kind) {
		return RoundPoll
	}
	return kind
}

// JobKind maps a round kind to its durable worker queue.
func JobKind(kind string) string {
	switch kind {
	case RoundBackfill:
		return "backfill"
	case RoundReconcile:
		return "reconcile"
	}
	return "intake"
}

const roundSelect = `SELECT r.id,r.scope_id,r.kind,r.trigger,r.cutoff_at,r.window_start,r.window_end,e.state,e.reason,e.retry_at,e.recorded_at,
  (SELECT recorded_at FROM mail_intake_events WHERE round_id=r.id ORDER BY seq LIMIT 1),
  coalesce(sum(p.pages),0),coalesce(sum(p.items),0),coalesce(sum(p.added),0),coalesce(sum(p.updated),0),coalesce(sum(p.removed),0),
  coalesce(sum(p.missing),0),coalesce(sum(p.unresolved),0),coalesce(sum(p.matched),0)
  FROM mail_intake_rounds r JOIN mail_intake_events e ON e.seq=(SELECT seq FROM mail_intake_events WHERE round_id=r.id ORDER BY seq DESC LIMIT 1)
  LEFT JOIN mail_folder_progress p ON p.round_id=r.id`

const roundGroup = ` GROUP BY r.seq`

type rowScanner interface{ Scan(...any) error }

type Round struct {
	ID          string     `json:"id"`
	ScopeID     string     `json:"scope_id"`
	Kind        string     `json:"kind"`
	Trigger     string     `json:"trigger"`
	State       string     `json:"state"`
	Reason      string     `json:"reason"`
	Pages       int        `json:"pages"`
	Items       int        `json:"items"`
	Added       int        `json:"added"`
	Updated     int        `json:"updated"`
	Removed     int        `json:"removed"`
	Missing     int        `json:"missing"`
	Unresolved  int        `json:"unresolved"`
	Matched     int        `json:"matched"`
	WindowStart time.Time  `json:"window_start"`
	WindowEnd   time.Time  `json:"window_end"`
	CutoffAt    time.Time  `json:"cutoff_at"`
	QueuedAt    time.Time  `json:"queued_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	RetryAt     *time.Time `json:"retry_at,omitempty"`
}

func scanRound(row rowScanner) (Round, error) {
	var r Round
	var start, end, retry, cutoff, updated, queued string
	err := row.Scan(&r.ID, &r.ScopeID, &r.Kind, &r.Trigger, &cutoff, &start, &end, &r.State, &r.Reason, &retry, &updated, &queued,
		&r.Pages, &r.Items, &r.Added, &r.Updated, &r.Removed, &r.Missing, &r.Unresolved, &r.Matched)
	if errors.Is(err, sql.ErrNoRows) {
		return Round{}, ErrNotFound
	}
	r.WindowStart, r.WindowEnd, r.CutoffAt = parseTime(start), parseTime(end), parseTime(cutoff)
	r.UpdatedAt, r.QueuedAt = parseTime(updated), parseTime(queued)
	if t := parseTime(retry); !t.IsZero() {
		r.RetryAt = &t
	}
	return r, err
}

func readRound(ctx context.Context, q rowQuerier, id string) (Round, error) {
	return scanRound(q.QueryRowContext(ctx, roundSelect+` WHERE r.id=?`+roundGroup, id))
}

func (s *Service) Rounds(ctx context.Context, actor access.Actor, limit int) ([]Round, error) {
	if err := s.check(ctx, actor, "read", "mail-intake", false); err != nil {
		return nil, err
	}
	return s.rounds(ctx, ``, boundedLimit(limit))
}

func (s *Service) rounds(ctx context.Context, where string, limit int, args ...any) ([]Round, error) {
	rows, err := s.db.Read.QueryContext(ctx, roundSelect+where+roundGroup+` ORDER BY r.seq DESC LIMIT ?`, append(args, limit)...)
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

// RoundRequest starts a round. Start/End are required for backfill and
// optional for reconcile (defaulting to the rolling window).
type RoundRequest struct {
	Kind      string    `json:"kind"`
	Trigger   string    `json:"trigger"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	FolderIDs []string  `json:"-"`
}

// StartIntake queues a manual poll round. Repeated clicks return the active
// round and reapply the idempotent enqueue.
func (s *Service) StartIntake(ctx context.Context, actor access.Actor, enqueue EnqueueIntakeFunc) (Round, error) {
	var fn EnqueueRoundFunc
	if enqueue != nil {
		fn = func(ctx context.Context, tx *sql.Tx, _, id string) error { return enqueue(ctx, tx, id) }
	}
	return s.StartRound(ctx, actor, RoundRequest{Kind: RoundPoll, Trigger: "manual"}, fn)
}

// StartRound creates a round and its durable worker job in one transaction.
func (s *Service) StartRound(ctx context.Context, actor access.Actor, req RoundRequest, enqueue EnqueueRoundFunc) (Round, error) {
	if err := s.check(ctx, actor, "manage", "mail-intake", false); err != nil {
		return Round{}, err
	}
	if req.Trigger == "" || req.Trigger == "schedule" || req.Trigger == "rebaseline" || req.Trigger == "cache_reconnected" {
		req.Trigger = "manual"
	}
	return s.startRound(ctx, req, enqueue)
}

func (s *Service) startRound(ctx context.Context, req RoundRequest, enqueue EnqueueRoundFunc) (Round, error) {
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	var result Round
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = s.createRoundTx(ctx, tx, req)
		if err != nil {
			return err
		}
		if enqueue != nil {
			return enqueue(ctx, tx, result.Kind, result.ID)
		}
		return nil
	})
	if err != nil {
		return Round{}, err
	}
	return result, nil
}

func (s *Service) createRoundTx(ctx context.Context, tx *sql.Tx, req RoundRequest) (Round, error) {
	scope, err := latestScope(ctx, tx)
	if err != nil {
		return Round{}, err
	}
	now := s.Now()
	start, end := now.AddDate(0, 0, -scope.Days), now
	switch req.Kind {
	case RoundPoll:
	case RoundBackfill:
		if req.Start.IsZero() || req.End.IsZero() {
			return Round{}, ErrInvalidRange
		}
		fallthrough
	case RoundReconcile:
		if !req.Start.IsZero() || !req.End.IsZero() {
			start, end = req.Start.UTC(), req.End.UTC()
			if !start.Before(end) || end.After(now.Add(time.Hour)) || end.Sub(start) > 90*24*time.Hour || start.Before(now.AddDate(0, 0, -365)) {
				return Round{}, ErrInvalidRange
			}
		}
	default:
		return Round{}, ErrInvalidRange
	}
	active := roundSelect + ` WHERE r.scope_id=? AND e.state IN ('queued','running','retry_wait') AND r.kind IN (?,?)`
	args := []any{scope.ID, req.Kind, req.Kind}
	if req.Kind == RoundPoll {
		args[2] = RoundBaseline
	}
	if req.Kind == RoundBackfill {
		active += ` AND r.window_start=? AND r.window_end=?`
		args = append(args, timestamp(start), timestamp(end))
	}
	var existing Round
	if req.Kind == RoundReconcile {
		existing, err = s.matchingReconcileTx(ctx, tx, scope, req, start, end, active+roundGroup+` ORDER BY r.seq DESC`, args)
	} else {
		existing, err = scanRound(tx.QueryRowContext(ctx, active+roundGroup+` ORDER BY r.seq DESC LIMIT 1`, args...))
	}
	if err == nil {
		// A targeted reconciliation joins the active one for its trigger.
		for _, folder := range req.FolderIDs {
			if !slices.Contains(scope.FolderIDs, folder) || req.Kind != RoundReconcile {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mail_folder_progress(round_id,folder_id) VALUES(?,?) ON CONFLICT DO NOTHING`, existing.ID, folder); err != nil {
				return Round{}, err
			}
		}
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Round{}, err
	}
	folders := scope.FolderIDs
	if len(req.FolderIDs) > 0 {
		folders = slices.DeleteFunc(slices.Clone(req.FolderIDs), func(f string) bool { return !slices.Contains(scope.FolderIDs, f) })
	}
	type progress struct {
		folder     string
		generation int
		baseline   bool
	}
	var rows []progress
	kind := req.Kind
	if kind == RoundPoll {
		mode := "unconfigured"
		if s.source != nil {
			mode = s.source.syncMode()
		}
		baselines := 0
		for _, folder := range folders {
			if _, err := tx.ExecContext(ctx, `INSERT INTO mail_sync_checkpoints(scope_id,folder_id,sync_mode) VALUES(?,?,?) ON CONFLICT DO NOTHING`, scope.ID, folder, mode); err != nil {
				return Round{}, err
			}
			var cp progress
			var cursor, state string
			if err := tx.QueryRowContext(ctx, `SELECT generation,cursor,state FROM mail_sync_checkpoints WHERE scope_id=? AND folder_id=?`, scope.ID, folder).Scan(&cp.generation, &cursor, &state); err != nil {
				return Round{}, err
			}
			// Scheduled polls never retry a blocked folder in a loop; a manual
			// sync does, so the operator can confirm a fix.
			if state == "blocked" && req.Trigger == "schedule" {
				continue
			}
			cp.folder, cp.baseline = folder, cursor == ""
			if cp.baseline {
				baselines++
			}
			rows = append(rows, cp)
		}
		if len(rows) == 0 {
			return Round{}, ErrFoldersBlocked
		}
		if baselines == len(rows) {
			kind = RoundBaseline
		}
	} else {
		for _, folder := range folders {
			rows = append(rows, progress{folder: folder})
		}
	}
	trigger := req.Trigger
	if trigger == "" {
		trigger = "manual"
	}
	result := Round{ID: opaqueID(), ScopeID: scope.ID, Kind: kind, Trigger: trigger, State: "queued", WindowStart: start, WindowEnd: end, CutoffAt: now, QueuedAt: now, UpdatedAt: now}
	if _, err := tx.ExecContext(ctx, `INSERT INTO mail_intake_rounds(id,scope_id,window_start,window_end,kind,trigger,cutoff_at) VALUES(?,?,?,?,?,?,?)`,
		result.ID, result.ScopeID, timestamp(start), timestamp(end), kind, trigger, timestamp(now)); err != nil {
		return Round{}, err
	}
	if err := s.recordRound(ctx, tx, result.ID, "queued", "", time.Time{}); err != nil {
		return Round{}, err
	}
	if pollClass(kind) {
		if err := s.enqueueScopeExclusions(ctx, tx, scope, now); err != nil {
			return Round{}, err
		}
	}
	for _, p := range rows {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_folder_progress(round_id,folder_id,generation,baseline) VALUES(?,?,?,?)`, result.ID, p.folder, p.generation, p.baseline); err != nil {
			return Round{}, err
		}
	}
	return result, nil
}

// matchingReconcileTx finds an active reconciliation that already does what
// req asks (P08): the same explicit date range, or, for a rolling-window
// request, a round over the current rolling window. A targeted request
// (one folder after a 410, a reconnect) joins only a round with the same
// trigger; a full request needs a round over every selected folder.
func (s *Service) matchingReconcileTx(ctx context.Context, tx *sql.Tx, scope Scope, req RoundRequest, start, end time.Time, query string, args []any) (Round, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return Round{}, err
	}
	var candidates []Round
	for rows.Next() {
		r, err := scanRound(rows)
		if err != nil {
			rows.Close()
			return Round{}, err
		}
		candidates = append(candidates, r)
	}
	if err := rows.Close(); err != nil {
		return Round{}, err
	}
	rolling := req.Start.IsZero() && req.End.IsZero()
	span := time.Duration(scope.Days) * 24 * time.Hour
	for _, r := range candidates {
		sameWindow := r.WindowStart.Equal(start) && r.WindowEnd.Equal(end)
		if rolling {
			sameWindow = r.WindowEnd.Sub(r.WindowStart) == span && end.Sub(r.WindowEnd) <= rollingTolerance
		}
		if !sameWindow {
			continue
		}
		if len(req.FolderIDs) > 0 {
			if r.Trigger == req.Trigger {
				return r, nil
			}
			continue
		}
		var folders int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM mail_folder_progress WHERE round_id=?`, r.ID).Scan(&folders); err != nil {
			return Round{}, err
		}
		if folders >= len(scope.FolderIDs) {
			return r, nil
		}
	}
	return Round{}, ErrNotFound
}

// Intake is the synchronous entry point: it queues a poll round and runs it.
func (s *Service) Intake(ctx context.Context, actor access.Actor) (Round, error) {
	if err := s.check(ctx, actor, "manage", "mail-intake", false); err != nil {
		return Round{}, err
	}
	r, err := s.startRound(ctx, RoundRequest{Kind: RoundPoll, Trigger: "manual"}, nil)
	if err != nil {
		return Round{}, err
	}
	return s.runRound(ctx, r.ID)
}

// RunIntake runs a specific round (any kind), so a delayed job cannot adopt a
// replacement scope.
func (s *Service) RunIntake(ctx context.Context, actor access.Actor, roundID string) (Round, error) {
	if err := s.check(ctx, actor, "work", roundID, false); err != nil {
		return Round{}, err
	}
	return s.runRound(ctx, roundID)
}

// roundRun carries per-run state that is not persisted.
type roundRun struct {
	Round
	cacheOK bool
}

func (s *Service) runRound(ctx context.Context, roundID string) (Round, error) {
	r, err := readRound(ctx, s.db.Read, roundID)
	if err != nil {
		return Round{}, err
	}
	mu := s.roundMu[lockClass(r.Kind)]
	if mu == nil || !mu.TryLock() {
		return Round{}, ErrIntakeBusy
	}
	defer mu.Unlock()
	if r, err = readRound(ctx, s.db.Read, roundID); err != nil {
		return Round{}, err
	}
	switch r.State {
	case "complete", "superseded":
		// superseded: a newer scope made the work obsolete by design.
		return r, nil
	case "blocked":
		// Never report a no-op as success: a blocked round needs an
		// operator retry (ReopenRoundTx) or a fresh round.
		return r, &RoundBlockedError{Reason: r.Reason}
	case "retry_wait":
		if r.RetryAt != nil {
			if wait := r.RetryAt.Sub(s.Now()); wait > 0 {
				return r, &Failure{Kind: FailureKind(r.Reason), RetryAfter: wait}
			}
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
		return s.recordRound(ctx, tx, roundID, "running", "", time.Time{})
	}); err != nil {
		return r, err
	}
	run := &roundRun{Round: r, cacheOK: true}
	// A scope recorded before the per-folder policy existed resolves its
	// Sent Items folder before any page is read (fails closed).
	if scope, err := latestScope(ctx, s.db.Read); err == nil && scope.ID == r.ScopeID {
		if err := s.ensureFolderPolicy(ctx, scope); err != nil {
			return s.finish(ctx, roundID, s.settleFailure(ctx, roundID, err))
		}
	}
	if err := s.checkCache(ctx, run); err != nil {
		return s.finish(ctx, roundID, s.settleFailure(ctx, roundID, err))
	}
	for {
		complete, err := s.runPage(ctx, run)
		if errors.Is(err, errRoundPending) {
			continue
		}
		if err != nil || complete {
			return s.finish(ctx, roundID, s.settleFailure(ctx, roundID, err))
		}
	}
}

// settleFailure makes sure a failed run leaves a recorded round state: an
// error that escaped without one (a database error mid-page) is recorded as
// retry_wait so the round never looks active forever.
func (s *Service) settleFailure(ctx context.Context, roundID string, err error) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	current, readErr := readRound(ctx, s.db.Read, roundID)
	if readErr != nil || current.State != "running" {
		return err
	}
	return s.pageFailure(ctx, roundID, err)
}

// AbandonRound records a round whose worker gave up (retries exhausted or a
// non-retryable worker error) as blocked, so the scheduler can start a new
// one. It is a no-op for rounds that already settled.
func (s *Service) AbandonRound(ctx context.Context, roundID, reason string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := readRound(ctx, tx, roundID)
		if err != nil {
			return err
		}
		switch current.State {
		case "queued", "running", "retry_wait":
			return s.recordRound(ctx, tx, roundID, "blocked", reason, time.Time{})
		}
		return nil
	})
}

// ActiveRounds lists rounds that are queued, running or waiting to retry.
func (s *Service) ActiveRounds(ctx context.Context) ([]Round, error) {
	return s.rounds(ctx, ` WHERE e.state IN ('queued','running','retry_wait')`, 500)
}

func (s *Service) finish(ctx context.Context, roundID string, err error) (Round, error) {
	final, readErr := readRound(ctx, s.db.Read, roundID)
	if readErr != nil {
		return Round{}, errors.Join(err, readErr)
	}
	return final, err
}

func (s *Service) recordRound(ctx context.Context, tx *sql.Tx, roundID, state, reason string, retry time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO mail_intake_events(round_id,state,reason,recorded_at,retry_at) VALUES(?,?,?,?,?)`, roundID, state, reason, timestamp(s.Now()), timestamp(retry))
	return err
}

type folderProgress struct {
	folder     string
	next       string
	pages      int
	items      int
	generation int
	baseline   bool
	state      string
}

func (s *Service) runPage(ctx context.Context, r *roundRun) (bool, error) {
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
	var p folderProgress
	// A folder backing off after its own transient failure is skipped until
	// its retry time, so it never stalls the other folders (story 3).
	err = s.db.Read.QueryRowContext(ctx, `SELECT folder_id,next_link,pages,items,generation,baseline,state FROM mail_folder_progress
		WHERE round_id=? AND done=0 AND (retry_at='' OR retry_at<=?) ORDER BY rowid LIMIT 1`, r.ID, timestamp(s.Now())).
		Scan(&p.folder, &p.next, &p.pages, &p.items, &p.generation, &p.baseline, &p.state)
	if errors.Is(err, sql.ErrNoRows) {
		if waiting, err := s.waitForFolders(ctx, r); waiting || err != nil {
			return false, err
		}
		return true, s.completeRound(ctx, r)
	}
	if err != nil {
		return false, err
	}
	if p.pages >= 1000 {
		return false, s.folderFailure(ctx, r, p.folder, &Failure{Kind: FailureInvalid})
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
	page := pageContext{src: src, mailbox: m, scope: scope, progress: p}
	switch {
	case pollClass(r.Kind):
		err = s.pollPage(ctx, r, page)
	case r.Kind == RoundBackfill:
		err = s.backfillPage(ctx, r, page)
	case r.Kind == RoundReconcile:
		err = s.reconcilePage(ctx, r, page)
	default:
		err = s.folderFailure(ctx, r, p.folder, &Failure{Kind: FailureInvalid})
	}
	return false, err
}

type pageContext struct {
	src      MailSource
	mailbox  Mailbox
	scope    Scope
	progress folderProgress
}

func (s *Service) boundary(scope Scope) boundary {
	now := s.Now()
	return func(t time.Time) bool { return scope.within(t, now) }
}

// commitObserved persists observed items, enqueues their downstream jobs and
// counts added and updated items. It runs inside the page transaction.
func (s *Service) commitObserved(ctx context.Context, tx *sql.Tx, r *roundRun, pc pageContext, folder string, messages []graphMessage, rebind map[string]*rebindTarget, observedAt time.Time) (added, updated int, err error) {
	in := s.boundary(pc.scope)
	field := pc.scope.field(folder)
	// A successful page clears this folder's transient retry state.
	if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET attempts=0,retry_at='' WHERE round_id=? AND folder_id=?`, r.ID, folder); err != nil {
		return 0, 0, err
	}
	for _, msg := range messages {
		obs, err := persistItem(ctx, tx, pc.mailbox, r.ID, folder, msg, observedAt, field, in, rebind[msg.ID])
		if err != nil {
			return 0, 0, err
		}
		if obs.Item.ID == "" {
			continue // superseded by a newer observation; nothing written
		}
		switch {
		case obs.New:
			added++
		case obs.Changed || obs.Rebound:
			updated++
		}
		if s.enqueue != nil {
			if err := s.enqueue(ctx, tx, obs.Item.ID, obs.Item.Fingerprint, obs.Item.Reason, msg.Headers); err != nil {
				return 0, 0, err
			}
		}
	}
	return added, updated, nil
}

// commitRemoved records folder removals. Evidence and case links are never
// touched; an item left with no active membership gets its Classification
// Record when the round completes (so a move seen as remove-then-add inside
// one round records nothing).
func (s *Service) commitRemoved(ctx context.Context, tx *sql.Tx, r *roundRun, pc pageContext, folder string, removals []removal, observedAt time.Time) (int, error) {
	var removed int
	for _, rm := range removals {
		// Stamped with the observation that proved the removal, so a later
		// observation of the item can supersede it (P02).
		itemID, err := removeMembership(ctx, tx, pc.mailbox, r.ID, folder, rm, observedAt)
		if err != nil {
			return 0, err
		}
		if itemID != "" {
			removed++
		}
	}
	return removed, nil
}

// excludeOrphansTx records outside_folders for items this round left with no
// active membership in a selected folder.
func (s *Service) excludeOrphansTx(ctx context.Context, tx *sql.Tx, r *roundRun) error {
	if s.enqueue == nil {
		return nil
	}
	scope, err := latestScope(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, itemSelect+` WHERE m.id IN (SELECT item_id FROM mail_folder_memberships WHERE last_round_id=? AND removed_at<>'')`, r.ID)
	if err != nil {
		return err
	}
	var orphans []Item
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if len(observedFolders(item, scope)) == 0 && item.Candidate {
			orphans = append(orphans, item)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range orphans {
		if err := s.enqueue(ctx, tx, item.ID, item.Fingerprint, "outside_folders", nil); err != nil {
			return err
		}
	}
	return nil
}

// refreshWindowState marks memberships whose email aged out of the rolling
// window as outside_window. Ageing out is never a removal and opens no gap.
//
// The event time is the folder's own field (received, or sent for Sent
// Items, Q70). Explicit Backfill ranges count as inside.
func (s *Service) refreshWindowState(ctx context.Context, tx *sql.Tx, scope Scope, folder string) error {
	column := "received_at"
	if scope.field(folder) == EventSent {
		column = "sent_at"
	}
	inside := `t >= ?`
	args := []any{timestamp(s.Now().AddDate(0, 0, -scope.Days))}
	for _, r := range scope.Backfills {
		inside += ` OR (t >= ? AND t <= ?)`
		args = append(args, timestamp(r.Start), timestamp(r.End))
	}
	args = append(args, folder)
	_, err := tx.ExecContext(ctx, `UPDATE mail_folder_memberships SET window_state=(SELECT CASE WHEN `+inside+` THEN 'in_window' ELSE 'outside_window' END
		FROM (SELECT `+column+` AS t FROM mailbox_items WHERE id=item_id)) WHERE folder_id=?`, args...)
	return err
}

func (s *Service) backfillPage(ctx context.Context, r *roundRun, pc pageContext) error {
	p := pc.progress
	observedAt := s.Now()
	messages, next, err := pc.src.messages(ctx, pc.mailbox, p.folder, pc.scope.field(p.folder), r.WindowStart, r.WindowEnd, p.next)
	if err != nil {
		return s.folderFailure(ctx, r, p.folder, err)
	}
	rebind, err := s.detectMoves(ctx, pc.src, pc.mailbox, messages)
	if err != nil {
		return s.folderFailure(ctx, r, p.folder, err)
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		added, updated, err := s.commitObserved(ctx, tx, r, pc, p.folder, messages, rebind, observedAt)
		if err != nil {
			return err
		}
		state, completed := "", ""
		if next == "" {
			state, completed = "complete", timestamp(s.Now())
		}
		_, err = tx.ExecContext(ctx, `UPDATE mail_folder_progress SET next_link=?,done=?,pages=pages+1,items=items+?,added=added+?,updated=updated+?,state=?,completed_at=? WHERE round_id=? AND folder_id=?`,
			next, next == "", len(messages), added, updated, state, completed, r.ID, p.folder)
		return err
	})
}

// completeRound records the round outcome once every folder is done. A
// folder-level failure blocks the round for operator attention after the
// other folders have finished.
func (s *Service) completeRound(ctx context.Context, r *roundRun) error {
	var failed string
	err := s.db.Read.QueryRowContext(ctx, `SELECT reason FROM mail_folder_progress WHERE round_id=? AND state='failed' ORDER BY rowid LIMIT 1`, r.ID).Scan(&failed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	pending := false
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := readRound(ctx, tx, r.ID)
		if err != nil || current.State == "superseded" {
			return err
		}
		// A folder may have joined this round since the last read.
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mail_folder_progress WHERE round_id=? AND done=0)`, r.ID).Scan(&pending); err != nil || pending {
			return err
		}
		if failed != "" {
			return s.recordRound(ctx, tx, r.ID, "blocked", failed, time.Time{})
		}
		if err := s.recordRound(ctx, tx, r.ID, "complete", "", time.Time{}); err != nil {
			return err
		}
		if err := s.excludeOrphansTx(ctx, tx, r); err != nil {
			return err
		}
		if pollClass(r.Kind) && r.cacheOK {
			return s.afterReconnectTx(ctx, tx, r)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if pending {
		return errRoundPending
	}
	if failed != "" {
		return &RoundBlockedError{Reason: failed}
	}
	return nil
}

// RoundBlockedError reports a round that settled as blocked; the reason is
// a non-secret failure kind. It is not retried automatically.
type RoundBlockedError struct{ Reason string }

func (e *RoundBlockedError) Error() string { return "mail round blocked: " + e.Reason }

var ErrRoundNotRetryable = errors.New("this round cannot be retried: its scope changed, it is not blocked, or a newer sync round is active; start a new sync instead")

// ReopenRoundTx makes a blocked round runnable again for an operator retry:
// failed folders are reset and the round is queued. It refuses rounds of a
// superseded scope, rounds that are not blocked, and a poll while another
// poll-class round is active, so checkpoints keep a single writer.
func (s *Service) ReopenRoundTx(ctx context.Context, tx *sql.Tx, roundID string) error {
	r, err := readRound(ctx, tx, roundID)
	if err != nil {
		return err
	}
	scope, err := latestScope(ctx, tx)
	if err != nil {
		return err
	}
	if (r.State != "blocked" && r.State != "retry_wait") || r.ScopeID != scope.ID {
		return ErrRoundNotRetryable
	}
	if pollClass(r.Kind) {
		// Any newer poll (active or finished) owns a newer cursor; resuming
		// an older round's paging cursor would regress the checkpoint.
		var newer int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM mail_intake_rounds x WHERE x.scope_id=? AND x.kind IN ('poll','baseline')
			AND x.seq>(SELECT seq FROM mail_intake_rounds WHERE id=?)`, r.ScopeID, r.ID).Scan(&newer); err != nil {
			return err
		}
		if newer > 0 {
			return ErrRoundNotRetryable
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET done=0,state=CASE WHEN state='failed' THEN '' ELSE state END,reason='',retry_at='',attempts=0,completed_at=''
		WHERE round_id=? AND (state='failed' OR done=0)`, r.ID); err != nil {
		return err
	}
	return s.recordRound(ctx, tx, r.ID, "queued", "operator_retry", time.Time{})
}

var errRoundPending = errors.New("round has pending folders")

// maxFolderAttempts bounds folder-local transient retries within a round;
// then the folder is blocked with a Sync Gap and the round settles.
const maxFolderAttempts = 5

// waitForFolders records retry_wait for the round when every unfinished
// folder is backing off, and returns a retryable failure carrying the
// earliest folder retry time.
func (s *Service) waitForFolders(ctx context.Context, r *roundRun) (bool, error) {
	var next, reason string
	err := s.db.Read.QueryRowContext(ctx, `SELECT retry_at,reason FROM mail_folder_progress WHERE round_id=? AND done=0 ORDER BY retry_at LIMIT 1`, r.ID).Scan(&next, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	at := parseTime(next)
	if reason == "" {
		reason = string(FailureUnavailable)
	}
	if err := s.db.Write(ctx, func(tx *sql.Tx) error { return s.recordRound(ctx, tx, r.ID, "retry_wait", reason, at) }); err != nil {
		return true, err
	}
	return true, &FolderBackoffError{Reason: reason, RetryAfter: max(at.Sub(s.Now()), time.Second)}
}

// FolderBackoffError reports a round waiting only for folders that are
// backing off after their own transient failures. Folder retries are bounded
// per folder, so the worker reschedules without spending job attempts.
type FolderBackoffError struct {
	Reason     string
	RetryAfter time.Duration
}

func (e *FolderBackoffError) Error() string {
	return "mail round waiting for folder retry: " + e.Reason
}

// IsRoundJob reports whether a job kind carries a mail round.
func IsRoundJob(kind string) bool {
	return kind == "intake" || kind == "backfill" || kind == "reconcile"
}

// rollingTolerance is how far a rolling-window reconciliation request may
// trail an active one and still be the same request.
const rollingTolerance = 15 * time.Minute

// folderRetryDelay is capped exponential backoff for one folder.
func folderRetryDelay(attempts int, after time.Duration) time.Duration {
	if after > 0 {
		return min(after, time.Hour)
	}
	base := min(30*time.Second<<min(attempts-1, 10), 15*time.Minute)
	return base/2 + rand.N(base/2+1) // jitter: [base/2, base]
}

// folderFailure isolates folder-specific failures (permission denied, folder
// missing, invalid data) so one folder never stalls the others (story 3).
// Source-wide and retryable failures are handled by pageFailure.
func (s *Service) folderFailure(ctx context.Context, r *roundRun, folder string, cause error) error {
	var failure *Failure
	if !errors.As(cause, &failure) {
		return s.pageFailure(ctx, r.ID, cause)
	}
	switch failure.Kind {
	case FailureDenied, FailureMissing, FailureInvalid, FailureTooLarge:
	case FailureUnavailable:
		// Folder-local transient fault (5xx, timeout): this folder backs off
		// on its own; throttling and authentication stay mailbox-wide.
		var attempts int
		err := s.db.Write(ctx, func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(ctx, `UPDATE mail_folder_progress SET attempts=attempts+1 WHERE round_id=? AND folder_id=? RETURNING attempts`, r.ID, folder).Scan(&attempts); err != nil {
				return err
			}
			if attempts >= maxFolderAttempts {
				return nil
			}
			retry := s.Now().Add(folderRetryDelay(attempts, failure.RetryAfter))
			_, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET retry_at=?,reason=? WHERE round_id=? AND folder_id=?`, timestamp(retry), string(failure.Kind), r.ID, folder)
			return err
		})
		if err != nil || attempts < maxFolderAttempts {
			return err
		}
	default:
		return s.pageFailure(ctx, r.ID, cause)
	}
	reason := string(failure.Kind)
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_progress SET done=1,state='failed',reason=?,completed_at=? WHERE round_id=? AND folder_id=?`, reason, timestamp(s.Now()), r.ID, folder); err != nil {
			return err
		}
		kind := "folder_unavailable"
		switch {
		case r.Kind == RoundReconcile:
			// Only a later successful reconciliation may close this gap.
			kind = "reconcile_unresolved"
		case failure.Kind == FailureDenied:
			kind = "permission_denied"
		}
		if pollClass(r.Kind) {
			// Only a permanent fault blocks the folder for scheduled polls
			// (no tight loop). Transient exhaustion leaves it degraded, so
			// the next scheduled poll retries it automatically (stories 36/41).
			state := "blocked"
			if failure.Kind == FailureUnavailable {
				state = "degraded"
			}
			if _, err := tx.ExecContext(ctx, `UPDATE mail_sync_checkpoints SET state=?,reason=? WHERE scope_id=? AND folder_id=?`, state, reason, r.ScopeID, folder); err != nil {
				return err
			}
		}
		return s.openGapTx(ctx, tx, r, folder, kind, r.WindowStart, r.WindowEnd, reason, false)
	})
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
			if safe.RetryAfter > 0 {
				retry = s.Now().Add(safe.RetryAfter)
			}
		}
		cause = &safe
	case errors.Is(cause, ErrSourceChanged):
		reason = "source_changed"
	case errors.Is(cause, ErrMailboxChanged):
	case ctx.Err() != nil:
		return cause // shutdown: startup recovery requeues the round
	default:
		// Any other error (for example a database error) must not leave the
		// round looking active forever; the worker retries it.
		reason, state = "internal_error", "retry_wait"
	}
	if err := s.db.Write(ctx, func(tx *sql.Tx) error { return s.recordRound(ctx, tx, roundID, state, reason, retry) }); err != nil {
		return err
	}
	return cause
}
