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

// ReplyCandidatesTx returns observations backed by literal reply headers in
// the same mailbox. The caller authorizes and commits any proposed case link.
func (s *Service) ReplyCandidatesTx(ctx context.Context, tx *sql.Tx, itemID string) ([]mailsync.Item, error) {
	item, revision, err := s.MailFactsTx(ctx, tx, itemID)
	if err != nil {
		return nil, err
	}
	return s.replyCandidates(ctx, tx, item, revision)
}

func (s *Service) replyCandidates(ctx context.Context, tx *sql.Tx, item mailsync.Item, revision string) ([]mailsync.Item, error) {
	out := make([]mailsync.Item, 0)
	if revision == "" {
		return out, nil
	}
	messageID := canonicalMessageID(item.InternetMessageID)
	if messageID == "" {
		return out, nil
	}
	var logicalID string
	err := tx.QueryRowContext(ctx, `SELECT l.id FROM evidence_revisions r JOIN logical_emails l ON l.id=r.logical_email_id WHERE r.id=? AND l.identity_state='observed'
		AND (SELECT count(*) FROM logical_emails WHERE tenant_id=l.tenant_id AND mailbox_id=l.mailbox_id AND message_id=l.message_id)=1`, revision).Scan(&logicalID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT min(m.id) AS reply_id FROM evidence_reply_headers h
		JOIN evidence_revisions r ON r.id=h.revision_id JOIN mailbox_items m ON m.id=r.item_id AND m.fingerprint=r.fingerprint
		WHERE m.tenant_id=? AND m.mailbox_id=? AND h.message_id=? AND m.id<>? AND r.logical_email_id<>?
		GROUP BY r.logical_email_id ORDER BY max(max(m.sent_at,m.received_at)) DESC,reply_id LIMIT 100`, item.Mailbox.TenantID, item.Mailbox.ID, messageID, item.ID, logicalID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		reply, err := s.mail.ItemTx(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, reply)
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
		out.IdentityState = "collision"
	}
	out.Revision, err = readRevision(ctx, tx, item.ID, id)
	if err != nil {
		return Detail{}, err
	}
	out.Replies, err = s.replyCandidates(ctx, tx, item, id)
	if err != nil {
		return Detail{}, err
	}
	out.Status, out.Reason = "available", ""
	return out, tx.Commit()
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
	err := tx.QueryRowContext(ctx, `SELECT fingerprint,body_html,body_text,content_type,sanitizer_version,recorded_at FROM evidence_revisions WHERE id=? AND item_id=?`, id, itemID).Scan(&r.Fingerprint, &r.BodyHTML, &r.BodyText, &r.ContentType, &r.SanitizerVersion, &recorded)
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
