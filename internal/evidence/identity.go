package evidence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/mailsync"
)

func canonicalMessageID(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < 5 || len(value) > 512 || value[0] != '<' || value[len(value)-1] != '>' {
		return ""
	}
	inside := value[1 : len(value)-1]
	at := strings.LastIndexByte(inside, '@')
	if at <= 0 || at == len(inside)-1 || strings.Count(inside, "@") != 1 {
		return ""
	}
	for _, r := range inside {
		if r <= ' ' || r >= 127 || strings.ContainsRune("<>(),;:\\\"[]", r) {
			return ""
		}
	}
	return "<" + inside[:at] + "@" + strings.ToLower(inside[at+1:]) + ">"
}

// normalizedTextDigest is supporting identity evidence only. It is computed
// on sanitized text with whitespace collapsed and case folded, never on raw
// HTML bytes, so Safe Links rewriting or a regenerated HTMLBody cannot cause
// a false collision_review (Q71).
func normalizedTextDigest(text string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(text), " "))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// identify assigns the revision's Logical Email. Copy identity is canonical
// Message-ID plus sender and sent time; a contradicting normalized-text
// digest under the same identity is kept separate as collision_review. A new
// Evidence revision of an existing Mailbox Item never re-splits its Logical
// Email.
// itemLookup reads a Mailbox Item through MailSync's entry point; Evidence
// never queries MailSync tables directly (ADR 0006, ADR 0008).
type itemLookup func(ctx context.Context, tx *sql.Tx, id string) (mailsync.Item, error)

func identify(ctx context.Context, tx *sql.Tx, lookup itemLookup, item mailsync.Item, text string, recorded string) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT logical_email_id FROM evidence_revisions WHERE item_id=? ORDER BY recorded_at DESC LIMIT 1`, item.ID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	messageID := canonicalMessageID(item.InternetMessageID)
	digest := normalizedTextDigest(text)
	sender, parseErr := mail.ParseAddress(item.Sender)
	if messageID == "" || parseErr != nil || item.SentAt.IsZero() || strings.TrimSpace(text) == "" {
		// Incomplete observations cannot participate in copy deduplication.
		// Retain the canonical ID if one is available for collision review.
		id = newID()
		_, err := tx.ExecContext(ctx, `INSERT INTO logical_emails(id,tenant_id,mailbox_id,message_id,consistency_key,identity_state,recorded_at,text_digest) VALUES(?,?,?,?,?,?,?,?)`,
			id, item.Mailbox.TenantID, item.Mailbox.ID, messageID, item.ID, "pending_identity", recorded, digest)
		return id, err
	}
	senderKey := lowerDomain(sender.Address)
	sent := item.SentAt.UTC()
	// Compare against the evidence behind every Logical Email with this
	// Message-ID, so identity never depends on how an older key was built.
	rows, err := tx.QueryContext(ctx, `SELECT l.id,l.text_digest,r.item_id,r.body_text FROM logical_emails l
		JOIN evidence_revisions r ON r.id=(SELECT id FROM evidence_revisions WHERE logical_email_id=l.id ORDER BY recorded_at LIMIT 1)
		WHERE l.tenant_id=? AND l.mailbox_id=? AND l.message_id=? AND l.identity_state<>'pending_identity' ORDER BY l.recorded_at,l.id`, item.Mailbox.TenantID, item.Mailbox.ID, messageID)
	if err != nil {
		return "", err
	}
	type candidate struct{ id, digest, itemID, text string }
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.digest, &c.itemID, &c.text); err != nil {
			rows.Close()
			return "", err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	for _, c := range candidates {
		copyItem, err := lookup(ctx, tx, c.itemID)
		if err != nil {
			return "", err
		}
		other, err := mail.ParseAddress(copyItem.Sender)
		if c.digest == "" {
			c.digest = normalizedTextDigest(c.text)
		}
		if err == nil && strings.EqualFold(lowerDomain(other.Address), senderKey) && copyItem.SentAt.Equal(sent) && c.digest == digest {
			return c.id, nil
		}
	}
	state := "observed"
	if len(candidates) > 0 {
		state = "collision_review"
	}
	keyMaterial, _ := json.Marshal([]string{senderKey, sent.Format(time.RFC3339Nano), digest})
	hash := sha256.Sum256(keyMaterial)
	id = newID()
	_, err = tx.ExecContext(ctx, `INSERT INTO logical_emails(id,tenant_id,mailbox_id,message_id,consistency_key,identity_state,recorded_at,text_digest) VALUES(?,?,?,?,?,?,?,?)`,
		id, item.Mailbox.TenantID, item.Mailbox.ID, messageID, hex.EncodeToString(hash[:]), state, recorded, digest)
	return id, err
}

func lowerDomain(address string) string {
	at := strings.LastIndexByte(address, '@')
	if at < 0 {
		return address
	}
	return address[:at] + strings.ToLower(address[at:])
}

type replyHeader struct {
	name, id string
	ordinal  int
}

func replyHeaders(headers []mailsync.Header) []replyHeader {
	var parsed []replyHeader
	seen := make(map[string]bool)
	ordinals := make(map[string]int)
	for _, h := range headers {
		name := strings.ToLower(h.Name)
		if name != "in-reply-to" && name != "references" {
			continue
		}
		value := h.Value
		if len(value) > 16<<10 {
			continue
		}
		for ordinals[name] < 100 {
			start := strings.IndexByte(value, '<')
			if start < 0 {
				break
			}
			value = value[start:]
			end := strings.IndexByte(value, '>')
			if end < 0 {
				break
			}
			id := canonicalMessageID(value[:end+1])
			value = value[end+1:]
			if id == "" || seen[name+"\n"+id] {
				continue
			}
			seen[name+"\n"+id] = true
			parsed = append(parsed, replyHeader{name, id, ordinals[name]})
			ordinals[name]++
		}
	}
	return parsed
}

func recordHeaders(ctx context.Context, tx *sql.Tx, revisionID string, headers []mailsync.Header) error {
	for _, h := range replyHeaders(headers) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_reply_headers(revision_id,header,ordinal,message_id) VALUES(?,?,?,?)`, revisionID, h.name, h.ordinal, h.id); err != nil {
			return err
		}
	}
	return nil
}

// RecordObservationTx retains reply headers that Graph returned in the metadata page.
func RecordObservationTx(ctx context.Context, tx *sql.Tx, itemID, fingerprint string, headers []mailsync.Header) error {
	for _, h := range replyHeaders(headers) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_observed_reply_headers(item_id,fingerprint,header,ordinal,message_id,ref) VALUES(?,?,?,?,?,?) ON CONFLICT(item_id,fingerprint,header,message_id) DO NOTHING`, itemID, fingerprint, h.name, h.ordinal, h.id, "header-"+newID()); err != nil {
			return err
		}
	}
	return nil
}
