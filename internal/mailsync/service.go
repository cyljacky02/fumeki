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
	messages(ctx context.Context, mailbox Mailbox, folder string, start, end time.Time, next string) ([]graphMessage, string, error)
	messageBody(ctx context.Context, mailbox Mailbox, folder, id string) (graphMessage, error)
}

type Service struct {
	db       *store.DB
	source   MailSource
	enqueue  EnqueueFunc
	intakeMu sync.Mutex
	scopeMu  sync.RWMutex
}

func New(db *store.DB, source MailSource, enqueue EnqueueFunc) *Service {
	return &Service{db: db, source: source, enqueue: enqueue}
}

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
	mailbox    Mailbox
}

type Round struct {
	ID          string     `json:"id"`
	ScopeID     string     `json:"scope_id"`
	State       string     `json:"state"`
	Reason      string     `json:"reason"`
	Pages       int        `json:"pages"`
	Items       int        `json:"items"`
	WindowStart time.Time  `json:"window_start"`
	WindowEnd   time.Time  `json:"window_end"`
	RetryAt     *time.Time `json:"retry_at,omitempty"`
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
	result := Scope{ScopeInput: ScopeInput{FolderIDs: ids, Days: in.Days}, ID: opaqueID(), RecordedAt: time.Now().UTC(), mailbox: m}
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
	var ids, recorded string
	err := q.QueryRowContext(ctx, `SELECT id,tenant_id,mailbox_id,folder_ids,days,recorded_at FROM mail_scope_versions ORDER BY seq DESC LIMIT 1`).Scan(&scope.ID, &scope.mailbox.TenantID, &scope.mailbox.ID, &ids, &scope.Days, &recorded)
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
