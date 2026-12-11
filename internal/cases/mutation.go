package cases

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var factAspects = []Aspect{AspectTitle, AspectSystem, AspectPrimaryAssignee, AspectCollaborators, AspectLifecycle}

type mutation struct {
	cmd        Command
	before     Snapshot
	reviewed   *Operation
	proposal   *Proposal
	fields     Fields
	aspects    []Aspect
	priorLink  *Link
	link       *Link
	pending    *Link
	versions   VersionRefs
	refs       []EvidenceRef
	correction []Change
}

func (s *Service) plan(ctx context.Context, tx *sql.Tx, cmd Command, p *Proposal, before Snapshot, reviewed *Operation) (mutation, error) {
	m := mutation{cmd: cmd, before: before, reviewed: reviewed, proposal: p, fields: normalizedFields(cmd.Fields), refs: []EvidenceRef{}}
	if p != nil {
		if p.CaseID != cmd.CaseID && (p.CaseID != "" || cmd.Kind == KindUpdate) {
			return m, fmt.Errorf("%w: the Decision Basis has a different case target", ErrConflict)
		}
		if cmd.MailID != "" && cmd.MailID != p.MailID {
			return m, fmt.Errorf("%w: mail_id differs from the proposal evidence", ErrInvalid)
		}
		if cmd.Kind == KindCreate || (cmd.Kind == KindUpdate && cmd.Fields == (Fields{})) {
			m.fields = defaultsFromProposal(m.fields, p)
		}
		m.versions = VersionRefs{RegistryRevision: p.RegistryRevision, PromptVersion: p.PromptVersion, SchemaVersion: p.SchemaVersion,
			RulesetVersion: p.RulesetVersion, PolicyVersion: p.PolicyVersion, ActivationGeneration: p.ActivationGeneration, BasisCommitSequence: p.BasisCommitSequence}
		m.refs = append(m.refs, EvidenceRef{MailID: p.MailID, Revision: p.EvidenceRevision, CitedIDs: p.EvidenceRefs})
	} else if reviewed != nil {
		m.versions = reviewed.Versions
		m.refs = append(m.refs, reviewed.EvidenceRefs...)
	}
	if cmd.Kind == KindCreate {
		if m.fields.Title == nil {
			return m, fmt.Errorf("%w: title is required to create a case", ErrInvalid)
		}
		m.fields.Lifecycle = valueOr(m.fields.Lifecycle, LifecyclePendingConfirmation)
		m.fields.SystemID = valueOr(m.fields.SystemID, "")
		m.fields.PrimaryAssigneeID = valueOr(m.fields.PrimaryAssigneeID, "")
		if m.fields.CollaboratorIDs == nil {
			empty := []string{}
			m.fields.CollaboratorIDs = &empty
		}
	}
	m.aspects = m.fields.aspects()
	switch cmd.Kind {
	case KindCreate, KindLinkEmail, KindConfirmReply, KindRejectReply:
		m.aspects = append(m.aspects, AspectLinks)
	}
	if err := m.checkAdmissibility(); err != nil {
		return m, err
	}
	var mail Mail
	if p != nil || cmd.Kind == KindCreate || cmd.Kind == KindLinkEmail {
		mailID := cmd.MailID
		if p != nil {
			mailID = p.MailID
		}
		var err error
		mail, err = s.mail(ctx, tx, mailID)
		if err != nil && !(p != nil && errors.Is(err, ErrNotFound)) {
			return m, err
		}
	}
	registry, err := s.checkInputs(ctx, tx, &m, mail)
	if err != nil {
		return m, err
	}
	if p == nil && reviewed == nil {
		m.versions.RegistryRevision = registry.Revision
	}
	if err := m.checkFields(registry); err != nil {
		return m, err
	}
	if err := s.planLink(ctx, tx, &m, mail); err != nil {
		return m, err
	}
	if cmd.Correction {
		m.correction, err = m.correctedJudgments()
		if err != nil {
			return m, err
		}
	}
	if cmd.Kind == KindVerify {
		var duplicate int
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM case_verified_annotations WHERE review_operation_id=?)`, reviewed.ID).Scan(&duplicate)
		if err != nil {
			return m, err
		}
		if duplicate != 0 {
			return m, fmt.Errorf("%w: that operation is already verified", ErrConflict)
		}
	}
	return m, nil
}

func (m *mutation) checkAdmissibility() error {
	if m.proposal != nil && m.proposal.CaseID != "" {
		for _, aspect := range m.aspects {
			if _, ok := m.proposal.AspectVersions[aspect]; !ok {
				return fmt.Errorf("%w: Decision Basis has no snapshot for %s", ErrConflict, aspect)
			}
		}
		if err := admissible(m.cmd.Source, m.aspects, m.proposal.AspectVersions, m.before.Case); err != nil {
			return err
		}
	}
	if err := admissible(m.cmd.Source, m.aspects, m.cmd.ExpectedVersions, m.before.Case); err != nil {
		return err
	}
	if m.cmd.Source != SourceHuman {
		return fmt.Errorf("%w: M1 requires human review for all case changes", ErrAuthority)
	}
	return nil
}

func (s *Service) checkInputs(ctx context.Context, tx *sql.Tx, m *mutation, mail Mail) (Registry, error) {
	var r Registry
	if m.proposal != nil || m.fields.hasRegistryIDs() {
		if s.deps.RegistryTx == nil {
			return r, fmt.Errorf("%w: Registry lookup", ErrUnavailable)
		}
		var err error
		r, err = s.deps.RegistryTx(ctx, tx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return r, err
		}
	}
	if p := m.proposal; p != nil {
		var differences []Difference
		if mail.OutsideScope {
			inScope, outOfScope := "in_scope", "outside_scope"
			differences = append(differences, Difference{Aspect: AspectObservationScope, ExpectedID: &inScope, ActualID: &outOfScope})
		}
		if p.EvidenceRevision != mail.EvidenceRevision {
			differences = append(differences, Difference{Aspect: AspectEvidenceRevision, ExpectedID: &p.EvidenceRevision, ActualID: &mail.EvidenceRevision})
		}
		if p.RegistryRevision != r.Revision {
			differences = append(differences, Difference{Aspect: AspectRegistryRevision, Expected: p.RegistryRevision, Actual: r.Revision})
		}
		if len(differences) > 0 {
			return r, &StaleError{Differences: differences}
		}
	} else if m.fields.hasRegistryIDs() && r.Revision == 0 {
		return r, fmt.Errorf("%w: import the System Registry before assigning a system or owner", ErrUnavailable)
	}
	return r, nil
}

func (s *Service) mail(ctx context.Context, tx *sql.Tx, id string) (Mail, error) {
	if s.deps.MailTx == nil {
		return Mail{}, fmt.Errorf("%w: mail lookup", ErrUnavailable)
	}
	mail, err := s.deps.MailTx(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Mail{}, fmt.Errorf("%w: mail", ErrNotFound)
	}
	if err != nil {
		return Mail{}, err
	}
	if mail.ID != id {
		return Mail{}, fmt.Errorf("%w: inconsistent mail ID", ErrUnavailable)
	}
	return mail, nil
}

func (s *Service) planLink(ctx context.Context, tx *sql.Tx, m *mutation, mail Mail) error {
	switch m.cmd.Kind {
	case KindCreate, KindLinkEmail:
		if findLink(m.before.Links, mail.ID, LinkRoleEvidence) != nil {
			return fmt.Errorf("%w: mail is already linked to the case", ErrConflict)
		}
		m.link = &Link{Mail: mail, Role: LinkRoleEvidence, State: LinkStateConfirmed, Source: SourceHuman, Confirmed: true, EventTime: mail.EventTime}
	case KindConfirmReply, KindRejectReply:
		m.priorLink = findLink(m.before.Links, m.cmd.MailID, LinkRoleReply)
		state := LinkStateConfirmed
		if m.cmd.Kind == KindRejectReply {
			state = LinkStateRejected
		}
		if m.priorLink != nil && m.priorLink.State == state {
			return fmt.Errorf("%w: reply link is already %s", ErrConflict, state)
		}
		if m.priorLink == nil || state == LinkStateConfirmed {
			if s.deps.ReplyCandidatesTx == nil {
				return fmt.Errorf("%w: reply candidate lookup", ErrUnavailable)
			}
			candidates, err := s.replyCandidates(ctx, tx, m.before.Links)
			if err != nil {
				return err
			}
			var ok bool
			mail, ok = candidates[m.cmd.MailID]
			if !ok {
				return fmt.Errorf("%w: reply is not a current candidate for this case", ErrConflict)
			}
		} else {
			mail = m.priorLink.Mail
		}
		if m.priorLink == nil {
			pending := replySuggestion(mail)
			m.pending = &pending
		}
		m.link = &Link{Mail: mail, Role: LinkRoleReply, State: state, Source: SourceHuman, Confirmed: true, EventTime: mail.EventTime}
	}
	if m.link != nil && m.proposal == nil {
		m.refs = append(m.refs, EvidenceRef{MailID: mail.ID, Revision: mail.EvidenceRevision})
	}
	return nil
}

func findLink(links []Link, mailID, role string) *Link {
	for i := range links {
		if links[i].Mail.ID == mailID && links[i].Role == role {
			return &links[i]
		}
	}
	return nil
}

func valueOr[T any](value *T, fallback T) *T {
	if value != nil {
		return value
	}
	return &fallback
}

func defaultsFromProposal(fields Fields, p *Proposal) Fields {
	fields.Title = valueOr(fields.Title, strings.TrimSpace(p.Title))
	fields.SystemID = valueOr(fields.SystemID, p.SystemID)
	fields.PrimaryAssigneeID = valueOr(fields.PrimaryAssigneeID, p.PrimaryAssigneeID)
	return fields
}

func normalizedFields(fields Fields) Fields {
	if fields.Title != nil {
		value := strings.TrimSpace(*fields.Title)
		fields.Title = &value
	}
	if fields.CollaboratorIDs != nil {
		ids := append([]string{}, (*fields.CollaboratorIDs)...)
		slices.Sort(ids)
		fields.CollaboratorIDs = &ids
	}
	return fields
}

func (f Fields) aspects() []Aspect {
	out := make([]Aspect, 0, len(factAspects))
	for _, aspect := range factAspects {
		if f.value(aspect) != nil {
			out = append(out, aspect)
		}
	}
	return out
}

func (f Fields) value(aspect Aspect) any {
	switch aspect {
	case AspectTitle:
		if f.Title != nil {
			return *f.Title
		}
	case AspectSystem:
		if f.SystemID != nil {
			return *f.SystemID
		}
	case AspectPrimaryAssignee:
		if f.PrimaryAssigneeID != nil {
			return *f.PrimaryAssigneeID
		}
	case AspectCollaborators:
		if f.CollaboratorIDs != nil {
			return *f.CollaboratorIDs
		}
	case AspectLifecycle:
		if f.Lifecycle != nil {
			return *f.Lifecycle
		}
	}
	return nil
}

func (f Fields) hasRegistryIDs() bool {
	return (f.SystemID != nil && *f.SystemID != "") || (f.PrimaryAssigneeID != nil && *f.PrimaryAssigneeID != "") ||
		(f.CollaboratorIDs != nil && len(*f.CollaboratorIDs) > 0)
}

func (m *mutation) checkFields(r Registry) error {
	f := m.fields
	if f.Title != nil && (*f.Title == "" || len(*f.Title) > 1000) {
		return fmt.Errorf("%w: title must contain 1 to 1000 bytes", ErrInvalid)
	}
	if f.SystemID != nil && *f.SystemID != "" && !slices.Contains(r.SystemIDs, *f.SystemID) {
		return fmt.Errorf("%w: unknown Registry system", ErrInvalid)
	}
	var primary string
	var collaborators []string
	var lifecycle string
	if c := m.before.Case; c != nil {
		primary, collaborators, lifecycle = c.PrimaryAssigneeID.Value, c.CollaboratorIDs.Value, c.Lifecycle.Value
	}
	if f.PrimaryAssigneeID != nil {
		primary = *f.PrimaryAssigneeID
		if primary != "" && !slices.Contains(r.OwnerIDs, primary) {
			return fmt.Errorf("%w: unknown Registry primary assignee", ErrInvalid)
		}
	}
	if f.CollaboratorIDs != nil {
		collaborators = *f.CollaboratorIDs
		for i, owner := range collaborators {
			if owner == "" || !slices.Contains(r.OwnerIDs, owner) || (i > 0 && owner == collaborators[i-1]) {
				return fmt.Errorf("%w: collaborators must be distinct Registry owners", ErrInvalid)
			}
		}
	}
	if primary != "" && slices.Contains(collaborators, primary) {
		return fmt.Errorf("%w: the primary assignee cannot also be a collaborator", ErrInvalid)
	}
	if f.Lifecycle != nil && !validTransition(lifecycle, *f.Lifecycle) {
		return fmt.Errorf("%w: unsupported lifecycle transition %q to %q", ErrInvalid, lifecycle, *f.Lifecycle)
	}
	return nil
}

func validTransition(from, to string) bool {
	switch from {
	case "":
		return to == LifecyclePendingConfirmation || to == LifecyclePending
	case LifecyclePendingConfirmation, LifecyclePending, LifecycleInProgress, LifecycleResolvedPendingClosure:
		return to == from || to == LifecyclePending || to == LifecycleInProgress || to == LifecycleResolvedPendingClosure || to == LifecycleClosed
	case LifecycleClosed:
		return to == LifecycleClosed || to == LifecyclePending
	}
	return false
}

func (m *mutation) correctedJudgments() ([]Change, error) {
	var changes []Change
	var baseline Fields
	if m.proposal != nil {
		baseline = defaultsFromProposal(Fields{}, m.proposal)
	} else if c := m.reviewed.After.Case; c != nil {
		baseline = Fields{Title: &c.Title.Value, SystemID: &c.SystemID.Value, PrimaryAssigneeID: &c.PrimaryAssigneeID.Value, CollaboratorIDs: &c.CollaboratorIDs.Value}
	}
	for _, aspect := range []Aspect{AspectTitle, AspectSystem, AspectPrimaryAssignee, AspectCollaborators} {
		old, next := baseline.value(aspect), m.fields.value(aspect)
		if old == nil || next == nil {
			continue
		}
		change, err := newChange(aspect, old, next)
		if err != nil {
			return nil, err
		}
		if string(change.Before) != string(change.After) {
			changes = append(changes, change)
		}
	}
	if m.link != nil && m.priorLink != nil {
		change, err := newChange(AspectLinks, m.priorLink, m.link)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change)
	}
	if len(changes) == 0 {
		return nil, fmt.Errorf("%w: correction must change a judgment recorded in the review", ErrInvalid)
	}
	return changes, nil
}

func newChange(aspect Aspect, before, after any) (Change, error) {
	documents, err := encode(before, after)
	if err != nil {
		return Change{}, err
	}
	return Change{Aspect: aspect, Before: documents[0], After: documents[1]}, nil
}

func (m *mutation) apply(actor string, seq int64, now time.Time) (Operation, []Change, *Correction, *Annotation, error) {
	c := Case{ID: fmt.Sprintf("case-%d", seq), CreatedAt: now}
	if m.before.Case != nil {
		c = *m.before.Case
	}
	c.UpdatedAt, c.CommitSequence = now, seq
	answers := Snapshot{Case: &c, Links: append([]Link{}, m.before.Links...)}
	op := Operation{CaseID: c.ID, ActorID: actor, Source: m.cmd.Source, Kind: m.cmd.Kind, Reason: m.cmd.Reason,
		ReviewOperationID: m.cmd.ReviewOperationID, Before: m.before, After: answers, Versions: m.versions, EvidenceRefs: m.refs,
		EventTime: m.cmd.EventTime, RecordedAt: now, CommitSequence: seq}
	if op.EventTime.IsZero() {
		op.EventTime = now
	}
	if p := m.proposal; p != nil {
		op.BasisID, op.ProposalID = p.BasisID, p.ID
	} else if review := m.reviewed; review != nil {
		op.BasisID, op.ProposalID = review.BasisID, review.ProposalID
	}
	var changes []Change
	for _, aspect := range m.fields.aspects() {
		old, next := applyAspect(&c, aspect, m.fields, m.factSource(aspect), seq)
		change, err := newChange(aspect, old, next)
		if err != nil {
			return Operation{}, nil, nil, nil, err
		}
		changes = append(changes, change)
	}
	if m.link != nil {
		m.link.RecordedAt, m.link.OperationID, m.link.CommitSequence = now, seq, seq
		c.LinkVersion = seq
		if m.link.EventTime.IsZero() {
			m.link.EventTime = op.EventTime
		}
		previous := m.priorLink
		if m.pending != nil {
			m.pending.RecordedAt, m.pending.OperationID, m.pending.CommitSequence = now, seq, seq
			previous = m.pending
		}
		change, err := newChange(AspectLinks, previous, m.link)
		if err != nil {
			return Operation{}, nil, nil, nil, err
		}
		changes = append(changes, change)
		if target := findLink(op.After.Links, m.link.Mail.ID, m.link.Role); target != nil {
			*target = *m.link
		} else {
			op.After.Links = append(op.After.Links, *m.link)
		}
	}
	var correction *Correction
	if m.cmd.Correction {
		correction = &Correction{ReviewOperationID: op.ReviewOperationID, BasisID: op.BasisID, Changes: m.correction}
	}
	var annotation *Annotation
	if m.cmd.Verify || m.cmd.Kind == KindVerify {
		annotation = &Annotation{BasisID: op.BasisID, EvidenceRefs: op.EvidenceRefs, Answer: op.After}
		if m.cmd.Kind == KindVerify {
			annotation.ReviewOperationID, annotation.Answer = m.reviewed.ID, m.reviewed.After
		}
		change, err := newChange("verified_annotation", nil, annotation.Answer)
		if err != nil {
			return Operation{}, nil, nil, nil, err
		}
		changes = append(changes, change)
	}
	return op, changes, correction, annotation, nil
}

// factSource attributes a committed fact to the AI proposal when the human
// accepted the proposed value unchanged, and to the human otherwise. M1 only
// admits human commands, so every committed fact is confirmed either way.
func (m *mutation) factSource(aspect Aspect) Source {
	if m.proposal == nil {
		return m.cmd.Source
	}
	proposed, next := defaultsFromProposal(Fields{}, m.proposal).value(aspect), m.fields.value(aspect)
	if proposed == nil || next == nil {
		return m.cmd.Source
	}
	documents, err := encode(proposed, next)
	if err != nil || string(documents[0]) != string(documents[1]) {
		return m.cmd.Source
	}
	return SourceAI
}

func applyAspect(c *Case, aspect Aspect, f Fields, source Source, seq int64) (any, any) {
	switch aspect {
	case AspectTitle:
		return setFact(&c.Title, *f.Title, source, seq)
	case AspectSystem:
		return setFact(&c.SystemID, *f.SystemID, source, seq)
	case AspectPrimaryAssignee:
		return setFact(&c.PrimaryAssigneeID, *f.PrimaryAssigneeID, source, seq)
	case AspectCollaborators:
		return setFact(&c.CollaboratorIDs, *f.CollaboratorIDs, source, seq)
	case AspectLifecycle:
		return setFact(&c.Lifecycle, *f.Lifecycle, source, seq)
	}
	return nil, nil
}

func setFact[T any](fact *Fact[T], value T, source Source, seq int64) (before any, after Fact[T]) {
	if fact.Version > 0 {
		before = *fact
	}
	*fact = Fact[T]{Value: value, Source: source, Confirmed: true, Version: seq}
	return before, *fact
}
