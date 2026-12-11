package mailsync

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
)

type Item struct {
	ID                string    `json:"id"`
	Subject           string    `json:"subject"`
	Sender            string    `json:"sender"`
	WebLink           string    `json:"web_link"`
	Fingerprint       string    `json:"fingerprint"`
	ReceivedAt        time.Time `json:"received_at"`
	SentAt            time.Time `json:"sent_at"`
	FolderIDs         []string  `json:"folder_ids"`
	Candidate         bool      `json:"candidate"`
	Reason            string    `json:"reason"`
	Mailbox           Mailbox   `json:"-"`
	InternetMessageID string    `json:"-"`
	immutableID       string
	changeKey         string
}

const itemSelect = `SELECT m.id,m.tenant_id,m.mailbox_id,m.immutable_id,m.change_key,m.fingerprint,m.subject,m.sender,m.internet_message_id,m.web_link,m.sent_at,m.received_at,m.candidate,m.reason,
  (SELECT json_group_array(f.folder_id) FROM (SELECT folder_id FROM mail_folder_memberships WHERE item_id=m.id ORDER BY folder_id) f) FROM mailbox_items m`

func scanItem(row rowScanner) (Item, error) {
	var m Item
	var sent, received, folders string
	err := row.Scan(&m.ID, &m.Mailbox.TenantID, &m.Mailbox.ID, &m.immutableID, &m.changeKey, &m.Fingerprint, &m.Subject, &m.Sender, &m.InternetMessageID, &m.WebLink, &sent, &received, &m.Candidate, &m.Reason, &folders)
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, err
	}
	m.SentAt, m.ReceivedAt = parseTime(sent), parseTime(received)
	if err := json.Unmarshal([]byte(folders), &m.FolderIDs); err != nil {
		return Item{}, err
	}
	return m, nil
}

func (s *Service) List(ctx context.Context, actor access.Actor, limit int) ([]Item, error) {
	if err := s.check(ctx, actor, "read", "mailbox-items", false); err != nil {
		return nil, err
	}
	tx, err := s.db.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	scope, err := latestScope(ctx, tx)
	if err != nil && !errors.Is(err, ErrNoScope) {
		return nil, err
	}
	now := time.Now()
	rows, err := tx.QueryContext(ctx, itemSelect+` ORDER BY max(m.received_at,m.sent_at) DESC,m.id LIMIT ?`, boundedLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Item, 0)
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		projectCandidate(&item, scope, now)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (s *Service) Item(ctx context.Context, actor access.Actor, id string) (Item, error) {
	if err := s.check(ctx, actor, "read", id, false); err != nil {
		return Item{}, err
	}
	tx, err := s.db.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Item{}, err
	}
	defer tx.Rollback()
	item, err := s.ItemTx(ctx, tx, id)
	if err != nil {
		return Item{}, err
	}
	return item, tx.Commit()
}

// ItemTx is for an already-authorized caller composing an atomic operation.
func (s *Service) ItemTx(ctx context.Context, tx *sql.Tx, id string) (Item, error) {
	item, err := readItem(ctx, tx, id)
	if err != nil {
		return Item{}, err
	}
	scope, err := latestScope(ctx, tx)
	if err != nil && !errors.Is(err, ErrNoScope) {
		return Item{}, err
	}
	projectCandidate(&item, scope, time.Now())
	return item, nil
}

func projectCandidate(item *Item, scope Scope, now time.Time) {
	item.Candidate = false
	if scope.ID == "" || scope.mailbox != item.Mailbox || len(observedFolders(*item, scope)) == 0 {
		item.Reason = "outside_folders"
		return
	}
	if item.Reason == "draft" || item.Reason == "missing_event_time" || item.Reason == "missing_change_key" {
		return
	}
	start := now.UTC().AddDate(0, 0, -scope.Days)
	within := func(t time.Time) bool { return !t.IsZero() && !t.Before(start) && !t.After(now) }
	if !within(item.SentAt) && !within(item.ReceivedAt) {
		item.Reason = "outside_window"
		return
	}
	item.Candidate, item.Reason = true, ""
}

func (s *Service) enqueueScopeExclusions(ctx context.Context, tx *sql.Tx, scope Scope, at time.Time) error {
	if s.enqueue == nil {
		return nil
	}
	// Rows excluded at intake already have their own Classification Records.
	rows, err := tx.QueryContext(ctx, itemSelect+` WHERE m.candidate=1 AND m.tenant_id=? AND m.mailbox_id=?`, scope.mailbox.TenantID, scope.mailbox.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type exclusion struct{ id, fingerprint, reason string }
	var excluded []exclusion
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return err
		}
		projectCandidate(&item, scope, at)
		if !item.Candidate {
			excluded = append(excluded, exclusion{item.ID, item.Fingerprint, item.Reason})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range excluded {
		if err := s.enqueue(ctx, tx, item.id, item.fingerprint, item.reason, nil); err != nil {
			return err
		}
	}
	return nil
}

func observedFolders(item Item, scope Scope) []string {
	var folders []string
	for _, observed := range item.FolderIDs {
		for _, selected := range scope.FolderIDs {
			if selected == observed {
				folders = append(folders, observed)
				break
			}
		}
	}
	return folders
}

// WithCandidate checks that the mail is a current candidate, then runs use
// without holding the scope lock, so a long external operation (a Codex run)
// never makes a scope change, and the intake waiting behind it, stall. The
// operation must call CheckCandidate again immediately before it sends mail
// anywhere; case commits re-check the observation scope.
func (s *Service) WithCandidate(ctx context.Context, actor access.Actor, id, fingerprint string, use func(Item) error) error {
	item, err := s.CheckCandidate(ctx, actor, id, fingerprint)
	if err != nil {
		return err
	}
	return use(item)
}

// CheckCandidate reports whether the item, at this fingerprint, is still a
// candidate under the current scope, serialized with scope changes.
func (s *Service) CheckCandidate(ctx context.Context, actor access.Actor, id, fingerprint string) (Item, error) {
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	item, err := s.Item(ctx, actor, id)
	if err != nil {
		return Item{}, err
	}
	if item.Fingerprint != fingerprint {
		return Item{}, ErrStaleItem
	}
	if !item.Candidate {
		return Item{}, ErrOutOfScope
	}
	return item, nil
}

func readItem(ctx context.Context, q rowQuerier, id string) (Item, error) {
	return scanItem(q.QueryRowContext(ctx, itemSelect+` WHERE m.id=?`, id))
}

func persistItem(ctx context.Context, tx *sql.Tx, mailbox Mailbox, r Round, folder string, msg graphMessage, now time.Time) (Item, error) {
	m := Item{ID: opaqueID(), Mailbox: mailbox, immutableID: msg.ID, changeKey: msg.ChangeKey, Subject: msg.Subject, Sender: msg.From.Email.Address, InternetMessageID: msg.InternetMessageID, WebLink: safeOutlookLink(msg.WebLink), SentAt: parseTime(msg.Sent), ReceivedAt: parseTime(msg.Received)}
	if m.Sender == "" {
		m.Sender = msg.Sender.Email.Address
	}
	inWindow := func(t time.Time) bool {
		return !t.IsZero() && !t.Before(r.WindowStart) && !t.After(r.WindowEnd)
	}
	switch {
	case m.SentAt.IsZero() && m.ReceivedAt.IsZero():
		m.Reason = "missing_event_time"
	case msg.IsDraft:
		m.Reason = "draft"
	case msg.ChangeKey == "":
		m.Reason = "missing_change_key"
	case !inWindow(m.SentAt) && !inWindow(m.ReceivedAt):
		m.Reason = "outside_window"
	default:
		m.Candidate = true
	}
	identity, err := json.Marshal([]string{msg.ChangeKey, m.Subject, m.Sender, m.InternetMessageID, timestamp(m.SentAt), timestamp(m.ReceivedAt)})
	if err != nil {
		return Item{}, err
	}
	hash := sha256.Sum256(identity)
	m.Fingerprint = hex.EncodeToString(hash[:])
	at := timestamp(now)
	err = tx.QueryRowContext(ctx, `INSERT INTO mailbox_items(id,tenant_id,mailbox_id,immutable_id,fingerprint,change_key,subject,sender,internet_message_id,web_link,sent_at,received_at,candidate,reason,first_seen_at,last_seen_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(tenant_id,mailbox_id,immutable_id) DO UPDATE SET
		fingerprint=excluded.fingerprint,change_key=excluded.change_key,subject=excluded.subject,sender=excluded.sender,internet_message_id=excluded.internet_message_id,
		web_link=excluded.web_link,sent_at=excluded.sent_at,received_at=excluded.received_at,candidate=excluded.candidate,reason=excluded.reason,last_seen_at=excluded.last_seen_at RETURNING id`,
		m.ID, mailbox.TenantID, mailbox.ID, msg.ID, m.Fingerprint, msg.ChangeKey, m.Subject, m.Sender, m.InternetMessageID, m.WebLink, timestamp(m.SentAt), timestamp(m.ReceivedAt), m.Candidate, m.Reason, at, at).Scan(&m.ID)
	if err != nil {
		return Item{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mail_folder_memberships(item_id,folder_id,first_seen_at,last_seen_at,last_round_id) VALUES(?,?,?,?,?)
		ON CONFLICT(item_id,folder_id) DO UPDATE SET last_seen_at=excluded.last_seen_at,last_round_id=excluded.last_round_id`, m.ID, folder, at, at, r.ID)
	return m, err
}

func outlookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	switch strings.ToLower(u.Host) {
	case "outlook.office.com", "outlook.office365.com", "outlook.live.com", "outlook.cloud.microsoft":
		return u.String()
	}
	return ""
}

type Body struct {
	ContentType string
	Content     string
	Headers     []Header
}

// FetchBody obtains exactly the version observed during intake. Evidence owns
// body sanitization and persistence.
func (s *Service) FetchBody(ctx context.Context, actor access.Actor, id, fingerprint string, action access.Action) (Body, error) {
	if action != "work" && action != "read" {
		return Body{}, access.ErrDenied
	}
	if err := s.check(ctx, actor, action, id, false); err != nil {
		return Body{}, err
	}
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	item, err := readItem(ctx, s.db.Read, id)
	if err != nil {
		return Body{}, err
	}
	if item.Fingerprint != fingerprint {
		return Body{}, ErrStaleItem
	}
	scope, err := latestScope(ctx, s.db.Read)
	if errors.Is(err, ErrNoScope) {
		return Body{}, ErrOutOfScope
	}
	if err != nil {
		return Body{}, err
	}
	projectCandidate(&item, scope, time.Now())
	if !item.Candidate {
		return Body{}, ErrOutOfScope
	}
	src, err := s.activeSource()
	if err != nil {
		return Body{}, err
	}
	m, err := src.mailbox(ctx)
	if err != nil {
		return Body{}, err
	}
	if m != item.Mailbox {
		return Body{}, ErrMailboxChanged
	}
	var msg graphMessage
	for _, folder := range observedFolders(item, scope) {
		msg, err = src.messageBody(ctx, m, folder, item.immutableID)
		if err == nil {
			break
		}
		var failure *Failure
		if !errors.As(err, &failure) || failure.Kind != FailureMissing {
			return Body{}, err
		}
	}
	if err != nil {
		return Body{}, err
	}
	if msg.ChangeKey != item.changeKey {
		return Body{}, ErrStaleItem
	}
	var selected []Header
	for _, h := range msg.Headers {
		switch strings.ToLower(h.Name) {
		case "in-reply-to", "references":
			selected = append(selected, h)
		}
	}
	return Body{ContentType: msg.Body.ContentType, Content: msg.Body.Content, Headers: selected}, nil
}
