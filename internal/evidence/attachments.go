package evidence

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/mailsync"
)

// Attachment is metadata stored with an Evidence revision. Bytes stay in the
// mailbox until an authorized on-demand read.
type Attachment struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	ContentType string     `json:"content_type"`
	SizeBytes   int64      `json:"size_bytes"`
	IsInline    bool       `json:"is_inline"`
	FetchStatus string     `json:"fetch_status"` // unfetched | fetched | too_large | failed
	FetchedAt   *time.Time `json:"fetched_at,omitempty"`
}

// AttachmentContent is one on-demand attachment read.
type AttachmentContent struct {
	Attachment
	Data []byte
}

var ErrAttachmentNotFound = errors.New("attachment not found")

func recordAttachments(ctx context.Context, tx *sql.Tx, revisionID string, attachments []mailsync.AttachmentMeta) error {
	for _, a := range attachments {
		name := a.Name
		if len(name) > 512 {
			name = name[:512]
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_attachments(id,revision_id,source_attachment_id,name,content_type,size_bytes,is_inline) VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
			newID(), revisionID, a.ID, name, a.ContentType, a.Size, a.IsInline); err != nil {
			return err
		}
	}
	return nil
}

const attachmentSelect = `SELECT a.id,a.name,a.content_type,a.size_bytes,a.is_inline,
  coalesce((SELECT outcome FROM evidence_attachment_reads WHERE attachment_id=a.id ORDER BY seq DESC LIMIT 1),'unfetched'),
  coalesce((SELECT max(recorded_at) FROM evidence_attachment_reads WHERE attachment_id=a.id AND outcome='fetched'),'')
  FROM evidence_attachments a`

func scanAttachment(row interface{ Scan(...any) error }) (Attachment, error) {
	var a Attachment
	var fetched string
	if err := row.Scan(&a.ID, &a.Name, &a.ContentType, &a.SizeBytes, &a.IsInline, &a.FetchStatus, &fetched); err != nil {
		return Attachment{}, err
	}
	if a.FetchStatus == "unfetched" && a.SizeBytes > mailsync.MaxAttachmentBytes {
		a.FetchStatus = "too_large"
	}
	if t, err := time.Parse(time.RFC3339Nano, fetched); err == nil {
		a.FetchedAt = &t
	}
	return a, nil
}

func readAttachments(ctx context.Context, tx *sql.Tx, revisionID string) ([]Attachment, error) {
	rows, err := tx.QueryContext(ctx, attachmentSelect+` WHERE a.revision_id=? ORDER BY a.rowid`, revisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Attachment, 0)
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ReadAttachment performs an authorized, audited, size-limited on-demand
// read of one attachment recorded on any Evidence revision of the item; the
// bytes always come from the source's current copy. It never
// executes or renders the content.
func (s *Service) ReadAttachment(ctx context.Context, actor access.Actor, itemID, attachmentID string) (AttachmentContent, error) {
	if err := s.check(ctx, actor, "read", itemID+"/attachments/"+attachmentID, true); err != nil {
		return AttachmentContent{}, err
	}
	var sourceID string
	row := s.db.Read.QueryRowContext(ctx, `SELECT a.id,a.name,a.content_type,a.size_bytes,a.is_inline,'unfetched','',a.source_attachment_id
		FROM evidence_attachments a JOIN evidence_revisions r ON r.id=a.revision_id WHERE a.id=? AND r.item_id=?`, attachmentID, itemID)
	var out AttachmentContent
	var status, fetched string
	err := row.Scan(&out.ID, &out.Name, &out.ContentType, &out.SizeBytes, &out.IsInline, &status, &fetched, &sourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return AttachmentContent{}, ErrAttachmentNotFound
	}
	if err != nil {
		return AttachmentContent{}, err
	}
	record := func(outcome string, size int) error {
		// Record the read even if the client disconnects mid-download.
		ctx := context.WithoutCancel(ctx)
		return s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO evidence_attachment_reads(attachment_id,actor,outcome,size_bytes,recorded_at) VALUES(?,?,?,?,?)`, attachmentID, actor.ID, outcome, size, time.Now().UTC().Format(time.RFC3339Nano))
			return err
		})
	}
	if out.SizeBytes > mailsync.MaxAttachmentBytes {
		return AttachmentContent{}, errors.Join(mailsync.ErrAttachmentTooLarge, record("too_large", 0))
	}
	data, err := s.mail.FetchAttachment(ctx, actor, itemID, sourceID, mailsync.MaxAttachmentBytes)
	if err != nil {
		outcome := "failed"
		if errors.Is(err, mailsync.ErrAttachmentTooLarge) {
			outcome = "too_large"
		}
		return AttachmentContent{}, errors.Join(err, record(outcome, 0))
	}
	out.Data = data
	out.FetchStatus = "fetched"
	return out, record("fetched", len(data))
}
