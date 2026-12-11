package cases

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

// TARGETED (#36): linking an email to an existing case adds a confirmed
// evidence link with one link_email operation; a second link of the same
// email to that case is rejected and changes nothing.
func TestTARGETEDLinkEmailToExistingCase(t *testing.T) {
	f := newStoryFixture(t)
	created := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "create", MailID: "mail-1", Fields: Fields{Title: sp("Settle order")}})
	linked := f.mustCommit(Command{Kind: KindLinkEmail, IdempotencyKey: "link", CaseID: created.CaseID, MailID: "mail-2",
		Reason: "follow-up belongs to this issue", ExpectedVersions: map[Aspect]int64{AspectLinks: created.CommitSequence}})
	if linked.CaseID != created.CaseID || linked.CommitSequence <= created.CommitSequence || linked.Replay {
		t.Fatalf("link receipt = %+v after %+v", linked, created)
	}
	d := f.detail(created.CaseID)
	link := linkFor(d.Links, "mail-2", LinkRoleEvidence)
	if link == nil || link.State != LinkStateConfirmed || link.Source != SourceHuman || !link.Confirmed || link.OperationID != linked.OperationID ||
		!link.EventTime.Equal(f.mails["mail-2"].EventTime) || link.CommitSequence != linked.CommitSequence {
		t.Fatalf("linked email = %+v in %+v", link, d.Links)
	}
	if linkFor(d.Links, "mail-1", LinkRoleEvidence) == nil || d.Case.LinkVersion != linked.CommitSequence {
		t.Fatalf("links = %+v, link version %d", d.Links, d.Case.LinkVersion)
	}
	op := findOperation(d, linked.OperationID)
	if op == nil || op.Kind != KindLinkEmail || op.Reason != "follow-up belongs to this issue" || op.ActorID != f.actor.ID ||
		len(op.Before.Links) != 1 || len(op.After.Links) != 2 {
		t.Fatalf("link operation = %+v", op)
	}
	if !slices.ContainsFunc(op.EvidenceRefs, func(r EvidenceRef) bool { return r.MailID == "mail-2" && r.Revision == "rev-2" }) {
		t.Fatalf("link operation evidence refs = %+v", op.EvidenceRefs)
	}
	if n := f.count(`SELECT count(*) FROM case_events WHERE operation_id=? AND aspect='links'`, linked.OperationID); n != 1 {
		t.Fatalf("link events = %d", n)
	}

	for _, mail := range []string{"mail-2", "mail-1"} {
		if _, err := f.commit(Command{Kind: KindLinkEmail, IdempotencyKey: "relink-" + mail, CaseID: created.CaseID, MailID: mail}); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate link of %s = %v, want ErrConflict", mail, err)
		}
	}
	if _, err := f.commit(Command{Kind: KindLinkEmail, IdempotencyKey: "link-unknown", CaseID: created.CaseID, MailID: "mail-missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("link of unknown mail = %v, want ErrNotFound", err)
	}
	if _, err := f.commit(Command{Kind: KindLinkEmail, IdempotencyKey: "link-stale", CaseID: created.CaseID, MailID: "reply-1",
		ExpectedVersions: map[Aspect]int64{AspectLinks: created.CommitSequence}}); !errors.Is(err, ErrStale) {
		t.Fatalf("link on a stale link version = %v, want ErrStale", err)
	}
	replay := f.mustCommit(Command{Kind: KindLinkEmail, IdempotencyKey: "link", CaseID: created.CaseID, MailID: "mail-2",
		Reason: "follow-up belongs to this issue", ExpectedVersions: map[Aspect]int64{AspectLinks: created.CommitSequence}})
	if !replay.Replay || replay.OperationID != linked.OperationID {
		t.Fatalf("retried link = %+v, want replay of %d", replay, linked.OperationID)
	}
	if ops, links := f.count(`SELECT count(*) FROM case_operations WHERE case_id=?`, created.CaseID),
		f.count(`SELECT count(*) FROM case_email_links WHERE case_id=?`, created.CaseID); ops != 2 || links != 2 {
		t.Fatalf("after rejected links: %d operations, %d links; want 2 and 2", ops, links)
	}
	if n := f.count(`SELECT count(*) FROM case_operations WHERE kind='link_email'`); n != 1 {
		t.Fatalf("link_email operations = %d, want 1", n)
	}
}

// TARGETED (#41): a Verified Annotation exists only when the operator asks
// for it, at create or later on a prior review operation, and at most once
// per review operation.
func TestTARGETEDVerifiedAnnotationIsExplicitAndUnique(t *testing.T) {
	f := newStoryFixture(t)
	pA := f.propose("basis-1", 0, "Refund request", "billing", "owner-a")
	pB := f.propose("basis-1", 1, "Login fails", "portal", "owner-b")

	a := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "create-a", ProposalID: pA, Verify: true})
	da := f.detail(a.CaseID)
	if len(da.Annotations) != 1 {
		t.Fatalf("annotations after verified create = %+v", da.Annotations)
	}
	ann := da.Annotations[0]
	if ann.OperationID != a.OperationID || ann.ReviewOperationID != a.OperationID || ann.BasisID != "basis-1" || ann.Answer.Case == nil ||
		ann.Answer.Case.SystemID.Value != "billing" || len(ann.EvidenceRefs) != 1 || ann.EvidenceRefs[0].Revision != "rev-1" {
		t.Fatalf("create annotation = %+v", ann)
	}

	b := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "create-b", ProposalID: pB})
	if db := f.detail(b.CaseID); len(db.Annotations) != 0 {
		t.Fatalf("ordinary create wrote annotations %+v", db.Annotations)
	}
	if n := f.count(`SELECT count(*) FROM case_verified_annotations WHERE case_id=?`, b.CaseID); n != 0 {
		t.Fatalf("ordinary create wrote %d annotation rows", n)
	}

	v := f.mustCommit(Command{Kind: KindVerify, IdempotencyKey: "verify-b", CaseID: b.CaseID, ReviewOperationID: b.OperationID, Reason: "reviewed answer is right"})
	db := f.detail(b.CaseID)
	if len(db.Annotations) != 1 {
		t.Fatalf("annotations after verify = %+v", db.Annotations)
	}
	ann = db.Annotations[0]
	if ann.OperationID != v.OperationID || ann.ReviewOperationID != b.OperationID || ann.BasisID != "basis-1" || ann.Answer.Case == nil ||
		ann.Answer.Case.Title.Value != "Login fails" || ann.Answer.Case.PrimaryAssigneeID.Value != "owner-b" {
		t.Fatalf("verify annotation = %+v", ann)
	}
	if op := findOperation(db, v.OperationID); op == nil || op.Kind != KindVerify || op.ReviewOperationID != b.OperationID || op.BasisID != "basis-1" {
		t.Fatalf("verify operation = %+v", op)
	}
	if db.Case.Title.Version != b.CommitSequence || db.Case.SystemID.Version != b.CommitSequence {
		t.Fatalf("verify changed case facts: %+v", db.Case)
	}

	for name, cmd := range map[string]Command{
		"verify twice":             {Kind: KindVerify, IdempotencyKey: "verify-b-again", CaseID: b.CaseID, ReviewOperationID: b.OperationID},
		"verify a verified create": {Kind: KindVerify, IdempotencyKey: "verify-a", CaseID: a.CaseID, ReviewOperationID: a.OperationID},
	} {
		if _, err := f.commit(cmd); !errors.Is(err, ErrConflict) {
			t.Errorf("%s = %v, want ErrConflict", name, err)
		}
	}
	if _, err := f.commit(Command{Kind: KindVerify, IdempotencyKey: "verify-verify", CaseID: b.CaseID, ReviewOperationID: v.OperationID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("verify of a verify operation = %v, want ErrInvalid", err)
	}
	manual := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "manual", MailID: "mail-2", Fields: Fields{Title: sp("Manual")}})
	if _, err := f.commit(Command{Kind: KindVerify, IdempotencyKey: "verify-manual", CaseID: manual.CaseID, ReviewOperationID: manual.OperationID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("verify of an operation without a Decision Basis = %v, want ErrInvalid", err)
	}
	if n := f.count(`SELECT count(*) FROM case_verified_annotations`); n != 2 {
		t.Fatalf("annotation rows = %d, want 2", n)
	}
	if n := f.count(`SELECT count(*) FROM (SELECT review_operation_id FROM case_verified_annotations GROUP BY review_operation_id HAVING count(*)>1)`); n != 0 {
		t.Fatalf("%d review operations have more than one annotation", n)
	}
}

// TARGETED (#40): a Human Correction records only the judgment the operator
// changed and only when the operator marks the change as a correction.
func TestTARGETEDHumanCorrectionIsDistinctFromBusinessChange(t *testing.T) {
	f := newStoryFixture(t)
	pA := f.propose("basis-1", 0, "Refund request", "billing", "owner-a")
	pB := f.propose("basis-2", 0, "Refund request", "billing", "owner-b")
	pC := f.propose("basis-3", 0, "Refund request", "billing", "owner-a")

	a := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "a", ProposalID: pA, Fields: Fields{SystemID: sp("portal")}, Correction: true, Reason: "AI picked the wrong system"})
	da := f.detail(a.CaseID)
	if len(da.Corrections) != 1 {
		t.Fatalf("corrections = %+v", da.Corrections)
	}
	c := da.Corrections[0]
	if c.OperationID != a.OperationID || c.BasisID != "basis-1" || len(c.Changes) != 1 || c.Changes[0].Aspect != AspectSystem ||
		string(c.Changes[0].Before) != `"billing"` || string(c.Changes[0].After) != `"portal"` {
		t.Fatalf("correction = %+v (changes %s)", c, c.Changes)
	}
	if da.Case.SystemID.Value != "portal" || da.Case.SystemID.Source != SourceHuman || da.Case.Title.Source != SourceAI {
		t.Fatalf("corrected case facts = %+v", da.Case)
	}

	b := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "b", ProposalID: pB, Fields: Fields{SystemID: sp("portal")}, Reason: "routing moved to portal"})
	if db := f.detail(b.CaseID); len(db.Corrections) != 0 || db.Case.SystemID.Value != "portal" {
		t.Fatalf("business change recorded corrections %+v, system %+v", db.Corrections, db.Case.SystemID)
	}

	cases := f.count(`SELECT count(*) FROM mail_cases`)
	if _, err := f.commit(Command{Kind: KindCreate, IdempotencyKey: "c", ProposalID: pC, Fields: Fields{SystemID: sp("billing")}, Correction: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("correction without a changed judgment = %v, want ErrInvalid", err)
	}
	if n := f.count(`SELECT count(*) FROM mail_cases`); n != cases {
		t.Fatalf("rejected correction created a case")
	}
	f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "c-plain", ProposalID: pC})

	// A correction of an earlier review operation compares with that review's answer.
	fix := f.mustCommit(Command{Kind: KindUpdate, IdempotencyKey: "b-fix", CaseID: b.CaseID, ReviewOperationID: b.OperationID, Correction: true,
		Fields: Fields{PrimaryAssigneeID: sp("owner-c")}, Reason: "owner was wrong"})
	db := f.detail(b.CaseID)
	if len(db.Corrections) != 1 || db.Corrections[0].OperationID != fix.OperationID || db.Corrections[0].ReviewOperationID != b.OperationID ||
		len(db.Corrections[0].Changes) != 1 || db.Corrections[0].Changes[0].Aspect != AspectPrimaryAssignee ||
		string(db.Corrections[0].Changes[0].Before) != `"owner-b"` || string(db.Corrections[0].Changes[0].After) != `"owner-c"` {
		t.Fatalf("review correction = %+v", db.Corrections)
	}
	if n := f.count(`SELECT count(*) FROM case_human_corrections`); n != 2 {
		t.Fatalf("correction rows = %d, want 2", n)
	}
}

// TARGETED (#46): one reply serves two cases. Confirming it on one case and
// rejecting it on the other keeps independent link states; repeating either
// decision is a conflict.
func TestTARGETEDReplyLinkConfirmAndRejectAcrossTwoCases(t *testing.T) {
	f := newStoryFixture(t)
	f.replies["mail-1"] = []string{"reply-1"}
	a := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "a", MailID: "mail-1", Fields: Fields{Title: sp("Refund")}})
	b := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "b", MailID: "mail-1", Fields: Fields{Title: sp("Invoice copy")}})
	for _, id := range []string{a.CaseID, b.CaseID} {
		d := f.detail(id)
		if l := linkFor(d.Links, "reply-1", LinkRoleReply); l == nil || l.State != LinkStatePending || l.Source != SourceRule || l.Confirmed || len(d.ObservedReplies) != 0 {
			t.Fatalf("case %s reply suggestion = %+v, observed %+v", id, l, d.ObservedReplies)
		}
	}
	f.mustCommit(Command{Kind: KindConfirmReply, IdempotencyKey: "confirm-a", CaseID: a.CaseID, MailID: "reply-1", Reason: "answers the refund"})
	rejected := f.mustCommit(Command{Kind: KindRejectReply, IdempotencyKey: "reject-b", CaseID: b.CaseID, MailID: "reply-1", Reason: "unrelated to invoices"})

	da, db := f.detail(a.CaseID), f.detail(b.CaseID)
	if len(da.ObservedReplies) != 1 || da.ObservedReplies[0].Mail.ID != "reply-1" || da.ObservedReplies[0].Mail.Sender != "responder@example.invalid" ||
		!da.ObservedReplies[0].EventTime.Equal(f.mails["reply-1"].EventTime) {
		t.Fatalf("case A observed replies = %+v", da.ObservedReplies)
	}
	if l := linkFor(da.Links, "reply-1", LinkRoleReply); l == nil || l.State != LinkStateConfirmed {
		t.Fatalf("case A reply link = %+v", l)
	}
	if len(db.ObservedReplies) != 0 {
		t.Fatalf("rejected reply observed on case B: %+v", db.ObservedReplies)
	}
	var replyLinks []Link
	for _, l := range db.Links {
		if l.Mail.ID == "reply-1" {
			replyLinks = append(replyLinks, l)
		}
	}
	if len(replyLinks) != 1 || replyLinks[0].State != LinkStateRejected || replyLinks[0].Source != SourceHuman || !replyLinks[0].Confirmed || replyLinks[0].OperationID != rejected.OperationID {
		t.Fatalf("case B reply links = %+v (a rejected reply must not be re-suggested)", replyLinks)
	}
	var states []string
	for _, l := range db.LinkHistory {
		if l.Mail.ID == "reply-1" {
			states = append(states, l.State)
		}
	}
	if !slices.Equal(states, []string{LinkStatePending, LinkStateRejected}) {
		t.Fatalf("case B reply link history = %v", states)
	}

	for name, cmd := range map[string]Command{
		"reject twice":           {Kind: KindRejectReply, IdempotencyKey: "reject-b-again", CaseID: b.CaseID, MailID: "reply-1"},
		"confirm twice":          {Kind: KindConfirmReply, IdempotencyKey: "confirm-a-again", CaseID: a.CaseID, MailID: "reply-1"},
		"reject a non-candidate": {Kind: KindRejectReply, IdempotencyKey: "reject-mail-2", CaseID: a.CaseID, MailID: "mail-2"},
	} {
		if _, err := f.commit(cmd); !errors.Is(err, ErrConflict) {
			t.Errorf("%s = %v, want ErrConflict", name, err)
		}
	}
	if l := linkFor(f.detail(a.CaseID).Links, "reply-1", LinkRoleReply); l == nil || l.State != LinkStateConfirmed {
		t.Fatalf("case B decisions changed case A link: %+v", l)
	}
	if n := f.count(`SELECT count(*) FROM case_operations WHERE kind IN ('confirm_reply','reject_reply')`); n != 2 {
		t.Fatalf("reply operations = %d, want 2", n)
	}
}

// TARGETED (#43): one update operation records who, source, why, when it
// happened versus when MailOps learned it, the commit order, before/after of
// only the changed aspect, and its evidence and version references.
func TestTARGETEDOperationHistoryFields(t *testing.T) {
	f := newStoryFixture(t)
	created := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "create", MailID: "mail-1",
		Fields: Fields{Title: sp("Refund"), SystemID: sp("billing"), PrimaryAssigneeID: sp("owner-a"), CollaboratorIDs: &[]string{"owner-b"}}})
	pid := f.propose("basis-2", 0, "Refund", "portal", "owner-a")
	p := f.proposals[pid]
	p.CaseID, p.AspectVersions = created.CaseID, map[Aspect]int64{AspectSystem: created.CommitSequence}
	f.proposals[pid] = p

	eventTime := time.Now().Add(-48 * time.Hour).Truncate(time.Millisecond).UTC()
	start := time.Now().UTC()
	upd := f.mustCommit(Command{Kind: KindUpdate, IdempotencyKey: "route", CaseID: created.CaseID, ProposalID: pid, Fields: Fields{SystemID: sp("portal")},
		Reason: "routing was wrong", EventTime: eventTime})
	end := time.Now().UTC()
	d := f.detail(created.CaseID)
	op := findOperation(d, upd.OperationID)
	if op == nil {
		t.Fatalf("update operation %d missing", upd.OperationID)
	}
	if op.ActorID != "local-operator" || op.Source != SourceHuman || op.Kind != KindUpdate || op.Reason != "routing was wrong" ||
		op.BasisID != "basis-2" || op.ProposalID != pid || op.CaseID != created.CaseID {
		t.Fatalf("operation who/why = %+v", op)
	}
	if !op.EventTime.Equal(eventTime) || op.RecordedAt.Before(start) || op.RecordedAt.After(end) || !op.RecordedAt.After(op.EventTime) {
		t.Fatalf("event_time %v / recorded_at %v, want %v and within [%v, %v]", op.EventTime, op.RecordedAt, eventTime, start, end)
	}
	if op.CommitSequence != upd.CommitSequence || upd.CommitSequence <= created.CommitSequence {
		t.Fatalf("commit sequence %d after %d", op.CommitSequence, created.CommitSequence)
	}
	for i := 1; i < len(d.Operations); i++ {
		if d.Operations[i].CommitSequence <= d.Operations[i-1].CommitSequence {
			t.Fatalf("commit sequence not monotonic: %+v", d.Operations)
		}
	}
	before, after := op.Before.Case, op.After.Case
	if before == nil || after == nil || before.SystemID.Value != "billing" || after.SystemID.Value != "portal" || after.SystemID.Version != upd.CommitSequence {
		t.Fatalf("system before/after = %+v / %+v", before, after)
	}
	if before.Title != after.Title || before.PrimaryAssigneeID != after.PrimaryAssigneeID || before.Lifecycle != after.Lifecycle ||
		!slices.Equal(before.CollaboratorIDs.Value, after.CollaboratorIDs.Value) || before.CollaboratorIDs.Version != after.CollaboratorIDs.Version {
		t.Fatalf("unchanged aspects differ: %+v / %+v", before, after)
	}
	if len(op.EvidenceRefs) != 1 || op.EvidenceRefs[0].MailID != "mail-1" || op.EvidenceRefs[0].Revision != "rev-1" || !slices.Equal(op.EvidenceRefs[0].CitedIDs, []string{"cite-basis-2"}) {
		t.Fatalf("evidence refs = %+v", op.EvidenceRefs)
	}
	wantVersions := VersionRefs{RegistryRevision: 3, PromptVersion: "prompt-v1", SchemaVersion: "schema-v1", RulesetVersion: "rules-v1",
		PolicyVersion: "policy-v1", ActivationGeneration: 2, BasisCommitSequence: 1}
	if op.Versions != wantVersions {
		t.Fatalf("version refs = %+v", op.Versions)
	}
	var events []Event
	for _, e := range d.Events {
		if e.OperationID == upd.OperationID {
			events = append(events, e)
		}
	}
	if len(events) != 1 || events[0].Aspect != AspectSystem || !events[0].EventTime.Equal(eventTime) || !events[0].RecordedAt.Equal(op.RecordedAt) ||
		events[0].CommitSequence != upd.CommitSequence || events[0].Versions != wantVersions {
		t.Fatalf("update events = %+v", events)
	}
	var beforeFact, afterFact Fact[string]
	if json.Unmarshal(events[0].Before, &beforeFact) != nil || json.Unmarshal(events[0].After, &afterFact) != nil ||
		beforeFact.Value != "billing" || afterFact.Value != "portal" || beforeFact.Version != created.CommitSequence {
		t.Fatalf("event before/after = %s / %s", events[0].Before, events[0].After)
	}

	var actor, source, reason, rowEvent, rowRecorded, basis, prompt, refs string
	var seq, registry int64
	if err := f.db.Read.QueryRow(`SELECT actor_id,source,reason,event_time,recorded_at,commit_sequence,registry_revision,prompt_version,decision_basis_id,evidence_refs_json
		FROM case_operations WHERE id=?`, upd.OperationID).Scan(&actor, &source, &reason, &rowEvent, &rowRecorded, &seq, &registry, &prompt, &basis, &refs); err != nil {
		t.Fatal(err)
	}
	if actor != "local-operator" || source != "human" || reason != "routing was wrong" || rowEvent != eventTime.Format(time.RFC3339Nano) ||
		rowRecorded == rowEvent || seq != upd.CommitSequence || registry != 3 || prompt != "prompt-v1" || basis != "basis-2" {
		t.Fatalf("persisted operation row = %s %s %s %s %s %d %d %s %s", actor, source, reason, rowEvent, rowRecorded, seq, registry, prompt, basis)
	}
	var persistedRefs []EvidenceRef
	if err := json.Unmarshal([]byte(refs), &persistedRefs); err != nil || len(persistedRefs) != 1 || persistedRefs[0].Revision != "rev-1" {
		t.Fatalf("persisted evidence refs = %s", refs)
	}
	if n := f.count(`SELECT count(*) FROM case_events WHERE operation_id=?`, upd.OperationID); n != 1 {
		t.Fatalf("persisted events for update = %d, want 1", n)
	}
}

// TARGETED (SB-09, service path): an AI or rule command cannot change any
// aspect of a human-confirmed case, and a stale expectation on an aspect the
// command does not change does not block it.
func TestTARGETEDCommitAuthorityAndStalenessPerAspect(t *testing.T) {
	f := newStoryFixture(t)
	created := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "create", MailID: "mail-1",
		Fields: Fields{Title: sp("Refund"), SystemID: sp("billing"), PrimaryAssigneeID: sp("owner-a")}})
	ops := f.count(`SELECT count(*) FROM case_operations`)
	for _, source := range []Source{SourceAI, SourceRule} {
		for aspect, cmd := range map[Aspect]Command{
			AspectTitle:           {Kind: KindUpdate, Fields: Fields{Title: sp("AI title")}},
			AspectSystem:          {Kind: KindUpdate, Fields: Fields{SystemID: sp("portal")}},
			AspectPrimaryAssignee: {Kind: KindUpdate, Fields: Fields{PrimaryAssigneeID: sp("owner-b")}},
			AspectCollaborators:   {Kind: KindUpdate, Fields: Fields{CollaboratorIDs: &[]string{"owner-c"}}},
			AspectLifecycle:       {Kind: KindUpdate, Fields: Fields{Lifecycle: sp(LifecycleClosed)}},
			AspectLinks:           {Kind: KindLinkEmail, MailID: "mail-2"},
		} {
			cmd.Source, cmd.CaseID, cmd.IdempotencyKey = source, created.CaseID, string(source)+"-"+string(aspect)
			cmd.ExpectedVersions = map[Aspect]int64{aspect: created.CommitSequence}
			if _, err := f.commit(cmd); !errors.Is(err, ErrAuthority) {
				t.Errorf("%s over confirmed %s = %v, want ErrAuthority", source, aspect, err)
			}
		}
	}
	if n := f.count(`SELECT count(*) FROM case_operations`); n != ops {
		t.Fatalf("rejected AI/rule commands wrote %d operations", n-ops)
	}
	// Advance the lifecycle and links; a title edit expecting their old versions still applies.
	f.mustCommit(Command{Kind: KindUpdate, IdempotencyKey: "start", CaseID: created.CaseID, Fields: Fields{Lifecycle: sp(LifecycleInProgress)}})
	f.mustCommit(Command{Kind: KindLinkEmail, IdempotencyKey: "link", CaseID: created.CaseID, MailID: "mail-2"})
	stale := map[Aspect]int64{AspectTitle: created.CommitSequence, AspectLifecycle: created.CommitSequence, AspectLinks: created.CommitSequence}
	f.mustCommit(Command{Kind: KindUpdate, IdempotencyKey: "retitle", CaseID: created.CaseID, Fields: Fields{Title: sp("Refund for order 7")}, ExpectedVersions: stale})
	_, err := f.commit(Command{Kind: KindUpdate, IdempotencyKey: "relifecycle", CaseID: created.CaseID, Fields: Fields{Lifecycle: sp(LifecyclePending)}, ExpectedVersions: stale})
	var se *StaleError
	if !errors.As(err, &se) || len(se.Differences) != 1 || se.Differences[0].Aspect != AspectLifecycle || se.Differences[0].Expected != created.CommitSequence {
		t.Fatalf("stale lifecycle edit = %v, want one lifecycle difference", err)
	}
}

// TARGETED (#39): a proposal whose evidence revision, Registry revision or
// observation scope changed after its Decision Basis is rejected as stale with
// each difference, writes nothing and stays applicable once current again.
func TestTARGETEDStaleProposalBasisDifferences(t *testing.T) {
	in, out := "in_scope", "outside_scope"
	rev1, rev9 := "rev-1", "rev-9"
	tests := []struct {
		name   string
		change func(*storyFixture)
		want   []Difference
	}{
		{"evidence revision", func(f *storyFixture) { m := f.mails["mail-1"]; m.EvidenceRevision = rev9; f.mails["mail-1"] = m },
			[]Difference{{Aspect: AspectEvidenceRevision, ExpectedID: &rev1, ActualID: &rev9}}},
		{"registry revision", func(f *storyFixture) { f.registry.Revision = 4 },
			[]Difference{{Aspect: AspectRegistryRevision, Expected: 3, Actual: 4}}},
		{"observation scope", func(f *storyFixture) { m := f.mails["mail-1"]; m.OutsideScope = true; f.mails["mail-1"] = m },
			[]Difference{{Aspect: AspectObservationScope, ExpectedID: &in, ActualID: &out}}},
		{"all three", func(f *storyFixture) {
			m := f.mails["mail-1"]
			m.EvidenceRevision, m.OutsideScope = rev9, true
			f.mails["mail-1"], f.registry.Revision = m, 4
		}, []Difference{{Aspect: AspectObservationScope, ExpectedID: &in, ActualID: &out}, {Aspect: AspectEvidenceRevision, ExpectedID: &rev1, ActualID: &rev9},
			{Aspect: AspectRegistryRevision, Expected: 3, Actual: 4}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoryFixture(t)
			pid := f.propose("basis-1", 0, "Refund", "billing", "owner-a")
			mail, registry := f.mails["mail-1"], f.registry
			tt.change(f)
			_, err := f.commit(Command{Kind: KindCreate, IdempotencyKey: "apply", ProposalID: pid})
			var se *StaleError
			if !errors.As(err, &se) {
				t.Fatalf("commit on outdated basis = %v, want StaleError", err)
			}
			got, _ := json.Marshal(se.Differences)
			want, _ := json.Marshal(tt.want)
			if string(got) != string(want) {
				t.Fatalf("differences = %s, want %s", got, want)
			}
			if n := f.count(`SELECT count(*) FROM mail_cases`) + f.count(`SELECT count(*) FROM case_proposal_applications`); n != 0 {
				t.Fatalf("stale proposal wrote %d rows", n)
			}
			f.mails["mail-1"], f.registry = mail, registry
			if r := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "apply-current", ProposalID: pid}); r.Replay {
				t.Fatalf("current proposal replayed a stale attempt: %+v", r)
			}
		})
	}

	t.Run("case aspect changed since basis", func(t *testing.T) {
		f := newStoryFixture(t)
		created := f.mustCommit(Command{Kind: KindCreate, IdempotencyKey: "create", MailID: "mail-1", Fields: Fields{Title: sp("Refund"), SystemID: sp("billing")}})
		target := func(basis string, aspect Aspect) string {
			pid := f.propose(basis, 0, "Refund for order 7", "portal", "owner-a")
			p := f.proposals[pid]
			p.CaseID, p.AspectVersions = created.CaseID, map[Aspect]int64{aspect: created.CommitSequence}
			f.proposals[pid] = p
			return pid
		}
		systemProposal, titleProposal := target("basis-sys", AspectSystem), target("basis-title", AspectTitle)
		moved := f.mustCommit(Command{Kind: KindUpdate, IdempotencyKey: "human-move", CaseID: created.CaseID, Fields: Fields{SystemID: sp("portal")}})
		_, err := f.commit(Command{Kind: KindUpdate, IdempotencyKey: "apply-sys", CaseID: created.CaseID, ProposalID: systemProposal, Fields: Fields{SystemID: sp("portal")}})
		var se *StaleError
		if !errors.As(err, &se) || len(se.Differences) != 1 || se.Differences[0] != (Difference{Aspect: AspectSystem, Expected: created.CommitSequence, Actual: moved.CommitSequence}) {
			t.Fatalf("proposal on a changed system = %v, want one system difference", err)
		}
		f.mustCommit(Command{Kind: KindUpdate, IdempotencyKey: "apply-title", CaseID: created.CaseID, ProposalID: titleProposal, Fields: Fields{Title: sp("Refund for order 7")}})
		if got := f.detail(created.CaseID).Case.Title.Value; got != "Refund for order 7" {
			t.Fatalf("title after unrelated system change = %q", got)
		}
	})
}
