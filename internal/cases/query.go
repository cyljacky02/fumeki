package cases

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/cyljacky02/fumeki/internal/access"
)

func (s *Service) List(ctx context.Context, actor access.Actor) ([]Case, error) {
	if err := access.Check(ctx, s.db, actor, "read", access.Resource{ID: "cases", Scope: scope}, false); err != nil {
		return nil, err
	}
	return readDocuments[Case](ctx, s.db.Read, `SELECT projection_json FROM mail_cases ORDER BY commit_sequence DESC`)
}

func (s *Service) Detail(ctx context.Context, actor access.Actor, caseID string) (Detail, error) {
	if err := access.Check(ctx, s.db, actor, "read", access.Resource{ID: caseID, Scope: scope}, true); err != nil {
		return Detail{}, err
	}
	if !validID(caseID) {
		return Detail{}, fmt.Errorf("%w: case ID is required", ErrInvalid)
	}
	tx, err := s.db.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Detail{}, err
	}
	defer tx.Rollback()
	d, err := s.detailTx(ctx, tx, caseID)
	if err != nil {
		return Detail{}, err
	}
	if err := tx.Commit(); err != nil {
		return Detail{}, err
	}
	return d, nil
}

func (s *Service) detailTx(ctx context.Context, tx *sql.Tx, caseID string) (Detail, error) {
	c, err := readCase(ctx, tx, caseID)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Case: c, ObservedReplies: []Link{}}
	if d.Links, err = currentLinks(ctx, tx, caseID); err != nil {
		return Detail{}, err
	}
	candidates, err := s.replyCandidates(ctx, tx, d.Links)
	if err != nil {
		return Detail{}, err
	}
	for _, link := range d.Links {
		if link.Role != LinkRoleReply {
			continue
		}
		delete(candidates, link.Mail.ID)
		if link.State == LinkStateConfirmed {
			d.ObservedReplies = append(d.ObservedReplies, link)
		}
	}
	pending := make([]Link, 0, len(candidates))
	for _, match := range candidates {
		pending = append(pending, replySuggestion(match))
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].EventTime.Equal(pending[j].EventTime) {
			return pending[i].Mail.ID < pending[j].Mail.ID
		}
		return pending[i].EventTime.Before(pending[j].EventTime)
	})
	d.Links = append(d.Links, pending...)
	if d.LinkHistory, err = readDocuments[Link](ctx, tx, `SELECT details_json FROM case_email_link_history WHERE case_id=? ORDER BY id`, caseID); err != nil {
		return Detail{}, err
	}
	if d.Operations, err = readDocuments[Operation](ctx, tx, `SELECT details_json FROM case_operations WHERE case_id=? ORDER BY id`, caseID); err != nil {
		return Detail{}, err
	}
	if d.Events, err = readDocuments[Event](ctx, tx, `SELECT details_json FROM case_events WHERE case_id=? ORDER BY id`, caseID); err != nil {
		return Detail{}, err
	}
	if d.Corrections, err = readDocuments[Correction](ctx, tx, `SELECT details_json FROM case_human_corrections WHERE case_id=? ORDER BY operation_id`, caseID); err != nil {
		return Detail{}, err
	}
	d.Annotations, err = readDocuments[Annotation](ctx, tx, `SELECT details_json FROM case_verified_annotations WHERE case_id=? ORDER BY operation_id`, caseID)
	return d, err
}

func readCase(ctx context.Context, tx *sql.Tx, id string) (Case, error) {
	c, err := readDocument[Case](tx.QueryRowContext(ctx, `SELECT projection_json FROM mail_cases WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Case{}, fmt.Errorf("%w: case", ErrNotFound)
	}
	return c, err
}

func loadReviewed(ctx context.Context, tx *sql.Tx, caseID string, operationID int64) (Operation, error) {
	op, err := readDocument[Operation](tx.QueryRowContext(ctx, `SELECT details_json FROM case_operations WHERE id=? AND case_id=?`, operationID, caseID))
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, fmt.Errorf("%w: review operation", ErrNotFound)
	}
	if err != nil {
		return Operation{}, err
	}
	if op.BasisID == "" || op.Kind == KindVerify {
		return Operation{}, fmt.Errorf("%w: review operation requires a Decision Basis", ErrInvalid)
	}
	return op, nil
}

func currentLinks(ctx context.Context, tx *sql.Tx, caseID string) ([]Link, error) {
	return readDocuments[Link](ctx, tx, `SELECT h.details_json FROM case_email_links c JOIN case_email_link_history h
		ON h.case_id=c.case_id AND h.id=c.history_id WHERE c.case_id=? ORDER BY h.id`, caseID)
}

func (s *Service) replyCandidates(ctx context.Context, tx *sql.Tx, links []Link) (map[string]Mail, error) {
	matches := make(map[string]Mail)
	if s.deps.ReplyCandidatesTx == nil {
		return matches, nil
	}
	evidence := make(map[string]bool)
	for _, link := range links {
		if link.Role == LinkRoleEvidence {
			evidence[link.Mail.ID] = true
		}
	}
	for _, link := range links {
		if link.Role != LinkRoleEvidence {
			continue
		}
		candidates, err := s.deps.ReplyCandidatesTx(ctx, tx, link.Mail.ID)
		if err != nil {
			return nil, err
		}
		for _, candidate := range candidates {
			if validID(candidate.ID) && !evidence[candidate.ID] {
				matches[candidate.ID] = candidate
			}
		}
	}
	return matches, nil
}

func replySuggestion(mail Mail) Link {
	return Link{Mail: mail, Role: LinkRoleReply, State: LinkStatePending, Source: SourceRule, EventTime: mail.EventTime}
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type scanner interface{ Scan(...any) error }

func readDocument[T any](row scanner) (T, error) {
	var item T
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		return item, err
	}
	err := json.Unmarshal(raw, &item)
	return item, err
}

func readDocuments[T any](ctx context.Context, q queryer, stmt string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]T, 0)
	for rows.Next() {
		item, err := readDocument[T](rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
