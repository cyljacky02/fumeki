package evidence

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/mailsync"
)

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func revisionID(ctx context.Context, q rowQuerier, item mailsync.Item) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM evidence_revisions WHERE item_id=? AND fingerprint=?`, item.ID, item.Fingerprint).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *Service) CurrentRevision(ctx context.Context, actor access.Actor, itemID string) (string, error) {
	item, err := s.mail.Item(ctx, actor, itemID)
	if err != nil {
		return "", err
	}
	return revisionID(ctx, s.db.Read, item)
}

// MailFactsTx reads metadata and the current revision ID after the caller
// authorizes its enclosing case or decision operation.
func (s *Service) MailFactsTx(ctx context.Context, tx *sql.Tx, itemID string) (mailsync.Item, string, error) {
	item, err := s.mail.ItemTx(ctx, tx, itemID)
	if err != nil {
		return mailsync.Item{}, "", err
	}
	id, err := revisionID(ctx, tx, item)
	return item, id, err
}

type ReplyMatch struct {
	Item       mailsync.Item
	EvidenceID string
}

// ReplyCandidatesTx returns observations backed by literal reply headers in
// the same mailbox. The caller authorizes and commits any proposed case link.
func (s *Service) ReplyCandidatesTx(ctx context.Context, tx *sql.Tx, itemID string) ([]ReplyMatch, error) {
	item, revision, err := s.MailFactsTx(ctx, tx, itemID)
	if err != nil {
		return nil, err
	}
	return s.replyCandidates(ctx, tx, item, revision)
}

func (s *Service) replyCandidates(ctx context.Context, tx *sql.Tx, item mailsync.Item, revision string) ([]ReplyMatch, error) {
	out := make([]ReplyMatch, 0)
	if revision == "" {
		return out, nil
	}
	type candidate struct {
		id, fingerprint, ref, logicalID string
		reverse                         bool
	}
	var matches []candidate
	messageID := canonicalMessageID(item.InternetMessageID)
	var logicalID string
	if messageID != "" {
		err := tx.QueryRowContext(ctx, `SELECT l.id FROM evidence_revisions r JOIN logical_emails l ON l.id=r.logical_email_id WHERE r.id=? AND l.identity_state='observed'
			AND (SELECT count(*) FROM logical_emails WHERE tenant_id=l.tenant_id AND mailbox_id=l.mailbox_id AND message_id=l.message_id)=1`, revision).Scan(&logicalID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			// Forward: observations whose In-Reply-To / References point to this item.
			rows, err := tx.QueryContext(ctx, `SELECT r.item_id,r.fingerprint,r.id,r.logical_email_id,0 AS origin FROM evidence_reply_headers h
				JOIN evidence_revisions r ON r.id=h.revision_id WHERE h.message_id=? AND r.item_id<>? AND r.logical_email_id<>?
				UNION ALL
				SELECT item_id,fingerprint,ref,'',1 FROM evidence_observed_reply_headers WHERE message_id=? AND item_id<>?
				ORDER BY origin,1,3`, messageID, item.ID, logicalID, messageID, item.ID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var c candidate
				var origin int
				if err := rows.Scan(&c.id, &c.fingerprint, &c.ref, &c.logicalID, &origin); err != nil {
					rows.Close()
					return nil, err
				}
				matches = append(matches, c)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
		}
	}
	// Reverse: when an earlier original arrives late (for example via Backfill)
	// after a reply already created a Mail Case, match unique observed parents
	// referenced by this item's reply headers.
	revRows, err := tx.QueryContext(ctx, `WITH refs(message_id) AS (
			SELECT message_id FROM evidence_reply_headers WHERE revision_id=?
			UNION
			SELECT message_id FROM evidence_observed_reply_headers WHERE item_id=? AND fingerprint=?
		)
		SELECT r.item_id,r.fingerprint,r.id,r.logical_email_id FROM refs
		JOIN logical_emails l ON l.tenant_id=? AND l.mailbox_id=? AND l.message_id=refs.message_id AND l.identity_state='observed'
		JOIN evidence_revisions r ON r.logical_email_id=l.id
		WHERE r.item_id<>? AND r.logical_email_id<>?
		  AND (SELECT count(*) FROM logical_emails WHERE tenant_id=l.tenant_id AND mailbox_id=l.mailbox_id AND message_id=l.message_id)=1
		ORDER BY r.item_id,r.id`,
		revision, item.ID, item.Fingerprint, item.Mailbox.TenantID, item.Mailbox.ID, item.ID, logicalID)
	if err != nil {
		return nil, err
	}
	for revRows.Next() {
		var c candidate
		c.reverse = true
		if err := revRows.Scan(&c.id, &c.fingerprint, &c.ref, &c.logicalID); err != nil {
			revRows.Close()
			return nil, err
		}
		matches = append(matches, c)
	}
	if err := revRows.Err(); err != nil {
		revRows.Close()
		return nil, err
	}
	if err := revRows.Close(); err != nil {
		return nil, err
	}
	seenItems, seenLogical := make(map[string]bool), make(map[string]bool)
	for _, c := range matches {
		if seenItems[c.id] {
			continue
		}
		other, err := s.mail.ItemTx(ctx, tx, c.id)
		if err != nil {
			return nil, err
		}
		if other.Mailbox != item.Mailbox || other.Fingerprint != c.fingerprint {
			continue
		}
		if messageID != "" && canonicalMessageID(other.InternetMessageID) == messageID {
			continue
		}
		if !item.SentAt.IsZero() && !other.SentAt.IsZero() {
			if c.reverse && other.SentAt.After(item.SentAt) {
				continue
			}
			if !c.reverse && other.SentAt.Before(item.SentAt) {
				continue
			}
		}
		seenItems[c.id] = true
		if c.logicalID != "" && seenLogical[c.logicalID] {
			continue
		}
		seenLogical[c.logicalID] = true
		out = append(out, ReplyMatch{Item: other, EvidenceID: c.ref})
		if len(out) == 100 {
			break
		}
	}
	return out, nil
}

func (s *Service) detail(ctx context.Context, itemID string) (Detail, error) {
	tx, err := s.db.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Detail{}, err
	}
	defer tx.Rollback()
	item, id, err := s.MailFactsTx(ctx, tx, itemID)
	if err != nil {
		return Detail{}, err
	}
	out := Detail{Item: item, IdentityState: "unresolved", Status: "pending", Reason: "body_not_fetched", Replies: make([]mailsync.Item, 0)}
	if id == "" {
		if item.Reason != "" {
			out.Reason = item.Reason
		}
		err := tx.QueryRowContext(ctx, `SELECT reason FROM evidence_pending WHERE item_id=? AND fingerprint=?`, item.ID, item.Fingerprint).Scan(&out.Reason)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Detail{}, err
		}
		return out, tx.Commit()
	}
	var conflicts int
	err = tx.QueryRowContext(ctx, `SELECT l.id,l.identity_state,
		(SELECT count(*) FROM logical_emails WHERE tenant_id=l.tenant_id AND mailbox_id=l.mailbox_id AND message_id=l.message_id AND message_id<>'')
		FROM logical_emails l JOIN evidence_revisions r ON l.id=r.logical_email_id WHERE r.id=?`, id).Scan(&out.LogicalEmailID, &out.IdentityState, &conflicts)
	if err != nil {
		return Detail{}, err
	}
	if conflicts > 1 {
		out.IdentityState = "collision_review"
	}
	out.Revision, err = readRevision(ctx, tx, item.ID, id)
	if err != nil {
		return Detail{}, err
	}
	if out.Revision.Attachments, err = readAttachments(ctx, tx, id); err != nil {
		return Detail{}, err
	}
	if !item.Candidate {
		if out.ObservedAs, err = s.activeCopy(ctx, tx, item.ID, out.LogicalEmailID); err != nil {
			return Detail{}, err
		}
	}
	matches, err := s.replyCandidates(ctx, tx, item, id)
	if err != nil {
		return Detail{}, err
	}
	for _, match := range matches {
		out.Replies = append(out.Replies, match.Item)
	}
	out.Status, out.Reason = "available", ""
	return out, tx.Commit()
}

// activeCopy finds another Mailbox Item with evidence in the same Logical
// Email that is a current candidate. Collision and pending identities have
// their own Logical Emails, so they never qualify.
func (s *Service) activeCopy(ctx context.Context, tx *sql.Tx, itemID, logicalID string) (string, error) {
	if logicalID == "" {
		return "", nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT item_id FROM evidence_revisions WHERE logical_email_id=? AND item_id<>? ORDER BY item_id`, logicalID, itemID)
	if err != nil {
		return "", err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	for _, id := range ids {
		other, err := s.mail.ItemTx(ctx, tx, id)
		if err != nil {
			return "", err
		}
		if other.Candidate {
			return id, nil
		}
	}
	return "", nil
}

// ActiveCopyTx resolves a Mailbox Item that is no longer observed to a
// still-observed copy of the same Logical Email, for case link resolution.
func (s *Service) ActiveCopyTx(ctx context.Context, tx *sql.Tx, itemID string) (mailsync.Item, bool, error) {
	var logicalID string
	err := tx.QueryRowContext(ctx, `SELECT logical_email_id FROM evidence_revisions WHERE item_id=? ORDER BY recorded_at DESC LIMIT 1`, itemID).Scan(&logicalID)
	if errors.Is(err, sql.ErrNoRows) {
		return mailsync.Item{}, false, nil
	}
	if err != nil {
		return mailsync.Item{}, false, err
	}
	id, err := s.activeCopy(ctx, tx, itemID, logicalID)
	if err != nil || id == "" {
		return mailsync.Item{}, false, err
	}
	item, err := s.mail.ItemTx(ctx, tx, id)
	return item, err == nil, err
}

// Revision returns an audited historical revision for the given Mailbox Item.
func (s *Service) Revision(ctx context.Context, actor access.Actor, itemID, revisionID string) (*Revision, error) {
	if err := s.check(ctx, actor, "read", itemID, true); err != nil {
		return nil, err
	}
	tx, err := s.db.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := readRevision(ctx, tx, itemID, revisionID)
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

func readRevision(ctx context.Context, tx *sql.Tx, itemID, id string) (*Revision, error) {
	r := &Revision{ID: id, ItemID: itemID, InReplyTo: make([]string, 0), References: make([]string, 0)}
	var recorded string
	err := tx.QueryRowContext(ctx, `SELECT fingerprint,body_html,body_text,content_type,sanitizer_version,recorded_at,subject FROM evidence_revisions WHERE id=? AND item_id=?`, id, itemID).Scan(&r.Fingerprint, &r.BodyHTML, &r.BodyText, &r.ContentType, &r.SanitizerVersion, &recorded, &r.Subject)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, mailsync.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.RecordedAt, _ = time.Parse(time.RFC3339Nano, recorded)
	rows, err := tx.QueryContext(ctx, `SELECT header,message_id FROM evidence_reply_headers WHERE revision_id=? ORDER BY header,ordinal`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var header, id string
		if err := rows.Scan(&header, &id); err != nil {
			return nil, err
		}
		switch header {
		case "in-reply-to":
			r.InReplyTo = append(r.InReplyTo, id)
		case "references":
			r.References = append(r.References, id)
		}
	}
	return r, rows.Err()
}
