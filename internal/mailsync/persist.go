package mailsync

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// observation is the outcome of persisting one source observation.
type observation struct {
	Item    Item
	New     bool // a Mailbox Item row was created
	Changed bool // the business fingerprint changed
	Rebound bool // a COM source ID was rebound after a move
}

// businessDigest covers only business-relevant metadata. Volatile state such
// as read/unread flags and the raw change key never contributes, so a
// metadata-only change keeps the same fingerprint and enqueues no new work.
func businessDigest(msg graphMessage, sender string) string {
	var inReplyTo, references string
	for _, h := range msg.Headers {
		switch strings.ToLower(h.Name) {
		case "in-reply-to":
			inReplyTo = strings.TrimSpace(h.Value)
		case "references":
			references = strings.Join(strings.Fields(h.Value), " ")
		}
	}
	draft := "0"
	if msg.IsDraft {
		draft = "1"
	}
	attachments := "0"
	if msg.HasAttachments {
		attachments = "1"
	}
	material, _ := json.Marshal([]string{"v2", msg.Subject, sender, strings.TrimSpace(msg.InternetMessageID),
		timestamp(parseTime(msg.Sent)), timestamp(parseTime(msg.Received)), draft, attachments, inReplyTo, references})
	sum := sha256.Sum256(material)
	return hex.EncodeToString(sum[:])
}

type boundary func(time.Time) bool

// persistItem upserts one observed Mailbox Item and its active membership in
// folder. rebindFrom, when set, names the existing row whose source ID moved
// (Classic Outlook COM EntryID changes on a move).
func persistItem(ctx context.Context, tx *sql.Tx, mailbox Mailbox, roundID, folder string, msg graphMessage, now time.Time, inBoundary boundary, rebindFrom string) (observation, error) {
	m := Item{ID: opaqueID(), Mailbox: mailbox, immutableID: msg.ID, changeKey: msg.ChangeKey, Subject: msg.Subject, Sender: msg.From.Email.Address,
		InternetMessageID: msg.InternetMessageID, WebLink: safeOutlookLink(msg.WebLink), SentAt: parseTime(msg.Sent), ReceivedAt: parseTime(msg.Received), HasAttachments: msg.HasAttachments}
	if m.Sender == "" {
		m.Sender = msg.Sender.Email.Address
	}
	switch {
	case m.SentAt.IsZero() && m.ReceivedAt.IsZero():
		m.Reason = "missing_event_time"
	case msg.IsDraft:
		m.Reason = "draft"
	case msg.ChangeKey == "":
		m.Reason = "missing_change_key"
	case !inBoundary(m.SentAt) && !inBoundary(m.ReceivedAt):
		m.Reason = "outside_window"
	default:
		m.Candidate = true
	}
	digest := businessDigest(msg, m.Sender)
	at := timestamp(now)
	var out observation
	if rebindFrom != "" {
		var previous string
		err := tx.QueryRowContext(ctx, `SELECT immutable_id FROM mailbox_items WHERE id=? AND tenant_id=? AND mailbox_id=?`, rebindFrom, mailbox.TenantID, mailbox.ID).Scan(&previous)
		if err != nil {
			return observation{}, err
		}
		if previous != msg.ID {
			if _, err := tx.ExecContext(ctx, `UPDATE mailbox_items SET immutable_id=? WHERE id=?`, msg.ID, rebindFrom); err != nil {
				return observation{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mail_source_id_history(item_id,previous_id,current_id,folder_id,rule,round_id,recorded_at) VALUES(?,?,?,?,?,?,?)`,
				rebindFrom, previous, msg.ID, folder, "message_id_move_detection", roundID, at); err != nil {
				return observation{}, err
			}
			// The previous source ID no longer exists anywhere, so every other
			// active membership it held is a folder the item left.
			if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_memberships SET removed_at=? WHERE item_id=? AND folder_id<>? AND removed_at=''`, at, rebindFrom, folder); err != nil {
				return observation{}, err
			}
			out.Rebound = true
		}
	}
	var existingID, existingDigest, existingFingerprint string
	err := tx.QueryRowContext(ctx, `SELECT id,business_digest,fingerprint FROM mailbox_items WHERE tenant_id=? AND mailbox_id=? AND immutable_id=?`, mailbox.TenantID, mailbox.ID, msg.ID).Scan(&existingID, &existingDigest, &existingFingerprint)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		m.Fingerprint = digest
		out.New = true
		_, err = tx.ExecContext(ctx, `INSERT INTO mailbox_items(id,tenant_id,mailbox_id,immutable_id,fingerprint,change_key,subject,sender,internet_message_id,web_link,sent_at,received_at,candidate,reason,first_seen_at,last_seen_at,business_digest,has_attachments)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			m.ID, mailbox.TenantID, mailbox.ID, msg.ID, m.Fingerprint, msg.ChangeKey, m.Subject, m.Sender, m.InternetMessageID, m.WebLink, timestamp(m.SentAt), timestamp(m.ReceivedAt), m.Candidate, m.Reason, at, at, digest, m.HasAttachments)
	case err == nil:
		m.ID = existingID
		m.Fingerprint = existingFingerprint
		// A legacy (M1) row has no digest; its fingerprint already covered the
		// business fields, so adopt the digest without reissuing work.
		if existingDigest != "" && existingDigest != digest {
			m.Fingerprint = digest
			out.Changed = true
		}
		_, err = tx.ExecContext(ctx, `UPDATE mailbox_items SET fingerprint=?,change_key=?,subject=?,sender=?,internet_message_id=?,web_link=?,sent_at=?,received_at=?,candidate=?,reason=?,last_seen_at=?,business_digest=?,has_attachments=? WHERE id=?`,
			m.Fingerprint, msg.ChangeKey, m.Subject, m.Sender, m.InternetMessageID, m.WebLink, timestamp(m.SentAt), timestamp(m.ReceivedAt), m.Candidate, m.Reason, at, digest, m.HasAttachments, m.ID)
	}
	if err != nil {
		return observation{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mail_folder_memberships(item_id,folder_id,first_seen_at,last_seen_at,last_round_id) VALUES(?,?,?,?,?)
		ON CONFLICT(item_id,folder_id) DO UPDATE SET last_seen_at=excluded.last_seen_at,last_round_id=excluded.last_round_id,removed_at='',window_state='in_window'`, m.ID, folder, at, at, roundID)
	if err != nil {
		return observation{}, err
	}
	if !m.Candidate && m.Reason == "outside_window" {
		_, err = tx.ExecContext(ctx, `UPDATE mail_folder_memberships SET window_state='outside_window' WHERE item_id=? AND folder_id=?`, m.ID, folder)
	}
	out.Item = m
	return out, err
}

// removeMembership records that the source no longer holds the item in the
// folder. It never deletes the Mailbox Item, its Evidence or any case link.
// It reports the item's row ID when a membership was actually removed.
func removeMembership(ctx context.Context, tx *sql.Tx, mailbox Mailbox, roundID, folder, sourceID string, now time.Time) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `UPDATE mail_folder_memberships SET removed_at=?,last_round_id=? WHERE folder_id=? AND removed_at='' AND item_id=
		(SELECT id FROM mailbox_items WHERE tenant_id=? AND mailbox_id=? AND immutable_id=?) RETURNING item_id`, timestamp(now), roundID, folder, mailbox.TenantID, mailbox.ID, sourceID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// moveCandidate looks for an existing Mailbox Item with the same identity
// evidence (canonical Message-ID, sender and sent time) under a different
// source ID. It returns the row ID, its source ID and whether it still has an
// active folder membership. Exactly one match is required.
func moveCandidate(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, mailbox Mailbox, msg graphMessage) (id, sourceID string, active bool, err error) {
	msgID := strings.TrimSpace(msg.InternetMessageID)
	sender := msg.From.Email.Address
	if sender == "" {
		sender = msg.Sender.Email.Address
	}
	sent := parseTime(msg.Sent)
	if msgID == "" || sender == "" || sent.IsZero() {
		return "", "", false, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT m.id,m.immutable_id,EXISTS(SELECT 1 FROM mail_folder_memberships f WHERE f.item_id=m.id AND f.removed_at='')
		FROM mailbox_items m WHERE m.tenant_id=? AND m.mailbox_id=? AND m.internet_message_id=? AND m.sent_at=? AND lower(m.sender)=lower(?) AND m.immutable_id<>? LIMIT 2`,
		mailbox.TenantID, mailbox.ID, msgID, timestamp(sent), sender, msg.ID)
	if err != nil {
		return "", "", false, err
	}
	defer rows.Close()
	var n int
	for rows.Next() {
		n++
		if err := rows.Scan(&id, &sourceID, &active); err != nil {
			return "", "", false, err
		}
	}
	if err := rows.Err(); err != nil || n != 1 {
		return "", "", false, err
	}
	return id, sourceID, active, nil
}

// detectMoves applies the Classic Outlook COM move rule (ADR 0013 addendum)
// before a page commit. For each observed source ID that is new locally and
// matches exactly one existing item by identity evidence: if the existing
// item has no active membership, or the source confirms its old ID no longer
// exists, the observation is the same Mailbox Item after a move.
func (s *Service) detectMoves(ctx context.Context, src MailSource, mailbox Mailbox, messages []graphMessage) (map[string]string, error) {
	if src.stableIDs() {
		return nil, nil
	}
	rebind := make(map[string]string)
	claimed := make(map[string]bool)
	for _, msg := range messages {
		var known int
		if err := s.db.Read.QueryRowContext(ctx, `SELECT count(*) FROM mailbox_items WHERE tenant_id=? AND mailbox_id=? AND immutable_id=?`, mailbox.TenantID, mailbox.ID, msg.ID).Scan(&known); err != nil {
			return nil, err
		}
		if known > 0 {
			continue
		}
		id, oldID, active, err := moveCandidate(ctx, s.db.Read, mailbox, msg)
		if err != nil {
			return nil, err
		}
		if id == "" || claimed[id] {
			continue
		}
		if active {
			_, err := src.item(ctx, mailbox, oldID)
			var failure *Failure
			if err == nil {
				continue // the old copy still exists: a distinct Mailbox Item
			}
			if !errors.As(err, &failure) || failure.Kind != FailureMissing {
				return nil, err
			}
		}
		claimed[id] = true
		rebind[msg.ID] = id
	}
	return rebind, nil
}
