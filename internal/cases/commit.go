package cases

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/store"
)

const scope = "mailbox"

// Commit checks authorization before opening the writer, so denied access can
// persist an independent audit record. It checks the same scope in the writer.
func (s *Service) Commit(ctx context.Context, actor access.Actor, cmd Command) (Receipt, error) {
	resource := access.Resource{ID: first(cmd.CaseID, cmd.ProposalID, cmd.MailID, "cases"), Scope: scope}
	if err := access.Check(ctx, s.db, actor, "review", resource, false); err != nil {
		return Receipt{}, err
	}
	cmd.Reason = strings.TrimSpace(cmd.Reason)
	cmd.EventTime = cmd.EventTime.UTC()
	if cmd.Source == "" {
		cmd.Source = SourceHuman
	}
	if err := validateCommand(cmd); err != nil {
		return Receipt{}, err
	}
	request := cmd
	request.IdempotencyKey = ""
	encoded, err := json.Marshal(request)
	if err != nil {
		return Receipt{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	sum := sha256.Sum256(encoded)
	hash := hex.EncodeToString(sum[:])
	var receipt Receipt
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		if !access.Allowed(actor, "review", resource) {
			return access.ErrDenied
		}
		var found bool
		receipt, found, err = replayCommand(ctx, tx, actor.ID, cmd.IdempotencyKey, hash)
		if err != nil || found {
			return err
		}
		var p *Proposal
		if cmd.ProposalID != "" {
			p, err = s.proposal(ctx, tx, cmd.ProposalID)
			if err != nil {
				return err
			}
			receipt, found, err = replayProposal(ctx, tx, actor.ID, cmd.IdempotencyKey, hash, p)
			if err != nil || found {
				return err
			}
		}
		receipt, err = s.commitTx(ctx, tx, actor.ID, cmd, p, hash)
		return err
	})
	if err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}

func validateCommand(cmd Command) error {
	if !validID(cmd.IdempotencyKey) || cmd.Reason == "" || len(cmd.Reason) > 4000 {
		return fmt.Errorf("%w: idempotency_key and reason are required", ErrInvalid)
	}
	if cmd.Source != SourceHuman && cmd.Source != SourceAI && cmd.Source != SourceRule {
		return fmt.Errorf("%w: unknown source", ErrInvalid)
	}
	for _, id := range []string{cmd.CaseID, cmd.MailID, cmd.ProposalID} {
		if id != "" && !validID(id) {
			return fmt.Errorf("%w: malformed resource ID", ErrInvalid)
		}
	}
	if cmd.Kind == KindCreate {
		if cmd.CaseID != "" || (cmd.MailID == "" && cmd.ProposalID == "") || len(cmd.ExpectedVersions) != 0 || cmd.ReviewOperationID != 0 {
			return fmt.Errorf("%w: create requires mail_id or proposal_id and no existing case", ErrInvalid)
		}
	} else if cmd.CaseID == "" {
		return fmt.Errorf("%w: case_id is required", ErrInvalid)
	}
	if cmd.ReviewOperationID < 0 || (cmd.ReviewOperationID > 0 && cmd.Kind != KindVerify && !cmd.Correction && !cmd.Verify) {
		return fmt.Errorf("%w: invalid review_operation_id", ErrInvalid)
	}
	if cmd.ReviewOperationID != 0 && cmd.ProposalID != "" {
		return fmt.Errorf("%w: select a proposal or an earlier review operation", ErrInvalid)
	}
	if (cmd.Correction || cmd.Verify) && cmd.ProposalID == "" && cmd.ReviewOperationID == 0 {
		return fmt.Errorf("%w: a proposal or review operation is required to correct or verify a judgment", ErrInvalid)
	}
	for aspect, version := range cmd.ExpectedVersions {
		switch aspect {
		case AspectTitle, AspectSystem, AspectPrimaryAssignee, AspectCollaborators, AspectLifecycle, AspectLinks:
			if version >= 0 {
				continue
			}
		}
		return fmt.Errorf("%w: invalid expected version for %q", ErrInvalid, aspect)
	}
	switch cmd.Kind {
	case KindCreate:
		return nil
	case KindUpdate:
		if cmd.MailID == "" && (cmd.Fields != (Fields{}) || cmd.ProposalID != "") {
			return nil
		}
	case KindLinkEmail:
		if (cmd.MailID != "" || cmd.ProposalID != "") && cmd.Fields == (Fields{}) {
			return nil
		}
	case KindConfirmReply, KindRejectReply:
		if cmd.MailID != "" && cmd.ProposalID == "" && cmd.Fields == (Fields{}) {
			return nil
		}
	case KindVerify:
		if cmd.ReviewOperationID > 0 && !cmd.Correction && cmd.MailID == "" && cmd.Fields == (Fields{}) && len(cmd.ExpectedVersions) == 0 {
			return nil
		}
	}
	return fmt.Errorf("%w: inconsistent fields for %q", ErrInvalid, cmd.Kind)
}

func (s *Service) proposal(ctx context.Context, tx *sql.Tx, id string) (*Proposal, error) {
	if s.deps.ProposalTx == nil {
		return nil, fmt.Errorf("%w: proposal lookup", ErrUnavailable)
	}
	p, err := s.deps.ProposalTx(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: proposal", ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if p.ID != id || !validID(p.BasisID) || !validID(p.MailID) || p.IssueIndex < 0 || p.EvidenceRevision == "" || p.RegistryRevision <= 0 || len(p.EvidenceRefs) == 0 {
		return nil, fmt.Errorf("%w: proposal has no usable Decision Basis or evidence", ErrConflict)
	}
	return &p, nil
}

func replayCommand(ctx context.Context, tx *sql.Tx, actorID, key, hash string) (Receipt, bool, error) {
	var r Receipt
	var storedHash string
	err := tx.QueryRowContext(ctx, `SELECT o.case_id,o.id,o.commit_sequence,k.request_hash FROM case_command_keys k
		JOIN case_operations o ON o.id=k.operation_id WHERE k.actor_id=? AND k.idempotency_key=?`, actorID, key).
		Scan(&r.CaseID, &r.OperationID, &r.CommitSequence, &storedHash)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, err
	}
	if hash != storedHash {
		return Receipt{}, true, ErrIdempotency
	}
	r.Replay = true
	return r, true, nil
}

func replayProposal(ctx context.Context, tx *sql.Tx, actorID, key, hash string, p *Proposal) (Receipt, bool, error) {
	var r Receipt
	var storedHash string
	err := tx.QueryRowContext(ctx, `SELECT o.case_id,o.id,o.commit_sequence,a.request_hash FROM case_proposal_applications a
		JOIN case_operations o ON o.id=a.operation_id WHERE a.decision_basis_id=? AND a.issue_index=?`, p.BasisID, p.IssueIndex).
		Scan(&r.CaseID, &r.OperationID, &r.CommitSequence, &storedHash)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, err
	}
	if hash != storedHash {
		return Receipt{}, true, fmt.Errorf("%w: this Decision Basis issue already has a reviewed operation", ErrConflict)
	}
	if err := rememberKey(ctx, tx, actorID, key, hash, r.OperationID); err != nil {
		return Receipt{}, true, err
	}
	r.Replay = true
	return r, true, nil
}

func rememberKey(ctx context.Context, tx *sql.Tx, actorID, key, hash string, operationID int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO case_command_keys(actor_id,idempotency_key,request_hash,operation_id) VALUES(?,?,?,?)`, actorID, key, hash, operationID)
	return err
}

func (s *Service) commitTx(ctx context.Context, tx *sql.Tx, actorID string, cmd Command, p *Proposal, hash string) (Receipt, error) {
	before := Snapshot{Links: []Link{}}
	if cmd.Kind != KindCreate {
		c, err := readCase(ctx, tx, cmd.CaseID)
		if err != nil {
			return Receipt{}, err
		}
		before.Case = &c
		before.Links, err = currentLinks(ctx, tx, c.ID)
		if err != nil {
			return Receipt{}, err
		}
	}
	var reviewed *Operation
	if cmd.ReviewOperationID != 0 {
		op, err := loadReviewed(ctx, tx, cmd.CaseID, cmd.ReviewOperationID)
		if err != nil {
			return Receipt{}, err
		}
		reviewed = &op
	}
	plan, err := s.plan(ctx, tx, cmd, p, before, reviewed)
	if err != nil {
		return Receipt{}, err
	}
	sequence, err := store.NextCommit(ctx, tx)
	if err != nil {
		return Receipt{}, err
	}
	now := time.Now().UTC()
	op, changes, correction, annotation, err := plan.apply(actorID, sequence, now)
	if err != nil {
		return Receipt{}, err
	}
	id, err := persist(ctx, tx, op, cmd.IdempotencyKey, hash, changes, plan.pending, plan.link, correction, annotation)
	if err != nil {
		return Receipt{}, err
	}
	if p != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO case_proposal_applications(decision_basis_id,issue_index,operation_id,request_hash) VALUES(?,?,?,?)`, p.BasisID, p.IssueIndex, id, hash); err != nil {
			return Receipt{}, err
		}
	}
	return Receipt{CaseID: op.CaseID, OperationID: id, CommitSequence: sequence}, nil
}

func first(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func validID(id string) bool { return id != "" && len(id) <= 1024 && strings.TrimSpace(id) == id }
