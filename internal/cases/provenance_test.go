package cases

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/store"
)

// TARGETED: a fact accepted unchanged from an AI proposal keeps source=ai and
// becomes confirmed by the human commit; a fact the human changed is
// source=human. Either confirmed fact is protected from later AI or rules.
func TestProposalFactProvenance(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"), audit.Schema, Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mail := Mail{ID: "mail-1", EventTime: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), EvidenceRevision: "rev-1"}
	proposals := map[string]Proposal{}
	for i, owner := range []string{"owner-a", "owner-b"} {
		id := "basis-1/" + string(rune('1'+i))
		proposals[id] = Proposal{ID: id, BasisID: "basis-1", MailID: mail.ID, IssueIndex: i + 1, EvidenceRevision: "rev-1", RegistryRevision: 3,
			Title: "Issue " + owner, SystemID: "billing", PrimaryAssigneeID: owner, EvidenceRefs: []string{"rev-1"}}
	}
	s := New(db, Dependencies{
		MailTx: func(context.Context, *sql.Tx, string) (Mail, error) { return mail, nil },
		RegistryTx: func(context.Context, *sql.Tx) (Registry, error) {
			return Registry{Revision: 3, SystemIDs: []string{"billing", "portal"}, OwnerIDs: []string{"owner-a", "owner-b"}}, nil
		},
		ProposalTx: func(_ context.Context, _ *sql.Tx, id string) (Proposal, error) {
			p, ok := proposals[id]
			if !ok {
				return Proposal{}, sql.ErrNoRows
			}
			return p, nil
		},
	})
	actor := access.Operator()
	str := func(v string) *string { return &v }
	accepted, err := s.Commit(ctx, actor, Command{Kind: KindCreate, Source: SourceHuman, IdempotencyKey: "k1", ProposalID: "basis-1/1",
		Reason: "accept proposal", Fields: Fields{Title: str("Issue owner-a"), SystemID: str("billing"), PrimaryAssigneeID: str("owner-a")}})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := s.Commit(ctx, actor, Command{Kind: KindCreate, Source: SourceHuman, IdempotencyKey: "k2", ProposalID: "basis-1/2",
		Reason: "fix system", Fields: Fields{Title: str("Issue owner-b"), SystemID: str("portal")}})
	if err != nil {
		t.Fatal(err)
	}
	if accepted.CaseID == edited.CaseID {
		t.Fatal("two issues from one email must become two cases")
	}
	a, err := s.Detail(ctx, actor, accepted.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Detail(ctx, actor, edited.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]struct {
		source    Source
		confirmed bool
	}{
		"accepted title": {a.Case.Title.Source, a.Case.Title.Confirmed}, "accepted system": {a.Case.SystemID.Source, a.Case.SystemID.Confirmed},
		"accepted owner":           {a.Case.PrimaryAssigneeID.Source, a.Case.PrimaryAssigneeID.Confirmed},
		"edited title (unchanged)": {b.Case.Title.Source, b.Case.Title.Confirmed}, "edited owner (unchanged)": {b.Case.PrimaryAssigneeID.Source, b.Case.PrimaryAssigneeID.Confirmed},
	} {
		if got.source != SourceAI || !got.confirmed {
			t.Errorf("%s = %+v, want ai/confirmed", name, got)
		}
	}
	if b.Case.SystemID.Source != SourceHuman || !b.Case.SystemID.Confirmed || b.Case.SystemID.Value != "portal" {
		t.Errorf("human-changed system = %+v", b.Case.SystemID)
	}
	if a.Case.Lifecycle.Source != SourceHuman || a.Case.Lifecycle.Value != LifecyclePendingConfirmation {
		t.Errorf("lifecycle = %+v", a.Case.Lifecycle)
	}
	for _, aspect := range []Aspect{AspectTitle, AspectSystem, AspectPrimaryAssignee} {
		if err := admissible(SourceAI, []Aspect{aspect}, nil, &a.Case); !errors.Is(err, ErrAuthority) {
			t.Errorf("AI over a human-confirmed AI %s = %v", aspect, err)
		}
	}
}
