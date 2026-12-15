package mailsync

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/store"
)

var (
	ErrNotFound       = errors.New("mailbox item or intake round not found")
	ErrNoScope        = errors.New("no mail scope configured")
	ErrInvalidScope   = errors.New("choose 1–50 folders and a window of 1–30 days")
	ErrIntakeBusy     = errors.New("mail intake already running")
	ErrStaleItem      = errors.New("mailbox item has changed")
	ErrOutOfScope     = errors.New("mail is outside the current folder or time window")
	ErrMailboxChanged = errors.New("this data directory is bound to a different Outlook mailbox; sign in to the original mailbox or use a new data directory")
)

// EnqueueFunc receives each observed item's current fingerprint. An empty
// exclusion identifies candidates for evidence fetch; other values are reason codes.
type EnqueueFunc func(ctx context.Context, tx *sql.Tx, itemID, fingerprint, exclusion string, headers []Header) error

type EnqueueIntakeFunc func(ctx context.Context, tx *sql.Tx, roundID string) error

// MailSource abstracts the read-only mail backend (Graph over net/http or
// Windows Classic Outlook COM). Implementations must enforce read-only access
// and bind requests to a single verified mailbox identity.
type MailSource interface {
	mailbox(ctx context.Context) (Mailbox, error)
	folders(ctx context.Context, mailbox Mailbox) ([]Folder, error)
	// messages pages an explicit date range of the folder's event field (Backfill).
	messages(ctx context.Context, mailbox Mailbox, folder, eventField string, start, end time.Time, next string) ([]graphMessage, string, error)
	messageBody(ctx context.Context, mailbox Mailbox, folder, id string) (graphMessage, error)
	// syncMode labels the incremental mechanism honestly (Graph delta or
	// Classic Outlook watermark scan); stableIDs reports whether source IDs
	// survive folder moves.
	syncMode() string
	stableIDs() bool
	// beginSync turns a committed checkpoint cursor (empty for a Sync
	// Baseline) into the first page cursor of a poll round.
	beginSync(folder, checkpoint string, windowStart time.Time, overlap time.Duration) (string, error)
	syncPage(ctx context.Context, mailbox Mailbox, folder, eventField, cursor string, windowStart time.Time) (changePage, error)
	// enumerate lists observable IDs in a window through a path independent
	// of syncPage, for Mail Reconciliation.
	enumerate(ctx context.Context, mailbox Mailbox, folder, eventField string, start, end time.Time, next string) ([]sourceRef, string, error)
	item(ctx context.Context, mailbox Mailbox, id string) (graphMessage, error)
	// sentFolderID identifies the mailbox's Sent Items folder, whose
	// Observation Boundary uses sent time (Q70).
	sentFolderID(ctx context.Context, mailbox Mailbox) (string, error)
	attachment(ctx context.Context, mailbox Mailbox, folder, itemID, attachmentID string, limit int64) ([]byte, error)
}

// cacheReporter is implemented by sources backed by a local cache (Classic
// Outlook) that can be disconnected while still answering queries.
type cacheReporter interface {
	cacheState(ctx context.Context) (synced bool, mode string, err error)
}

// EnqueueRoundFunc durably enqueues the worker job for a round of kind.
type EnqueueRoundFunc func(ctx context.Context, tx *sql.Tx, kind, roundID string) error

type Service struct {
	db         *store.DB
	source     MailSource
	enqueue    EnqueueFunc
	queueRound EnqueueRoundFunc
	now        func() time.Time
	startedAt  time.Time
	roundMu    map[string]*sync.Mutex
	scopeMu    sync.RWMutex
}

func New(db *store.DB, source MailSource, enqueue EnqueueFunc) *Service {
	return &Service{db: db, source: source, enqueue: enqueue, now: time.Now, startedAt: time.Now().UTC(), roundMu: map[string]*sync.Mutex{
		RoundPoll: {}, RoundBackfill: {}, RoundReconcile: {},
	}}
}

// SetClock replaces wall time (the TARGETED clock seam).
func (s *Service) SetClock(now func() time.Time) { s.now, s.startedAt = now, now().UTC() }

// SetRoundQueue lets MailSync durably enqueue follow-up rounds (for example a
// reconciliation after a 410 rebaseline) inside its own transactions.
func (s *Service) SetRoundQueue(fn EnqueueRoundFunc) { s.queueRound = fn }

func (s *Service) Now() time.Time { return s.now().UTC() }

func (s *Service) activeSource() (MailSource, error) {
	if s.source == nil {
		return nil, &Failure{Kind: FailureNotConfigured}
	}
	return s.source, nil
}

type ScopeInput struct {
	FolderIDs []string `json:"folder_ids"`
	Days      int      `json:"days"`
}

type Scope struct {
	ScopeInput
	ID         string    `json:"id"`
	RecordedAt time.Time `json:"recorded_at"`
	// Backfills are explicit operator-requested date ranges that extend the
	// Observation Boundary's time dimension for this scope version.
	Backfills []Range `json:"backfills"`
	// EventFields is each folder's boundary time: "sent" for Sent Items,
	// "received" otherwise (Q70). Recorded immutably per scope version.
	EventFields map[string]string `json:"event_fields"`
	mailbox     Mailbox
}

const (
	EventReceived = "received"
	EventSent     = "sent"
)

// field is the folder's event-time field; folders without a recorded
// policy (a scope created before M2, until its first round) use received.
func (scope Scope) field(folder string) string {
	if scope.EventFields[folder] == EventSent {
		return EventSent
	}
	return EventReceived
}

// insertFolderPolicyTx records the scope's per-folder event field once.
func insertFolderPolicyTx(ctx context.Context, tx *sql.Tx, scope Scope, sentFolder string, at time.Time) error {
	for _, folder := range scope.FolderIDs {
		field := EventReceived
		if folder == sentFolder {
			field = EventSent
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_scope_folder_policy(scope_id,folder_id,event_field,recorded_at) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, scope.ID, folder, field, timestamp(at)); err != nil {
			return err
		}
	}
	return nil
}

// resolveSentFolder returns the Sent Items folder ID, or "" when the store
// has none (for example a PST archive); then every folder uses received
// time. Any other failure fails closed.
func resolveSentFolder(ctx context.Context, src MailSource, m Mailbox) (string, error) {
	id, err := src.sentFolderID(ctx, m)
	var failure *Failure
	if errors.As(err, &failure) && failure.Kind == FailureMissing {
		return "", nil
	}
	return id, err
}

// ensureFolderPolicy resolves the Sent Items folder for a scope recorded
// before the policy existed. It fails closed when the source cannot tell.
func (s *Service) ensureFolderPolicy(ctx context.Context, scope Scope) error {
	if len(scope.EventFields) == len(scope.FolderIDs) {
		return nil
	}
	src, err := s.activeSource()
	if err != nil {
		return err
	}
	sent, err := resolveSentFolder(ctx, src, scope.mailbox)
	if err != nil {
		return err
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error { return insertFolderPolicyTx(ctx, tx, scope, sent, s.Now()) })
}

type Range struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func (s *Service) check(ctx context.Context, actor access.Actor, action access.Action, id string, sensitive bool) error {
	return access.Check(ctx, s.db, actor, action, access.Resource{ID: id, Scope: "mailbox"}, sensitive)
}

func (s *Service) Folders(ctx context.Context, actor access.Actor) ([]Folder, error) {
	if err := s.check(ctx, actor, "read", "mail-folders", false); err != nil {
		return nil, err
	}
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	src, err := s.activeSource()
	if err != nil {
		return nil, err
	}
	m, err := src.mailbox(ctx)
	if err != nil {
		return nil, err
	}
	if err := verifyBinding(ctx, s.db.Read, m); err != nil {
		return nil, err
	}
	return src.folders(ctx, m)
}

// Login preserves the data directory's mailbox binding before saving new credentials.
func (s *Service) Login(ctx context.Context, actor access.Actor, auth *DeviceAuth, show func(DevicePrompt)) error {
	if err := access.Check(ctx, s.db, actor, "manage", access.Resource{ID: "graph-login", Scope: "local"}, false); err != nil {
		return err
	}
	if auth == nil {
		return &Failure{Kind: FailureNotConfigured}
	}
	return auth.login(ctx, show, func(m Mailbox) error { return verifyBinding(ctx, s.db.Read, m) })
}

// CheckMailbox reports a mismatch between active credentials and the local binding.
func (s *Service) CheckMailbox(ctx context.Context, actor access.Actor) error {
	if err := s.check(ctx, actor, "read", "mail-scope", false); err != nil {
		return err
	}
	src, err := s.activeSource()
	if err != nil {
		return err
	}
	m, err := src.mailbox(ctx)
	if err != nil {
		return err
	}
	return verifyBinding(ctx, s.db.Read, m)
}

// HasScope reports whether this data directory already holds a saved
// observation scope (and therefore a bound mailbox/source identity).
func HasScope(ctx context.Context, db *store.DB) (bool, error) {
	var scopes int
	if err := db.Read.QueryRowContext(ctx, `SELECT count(*) FROM mail_scope_versions`).Scan(&scopes); err != nil {
		return false, err
	}
	return scopes > 0, nil
}

func verifyBinding(ctx context.Context, q rowQuerier, m Mailbox) error {
	var bound Mailbox
	err := q.QueryRowContext(ctx, `SELECT tenant_id,mailbox_id FROM mail_scope_versions ORDER BY seq LIMIT 1`).Scan(&bound.TenantID, &bound.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if bound != m {
		if (bound.TenantID == outlookCOMTenant) != (m.TenantID == outlookCOMTenant) {
			return ErrSourceChanged
		}
		return ErrMailboxChanged
	}
	return nil
}

func (s *Service) SetScope(ctx context.Context, actor access.Actor, in ScopeInput) (Scope, error) {
	if err := access.Check(ctx, s.db, actor, "manage", access.Resource{ID: "mail-scope", Scope: "local"}, false); err != nil {
		return Scope{}, err
	}
	if err := s.check(ctx, actor, "manage", "mail-scope", false); err != nil {
		return Scope{}, err
	}
	if in.Days < 1 || in.Days > 30 || len(in.FolderIDs) < 1 || len(in.FolderIDs) > 50 {
		return Scope{}, ErrInvalidScope
	}
	ids := make([]string, 0, len(in.FolderIDs))
	seen := make(map[string]bool)
	for _, id := range in.FolderIDs {
		if !validGraphID(id) {
			return Scope{}, ErrInvalidScope
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	src, err := s.activeSource()
	if err != nil {
		return Scope{}, err
	}
	m, err := src.mailbox(ctx)
	if err != nil {
		return Scope{}, err
	}
	sentFolder, err := resolveSentFolder(ctx, src, m)
	if err != nil {
		return Scope{}, err
	}
	result := Scope{ScopeInput: ScopeInput{FolderIDs: ids, Days: in.Days}, ID: opaqueID(), RecordedAt: s.Now(), mailbox: m}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return Scope{}, err
	}
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		if err := verifyBinding(ctx, tx, m); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO mail_scope_versions(id,tenant_id,mailbox_id,folder_ids,days,recorded_at) VALUES(?,?,?,?,?,?)`, result.ID, m.TenantID, m.ID, string(encoded), in.Days, timestamp(result.RecordedAt))
		if err != nil {
			return err
		}
		if err := insertFolderPolicyTx(ctx, tx, result, sentFolder, result.RecordedAt); err != nil {
			return err
		}
		result.EventFields = make(map[string]string)
		for _, id := range ids {
			result.EventFields[id] = result.field(id)
			if id == sentFolder {
				result.EventFields[id] = EventSent
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO mail_intake_events(round_id,state,reason,recorded_at)
			SELECT r.id,'superseded','scope_changed',? FROM mail_intake_rounds r WHERE r.scope_id<>? AND
			(SELECT state FROM mail_intake_events WHERE round_id=r.id ORDER BY seq DESC LIMIT 1) IN ('queued','running','retry_wait')`, timestamp(result.RecordedAt), result.ID)
		if err != nil {
			return err
		}
		return s.enqueueScopeExclusions(ctx, tx, result, result.RecordedAt)
	})
	return result, err
}

func (s *Service) Scope(ctx context.Context, actor access.Actor) (Scope, error) {
	if err := s.check(ctx, actor, "read", "mail-scope", false); err != nil {
		return Scope{}, err
	}
	return latestScope(ctx, s.db.Read)
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func latestScope(ctx context.Context, q rowQuerier) (Scope, error) {
	var scope Scope
	var ids, recorded, backfills, fields string
	err := q.QueryRowContext(ctx, `SELECT s.id,s.tenant_id,s.mailbox_id,s.folder_ids,s.days,s.recorded_at,
		(SELECT json_group_array(json_array(r.window_start,r.window_end)) FROM mail_intake_rounds r WHERE r.scope_id=s.id AND r.kind='backfill'),
		(SELECT json_group_object(p.folder_id,p.event_field) FROM mail_scope_folder_policy p WHERE p.scope_id=s.id)
		FROM mail_scope_versions s ORDER BY s.seq DESC LIMIT 1`).Scan(&scope.ID, &scope.mailbox.TenantID, &scope.mailbox.ID, &ids, &scope.Days, &recorded, &backfills, &fields)
	if errors.Is(err, sql.ErrNoRows) {
		return Scope{}, ErrNoScope
	}
	if err != nil {
		return Scope{}, err
	}
	scope.RecordedAt = parseTime(recorded)
	if err := json.Unmarshal([]byte(ids), &scope.FolderIDs); err != nil {
		return Scope{}, err
	}
	var ranges [][2]string
	if err := json.Unmarshal([]byte(backfills), &ranges); err != nil {
		return Scope{}, err
	}
	if err := json.Unmarshal([]byte(fields), &scope.EventFields); err != nil {
		return Scope{}, err
	}
	scope.Backfills = make([]Range, 0, len(ranges))
	for _, r := range ranges {
		scope.Backfills = append(scope.Backfills, Range{Start: parseTime(r[0]), End: parseTime(r[1])})
	}
	return scope, nil
}

func opaqueID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic("system entropy unavailable")
	}
	return hex.EncodeToString(buf[:])
}

const dbTime = "2006-01-02T15:04:05.000000000Z"

func timestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(dbTime)
}

func parseTime(raw string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, raw)
	return t.UTC()
}

func boundedLimit(limit int) int {
	if limit <= 0 {
		return 100
	}
	return min(limit, 500)
}

func safeOutlookLink(raw string) string {
	// Graph's webLink can be acted on by the user only. Restrict browser targets.
	if strings.ContainsAny(raw, "\r\n\t\\") {
		return ""
	}
	return outlookURL(raw)
}
