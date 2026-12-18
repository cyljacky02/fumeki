package mailsync

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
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

// businessDigest covers business-relevant metadata plus cheap content proxies
// (Graph bodyPreview hash; Classic Outlook MessageSize — owner decision P04b
// option 2). Volatile state such as read/unread flags and the raw change key
// never contributes, so a metadata-only change keeps the same fingerprint and
// enqueues no new work.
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
	var previewDigest string
	if preview := strings.TrimSpace(msg.BodyPreview); preview != "" {
		sum := sha256.Sum256([]byte(preview))
		previewDigest = hex.EncodeToString(sum[:])
	}
	var sizeText string
	if msg.MessageSize > 0 {
		sizeText = strconv.FormatInt(msg.MessageSize, 10)
	}
	material, _ := json.Marshal([]string{"v3", msg.Subject, sender, strings.TrimSpace(msg.InternetMessageID),
		timestamp(parseTime(msg.Sent)), timestamp(parseTime(msg.Received)), draft, attachments, inReplyTo, references, previewDigest, sizeText})
	sum := sha256.Sum256(material)
	return hex.EncodeToString(sum[:])
}

type boundary func(time.Time) bool

// rebindTarget is a Classic Outlook COM move decided before the commit: the
// existing row and the source ID it held when the move was verified.
type rebindTarget struct{ itemID, oldID string }

// persistItem upserts one observed Mailbox Item and its active membership in
// folder. observedAt is when the source reported msg: a commit never lets an
// older observation overwrite newer item state, nor resurrect a membership
// removed after it (P02). The folder's event time (received, or sent for
// Sent Items) decides the Observation Boundary (Q70).
func persistItem(ctx context.Context, tx *sql.Tx, mailbox Mailbox, roundID, folder string, msg graphMessage, observedAt time.Time, eventField string, inBoundary boundary, rebind *rebindTarget) (observation, error) {
	m := Item{ID: opaqueID(), Mailbox: mailbox, immutableID: msg.ID, changeKey: msg.ChangeKey, Subject: msg.Subject, Sender: msg.From.Email.Address,
		InternetMessageID: msg.InternetMessageID, WebLink: safeOutlookLink(msg.WebLink), SentAt: parseTime(msg.Sent), ReceivedAt: parseTime(msg.Received), HasAttachments: msg.HasAttachments}
	if m.Sender == "" {
		m.Sender = msg.Sender.Email.Address
	}
	event := eventTime(eventField, m.ReceivedAt, m.SentAt)
	switch {
	case event.IsZero():
		m.Reason = "missing_event_time"
	case msg.IsDraft:
		m.Reason = "draft"
	case msg.ChangeKey == "":
		m.Reason = "missing_change_key"
	case !inBoundary(event):
		m.Reason = "outside_window"
	default:
		m.Candidate = true
	}
	digest := businessDigest(msg, m.Sender)
	at := timestamp(observedAt)
	var out observation
	if rebind != nil {
		var current, targetSeen string
		err := tx.QueryRowContext(ctx, `SELECT immutable_id,last_seen_at FROM mailbox_items WHERE id=? AND tenant_id=? AND mailbox_id=?`, rebind.itemID, mailbox.TenantID, mailbox.ID).Scan(&current, &targetSeen)
		if err != nil {
			return observation{}, err
		}
		if targetSeen > at {
			// The item was observed under its old ID after this observation:
			// the move evidence is stale. Write nothing; the next round
			// re-evaluates with fresh evidence.
			return observation{}, nil
		}
		// Rebind only if nothing changed since the move was verified;
		// otherwise keep the observation as a distinct item (never conflate).
		if current == rebind.oldID {
			if _, err := tx.ExecContext(ctx, `UPDATE mailbox_items SET immutable_id=? WHERE id=?`, msg.ID, rebind.itemID); err != nil {
				return observation{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mail_source_id_history(item_id,previous_id,current_id,folder_id,rule,round_id,recorded_at) VALUES(?,?,?,?,?,?,?)`,
				rebind.itemID, current, msg.ID, folder, "message_id_move_detection_old_id_absent", roundID, at); err != nil {
				return observation{}, err
			}
			// The previous source ID no longer exists anywhere, so every other
			// active membership it held is a folder the item left.
			if _, err := tx.ExecContext(ctx, `UPDATE mail_folder_memberships SET removed_at=?,last_round_id=? WHERE item_id=? AND folder_id<>? AND removed_at=''`, at, roundID, rebind.itemID, folder); err != nil {
				return observation{}, err
			}
			out.Rebound = true
		}
	}
	var existingID, existingDigest, existingFingerprint, lastSeen string
	err := tx.QueryRowContext(ctx, `SELECT id,business_digest,fingerprint,last_seen_at FROM mailbox_items WHERE tenant_id=? AND mailbox_id=? AND immutable_id=?`, mailbox.TenantID, mailbox.ID, msg.ID).
		Scan(&existingID, &existingDigest, &existingFingerprint, &lastSeen)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		m.Fingerprint = digest
		out.New = true
		_, err = tx.ExecContext(ctx, `INSERT INTO mailbox_items(id,tenant_id,mailbox_id,immutable_id,fingerprint,change_key,subject,sender,internet_message_id,web_link,sent_at,received_at,candidate,reason,first_seen_at,last_seen_at,business_digest,has_attachments,source_created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			m.ID, mailbox.TenantID, mailbox.ID, msg.ID, m.Fingerprint, msg.ChangeKey, m.Subject, m.Sender, m.InternetMessageID, m.WebLink, timestamp(m.SentAt), timestamp(m.ReceivedAt), m.Candidate, m.Reason, at, at, digest, m.HasAttachments, timestamp(parseTime(msg.Created)))
	case err == nil && lastSeen > at:
		// A newer observation was committed after this one was read: keep
		// the newer item state and report the current row (P02).
		current, err := readItem(ctx, tx, existingID)
		if err != nil {
			return observation{}, err
		}
		out.Item = current
		return out, nil
	case err == nil:
		m.ID = existingID
		m.Fingerprint = existingFingerprint
		// A legacy (M1) row has no digest; its fingerprint already covered the
		// business fields, so adopt the digest without reissuing work.
		if existingDigest != "" && existingDigest != digest {
			m.Fingerprint = digest
			out.Changed = true
		}
		_, err = tx.ExecContext(ctx, `UPDATE mailbox_items SET fingerprint=?,change_key=?,subject=?,sender=?,internet_message_id=?,web_link=?,sent_at=?,received_at=?,candidate=?,reason=?,last_seen_at=?,business_digest=?,has_attachments=?,
			source_created_at=CASE WHEN ?<>'' THEN ? ELSE source_created_at END WHERE id=?`,
			m.Fingerprint, msg.ChangeKey, m.Subject, m.Sender, m.InternetMessageID, m.WebLink, timestamp(m.SentAt), timestamp(m.ReceivedAt), m.Candidate, m.Reason, at, digest, m.HasAttachments,
			timestamp(parseTime(msg.Created)), timestamp(parseTime(msg.Created)), m.ID)
	}
	if err != nil {
		return observation{}, err
	}
	// Never resurrect a membership whose removal was recorded after this
	// observation; never let an older observation move last_seen backwards.
	_, err = tx.ExecContext(ctx, `INSERT INTO mail_folder_memberships(item_id,folder_id,first_seen_at,last_seen_at,last_round_id) VALUES(?,?,?,?,?)
		ON CONFLICT(item_id,folder_id) DO UPDATE SET
		removed_at=CASE WHEN removed_at<>'' AND removed_at>excluded.last_seen_at THEN removed_at ELSE '' END,
		last_round_id=CASE WHEN excluded.last_seen_at>=last_seen_at THEN excluded.last_round_id ELSE last_round_id END,
		last_seen_at=max(last_seen_at,excluded.last_seen_at),window_state='in_window'`, m.ID, folder, at, at, roundID)
	if err != nil {
		return observation{}, err
	}
	if !m.Candidate && m.Reason == "outside_window" {
		_, err = tx.ExecContext(ctx, `UPDATE mail_folder_memberships SET window_state='outside_window' WHERE item_id=? AND folder_id=?`, m.ID, folder)
	}
	out.Item = m
	return out, err
}

// removal is a folder membership to remove. version, when set, is the
// membership state ("last_seen_at|last_round_id") the decision was based
// on; the removal applies only if it is unchanged at commit (P02). An empty
// version is an authoritative source tombstone (Graph @removed).
type removal struct{ sourceID, version string }

// removeMembership records that the source no longer holds the item in the
// folder. It never deletes the Mailbox Item, its Evidence or any case link.
// It reports the item's row ID when a membership was actually removed.
func removeMembership(ctx context.Context, tx *sql.Tx, mailbox Mailbox, roundID, folder string, rm removal, now time.Time) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `UPDATE mail_folder_memberships SET removed_at=?,last_round_id=? WHERE folder_id=? AND removed_at='' AND item_id=
		(SELECT id FROM mailbox_items WHERE tenant_id=? AND mailbox_id=? AND immutable_id=?) AND (?='' OR last_seen_at||'|'||last_round_id=?) RETURNING item_id`,
		timestamp(now), roundID, folder, mailbox.TenantID, mailbox.ID, rm.sourceID, rm.version, rm.version).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// eventTime is the folder's Observation Boundary time: sent time for Sent
// Items, received time otherwise (Q70).
func eventTime(field string, received, sent time.Time) time.Time {
	if field == EventSent {
		return sent
	}
	return received
}

// moveCandidate looks for an existing Mailbox Item with the same identity
// evidence (canonical Message-ID, sender and sent time) under a different
// source ID. It returns the row ID, its source ID and whether it still has an
// active folder membership. Exactly one match is required.
func moveCandidate(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, mailbox Mailbox, msg graphMessage) (id, sourceID, created string, err error) {
	msgID := strings.TrimSpace(msg.InternetMessageID)
	sender := msg.From.Email.Address
	if sender == "" {
		sender = msg.Sender.Email.Address
	}
	sent := parseTime(msg.Sent)
	if msgID == "" || sender == "" || sent.IsZero() {
		return "", "", "", nil
	}
	rows, err := q.QueryContext(ctx, `SELECT m.id,m.immutable_id,m.source_created_at
		FROM mailbox_items m WHERE m.tenant_id=? AND m.mailbox_id=? AND m.internet_message_id=? AND m.sent_at=? AND lower(m.sender)=lower(?) AND m.immutable_id<>? LIMIT 2`,
		mailbox.TenantID, mailbox.ID, msgID, timestamp(sent), sender, msg.ID)
	if err != nil {
		return "", "", "", err
	}
	defer rows.Close()
	var n int
	for rows.Next() {
		n++
		if err := rows.Scan(&id, &sourceID, &created); err != nil {
			return "", "", "", err
		}
	}
	if err := rows.Err(); err != nil || n != 1 {
		return "", "", "", err
	}
	return id, sourceID, created, nil
}

// detectMoves applies the Classic Outlook COM move rule (ADR 0013 addendum)
// before a page commit. A source ID that is new locally and matches exactly
// one existing item by identity evidence is the same Mailbox Item after a
// move only if the source confirms the existing item's old EntryID no
// longer exists. An old ID that still exists anywhere (including an
// unselected folder) means a distinct copy, which stays a distinct item.
func (s *Service) detectMoves(ctx context.Context, src MailSource, mailbox Mailbox, messages []graphMessage) (map[string]*rebindTarget, error) {
	if src.stableIDs() {
		return nil, nil
	}
	rebind := make(map[string]*rebindTarget)
	claimed := make(map[string]bool)
	for _, msg := range messages {
		var known int
		if err := s.db.Read.QueryRowContext(ctx, `SELECT count(*) FROM mailbox_items WHERE tenant_id=? AND mailbox_id=? AND immutable_id=?`, mailbox.TenantID, mailbox.ID, msg.ID).Scan(&known); err != nil {
			return nil, err
		}
		if known > 0 {
			continue
		}
		id, oldID, created, err := moveCandidate(ctx, s.db.Read, mailbox, msg)
		if err != nil {
			return nil, err
		}
		// A move preserves the source creation time; a copy gets a new one.
		// Without matching creation evidence the observation stays a
		// distinct item (ambiguity is never resolved by conflation).
		if id == "" || claimed[id] || created == "" || created != timestamp(parseTime(msg.Created)) {
			continue
		}
		_, err = src.item(ctx, mailbox, oldID)
		var failure *Failure
		if err == nil {
			continue // the old copy still exists: a distinct Mailbox Item
		}
		if !errors.As(err, &failure) || failure.Kind != FailureMissing {
			return nil, err
		}
		claimed[id] = true
		rebind[msg.ID] = &rebindTarget{itemID: id, oldID: oldID}
	}
	return rebind, nil
}
