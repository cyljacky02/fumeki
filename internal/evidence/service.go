package evidence

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/store"
)

var ErrStale = errors.New("evidence input is stale")

type Input struct {
	ItemID      string `json:"item_id"`
	Fingerprint string `json:"fingerprint"`
}

type Detail struct {
	Item           mailsync.Item `json:"item"`
	LogicalEmailID string        `json:"logical_email_id"`
	IdentityState  string        `json:"identity_state"`
	Status         string        `json:"status"`
	Reason         string        `json:"reason"`
	Revision       *Revision     `json:"revision"`
	// ObservedAs names another Mailbox Item of the same Logical Email that
	// is still observed when this one is not (for example a Classic Outlook
	// move recorded as a new item): case links resolve through it.
	ObservedAs string          `json:"observed_as,omitempty"`
	Replies    []mailsync.Item `json:"replies"`
}

type Revision struct {
	ID               string       `json:"id"`
	ItemID           string       `json:"item_id"`
	Fingerprint      string       `json:"fingerprint"`
	BodyHTML         string       `json:"body_html"`
	BodyText         string       `json:"body_text"`
	Subject          *string      `json:"subject"`
	InReplyTo        []string     `json:"in_reply_to"`
	References       []string     `json:"references"`
	ContentType      string       `json:"content_type"`
	SanitizerVersion string       `json:"sanitizer_version"`
	RecordedAt       time.Time    `json:"recorded_at"`
	Attachments      []Attachment `json:"attachments"`
}

type Service struct {
	db   *store.DB
	mail *mailsync.Service
}

func New(db *store.DB, mail *mailsync.Service) *Service { return &Service{db: db, mail: mail} }

func (s *Service) check(ctx context.Context, actor access.Actor, action access.Action, id string, sensitive bool) error {
	return access.Check(ctx, s.db, actor, action, access.Resource{ID: id, Scope: "mailbox"}, sensitive)
}

func (s *Service) Detail(ctx context.Context, actor access.Actor, itemID string) (Detail, error) {
	if err := s.check(ctx, actor, "read", itemID, true); err != nil {
		return Detail{}, err
	}
	return s.detail(ctx, itemID)
}

func (s *Service) Fetch(ctx context.Context, actor access.Actor, itemID string) (Detail, error) {
	if err := s.check(ctx, actor, "read", itemID, true); err != nil {
		return Detail{}, err
	}
	item, err := s.mail.Item(ctx, actor, itemID)
	if err != nil {
		return Detail{}, err
	}
	return s.process(ctx, actor, "read", Input{ItemID: item.ID, Fingerprint: item.Fingerprint})
}

func (s *Service) Process(ctx context.Context, actor access.Actor, in Input) (Detail, error) {
	if err := s.check(ctx, actor, "work", in.ItemID, true); err != nil {
		return Detail{}, err
	}
	return s.process(ctx, actor, "work", in)
}

func (s *Service) process(ctx context.Context, actor access.Actor, action access.Action, in Input) (Detail, error) {
	item, err := s.mail.Item(ctx, actor, in.ItemID)
	if err != nil {
		return Detail{}, err
	}
	if item.Fingerprint != in.Fingerprint {
		return Detail{}, ErrStale
	}
	if !item.Candidate {
		detail, err := s.detail(ctx, item.ID)
		if err == nil && action == "read" {
			err = mailsync.ErrOutOfScope
		}
		return detail, err
	}
	if id, err := revisionID(ctx, s.db.Read, item); err != nil {
		return Detail{}, err
	} else if id != "" {
		return s.detail(ctx, item.ID)
	}
	body, err := s.mail.FetchBody(ctx, actor, item.ID, item.Fingerprint, action)
	if err != nil {
		if errors.Is(err, mailsync.ErrStaleItem) {
			err = ErrStale
		}
		return s.failed(ctx, item, err)
	}
	html, text, err := sanitize(body.ContentType, body.Content)
	if err != nil {
		return s.failed(ctx, item, err)
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := s.mail.ItemTx(ctx, tx, item.ID)
		if err != nil {
			return err
		}
		if current.Fingerprint != item.Fingerprint {
			return ErrStale
		}
		if !current.Candidate {
			return mailsync.ErrOutOfScope
		}
		if id, err := revisionID(ctx, tx, current); err != nil || id != "" {
			return err
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		logicalID, err := identify(ctx, tx, s.mail.ItemTx, item, text, now)
		if err != nil {
			return err
		}
		id := newID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_revisions(id,item_id,logical_email_id,fingerprint,body_html,body_text,content_type,sanitizer_version,recorded_at,subject) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, item.ID, logicalID, item.Fingerprint, html, text, body.ContentType, SanitizerVersion, now, item.Subject); err != nil {
			return err
		}
		if err := recordHeaders(ctx, tx, id, body.Headers); err != nil {
			return err
		}
		if err := recordAttachments(ctx, tx, id, body.Attachments); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM evidence_pending WHERE item_id=? AND fingerprint=?`, item.ID, item.Fingerprint)
		return err
	})
	if err != nil {
		return Detail{}, err
	}
	result, err := s.detail(ctx, item.ID)
	if err == nil && (result.Revision == nil || result.Revision.Fingerprint != in.Fingerprint) {
		return result, ErrStale
	}
	return result, err
}

func (s *Service) failed(ctx context.Context, item mailsync.Item, cause error) (Detail, error) {
	reason := "body_unavailable"
	var failure *mailsync.Failure
	switch {
	case errors.As(cause, &failure):
		reason = string(failure.Kind)
	case errors.Is(cause, ErrStale):
		reason = "source_changed"
	case errors.Is(cause, errBodyFormat):
		reason = "body_unparseable"
	case errors.Is(cause, mailsync.ErrMailboxChanged):
		reason = "mailbox_changed"
	case errors.Is(cause, mailsync.ErrOutOfScope):
		return Detail{}, cause
	case ctx.Err() != nil || errors.Is(cause, access.ErrDenied):
		return Detail{}, cause
	}
	if err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if id, err := revisionID(ctx, tx, item); err != nil || id != "" {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO evidence_pending(item_id,fingerprint,reason,recorded_at) VALUES(?,?,?,?) ON CONFLICT(item_id,fingerprint) DO UPDATE SET reason=excluded.reason,recorded_at=excluded.recorded_at`, item.ID, item.Fingerprint, reason, time.Now().UTC().Format(time.RFC3339Nano))
		return err
	}); err != nil {
		return Detail{}, err
	}
	result, err := s.detail(ctx, item.ID)
	if err != nil {
		return Detail{}, err
	}
	if result.Revision != nil && result.Revision.Fingerprint == item.Fingerprint {
		return result, nil
	}
	return result, cause
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("system entropy unavailable")
	}
	return hex.EncodeToString(b[:])
}
