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

func identify(ctx context.Context, tx *sql.Tx, item mailsync.Item, text string, body mailsync.Body, recorded string) (string, error) {
	messageID := canonicalMessageID(item.InternetMessageID)
	state := "observed"
	var key string
	sender, parseErr := mail.ParseAddress(item.Sender)
	if messageID == "" || parseErr != nil || item.SentAt.IsZero() || strings.TrimSpace(text) == "" {
		state = "pending_identity"
		// Incomplete observations cannot participate in copy deduplication.
		// Retain the canonical ID if one is available for collision review.
		key = item.ID
	} else {
		// Include a digest of the original body so two messages with differing
		// links or inline content cannot collapse to the same sanitized text.
		bodyDigest := sha256.Sum256([]byte(body.Content))
		keyMaterial, _ := json.Marshal([]string{lowerDomain(sender.Address), item.SentAt.UTC().Format(time.RFC3339Nano), strings.TrimSpace(item.Subject), strings.ToLower(body.ContentType), hex.EncodeToString(bodyDigest[:])})
		hash := sha256.Sum256(keyMaterial)
		key = hex.EncodeToString(hash[:])
	}
	var id string
	if messageID != "" {
		err := tx.QueryRowContext(ctx, `SELECT id FROM logical_emails WHERE tenant_id=? AND mailbox_id=? AND message_id=? AND consistency_key=?`, item.Mailbox.TenantID, item.Mailbox.ID, messageID, key).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	} else {
		// Preserve the same pending Logical Email across revisions of one item.
		err := tx.QueryRowContext(ctx, `SELECT id FROM logical_emails WHERE tenant_id=? AND mailbox_id=? AND message_id='' AND consistency_key=? LIMIT 1`, item.Mailbox.TenantID, item.Mailbox.ID, key).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	id = newID()
	_, err := tx.ExecContext(ctx, `INSERT INTO logical_emails(id,tenant_id,mailbox_id,message_id,consistency_key,identity_state,recorded_at) VALUES(?,?,?,?,?,?,?)`, id, item.Mailbox.TenantID, item.Mailbox.ID, messageID, key, state, recorded)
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
