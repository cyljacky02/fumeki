package mailsync

import (
	"context"
	"database/sql"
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
	RemovedFolderIDs  []string  `json:"removed_folder_ids"`
	HasAttachments    bool      `json:"has_attachments"`
	Candidate         bool      `json:"candidate"`
	Reason            string    `json:"reason"`
	Mailbox           Mailbox   `json:"-"`
	InternetMessageID string    `json:"-"`
	immutableID       string
	changeKey         string
	businessDigest    string
}

const itemSelect = `SELECT m.id,m.tenant_id,m.mailbox_id,m.immutable_id,m.change_key,m.fingerprint,m.subject,m.sender,m.internet_message_id,m.web_link,m.sent_at,m.received_at,m.candidate,m.reason,m.has_attachments,m.business_digest,
  (SELECT json_group_array(f.folder_id) FROM (SELECT folder_id FROM mail_folder_memberships WHERE item_id=m.id AND removed_at='' ORDER BY folder_id) f),
  (SELECT json_group_array(f.folder_id) FROM (SELECT folder_id FROM mail_folder_memberships WHERE item_id=m.id AND removed_at<>'' ORDER BY folder_id) f) FROM mailbox_items m`

func scanItem(row rowScanner) (Item, error) {
	var m Item
	var sent, received, folders, removed string
	err := row.Scan(&m.ID, &m.Mailbox.TenantID, &m.Mailbox.ID, &m.immutableID, &m.changeKey, &m.Fingerprint, &m.Subject, &m.Sender, &m.InternetMessageID, &m.WebLink, &sent, &received, &m.Candidate, &m.Reason, &m.HasAttachments, &m.businessDigest, &folders, &removed)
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
	if err := json.Unmarshal([]byte(removed), &m.RemovedFolderIDs); err != nil {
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
	now := s.now()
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
	projectCandidate(&item, scope, s.now())
	return item, nil
}

func projectCandidate(item *Item, scope Scope, now time.Time) {
	item.Candidate = false
	if scope.ID == "" || scope.mailbox != item.Mailbox || len(observedFolders(*item, scope)) == 0 {
		item.Reason = "outside_folders"
		return
	}
	if item.Reason == "draft" || item.Reason == "missing_change_key" {
		return
	}
	// The item is inside the boundary through any selected folder holding
	// it, judged by that folder's own event time (Q70).
	reason := "missing_event_time"
	for _, folder := range observedFolders(*item, scope) {
		t := eventTime(scope.field(folder), item.ReceivedAt, item.SentAt)
		if t.IsZero() {
			continue
		}
		if scope.within(t, now) {
			item.Candidate, item.Reason = true, ""
			return
		}
		reason = "outside_window"
	}
	item.Reason = reason
}

// within reports whether t falls inside the Observation Boundary's time
// dimension: the rolling window or an explicitly requested Backfill range.
func (scope Scope) within(t, now time.Time) bool {
	if t.IsZero() {
		return false
	}
	start := now.UTC().AddDate(0, 0, -scope.Days)
	if !t.Before(start) && !t.After(now) {
		return true
	}
	for _, r := range scope.Backfills {
		if !t.Before(r.Start) && !t.After(r.End) {
			return true
		}
	}
	return false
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
	Attachments []AttachmentMeta
}

// FetchBody reads the item's current body for the business fingerprint
// observed at intake (stale fingerprints are rejected). The fingerprint
// covers business metadata, not the body: a body-only edit with unchanged
// metadata is not distinguished, because Graph change keys and COM
// modification times also move on read/unread. Evidence owns body
// sanitization and persistence.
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
	projectCandidate(&item, scope, s.now())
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
	// A different change key alone (for example a read/unread toggle) is not
	// a business change. A different business digest is: the body would be
	// attributed to an observation it does not belong to (P04).
	sender := msg.From.Email.Address
	if sender == "" {
		sender = msg.Sender.Email.Address
	}
	if item.businessDigest != "" && businessDigest(msg, sender) != item.businessDigest {
		return Body{}, ErrStaleItem
	}
	var selected []Header
	for _, h := range msg.Headers {
		switch strings.ToLower(h.Name) {
		case "in-reply-to", "references":
			selected = append(selected, h)
		}
	}
	return Body{ContentType: msg.Body.ContentType, Content: msg.Body.Content, Headers: selected, Attachments: msg.Attachments}, nil
}

// FetchAttachment reads one attachment's bytes on explicit authorized demand,
// through the read-only source, within the current Observation Boundary.
func (s *Service) FetchAttachment(ctx context.Context, actor access.Actor, id, attachmentID string, limit int64) ([]byte, error) {
	if err := s.check(ctx, actor, "read", id, false); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > MaxAttachmentBytes {
		limit = MaxAttachmentBytes
	}
	s.scopeMu.RLock()
	defer s.scopeMu.RUnlock()
	item, err := readItem(ctx, s.db.Read, id)
	if err != nil {
		return nil, err
	}
	scope, err := latestScope(ctx, s.db.Read)
	if errors.Is(err, ErrNoScope) {
		return nil, ErrOutOfScope
	}
	if err != nil {
		return nil, err
	}
	projectCandidate(&item, scope, s.now())
	if !item.Candidate {
		return nil, ErrOutOfScope
	}
	src, err := s.activeSource()
	if err != nil {
		return nil, err
	}
	m, err := src.mailbox(ctx)
	if err != nil {
		return nil, err
	}
	if m != item.Mailbox {
		return nil, ErrMailboxChanged
	}
	for _, folder := range observedFolders(item, scope) {
		data, err := src.attachment(ctx, m, folder, item.immutableID, attachmentID, limit)
		var failure *Failure
		if err == nil || !errors.As(err, &failure) || failure.Kind != FailureMissing {
			return data, err
		}
	}
	return nil, &Failure{Kind: FailureMissing}
}
