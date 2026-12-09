package cases

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/store"
)

// storyFixture is a cases.Service over a real SQLite store whose
// Dependencies read mutable in-memory mail, Registry, proposal and reply facts.
// Tests change those facts between commits to model evidence revisions,
// Registry imports, scope changes and newly observed replies.
type storyFixture struct {
	t         *testing.T
	ctx       context.Context
	db        *store.DB
	s         *Service
	actor     access.Actor
	mails     map[string]Mail
	registry  Registry
	proposals map[string]Proposal
	replies   map[string][]string
}

func newStoryFixture(t *testing.T) *storyFixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"), audit.Schema, Schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f := &storyFixture{t: t, ctx: ctx, db: db, actor: access.Operator(),
		mails: map[string]Mail{
			"mail-1":  {ID: "mail-1", Subject: "Settle order", Sender: "requester@example.invalid", EventTime: base, EvidenceRevision: "rev-1"},
			"mail-2":  {ID: "mail-2", Subject: "Follow-up", Sender: "requester@example.invalid", EventTime: base.Add(time.Hour), EvidenceRevision: "rev-2"},
			"reply-1": {ID: "reply-1", Subject: "Re: Settle order", Sender: "responder@example.invalid", EventTime: base.Add(2 * time.Hour), EvidenceRevision: "rev-r1"},
		},
		registry:  Registry{Revision: 3, SystemIDs: []string{"billing", "portal"}, OwnerIDs: []string{"owner-a", "owner-b", "owner-c"}},
		proposals: map[string]Proposal{},
		replies:   map[string][]string{},
	}
	f.s = New(db, Dependencies{
		MailTx: func(_ context.Context, _ *sql.Tx, id string) (Mail, error) {
			m, ok := f.mails[id]
			if !ok {
				return Mail{}, sql.ErrNoRows
			}
			return m, nil
		},
		ReplyCandidatesTx: func(_ context.Context, _ *sql.Tx, id string) ([]Mail, error) {
			out := []Mail{}
			for _, reply := range f.replies[id] {
				out = append(out, f.mails[reply])
			}
			return out, nil
		},
		RegistryTx: func(context.Context, *sql.Tx) (Registry, error) { return f.registry, nil },
		ProposalTx: func(_ context.Context, _ *sql.Tx, id string) (Proposal, error) {
			p, ok := f.proposals[id]
			if !ok {
				return Proposal{}, sql.ErrNoRows
			}
			return p, nil
		},
	})
	return f
}

// propose registers a proposal for issue index i of basis on mail-1.
func (f *storyFixture) propose(basis string, i int, title, system, owner string) string {
	id := basis + "/" + string(rune('1'+i))
	f.proposals[id] = Proposal{ID: id, BasisID: basis, MailID: "mail-1", IssueIndex: i, EvidenceRevision: f.mails["mail-1"].EvidenceRevision,
		RegistryRevision: f.registry.Revision, Title: title, SystemID: system, PrimaryAssigneeID: owner, EvidenceRefs: []string{"cite-" + basis},
		PromptVersion: "prompt-v1", SchemaVersion: "schema-v1", RulesetVersion: "rules-v1", PolicyVersion: "policy-v1", ActivationGeneration: 2, BasisCommitSequence: 1}
	return id
}

func (f *storyFixture) commit(cmd Command) (Receipt, error) {
	f.t.Helper()
	if cmd.Reason == "" {
		cmd.Reason = "operator review"
	}
	return f.s.Commit(f.ctx, f.actor, cmd)
}

func (f *storyFixture) mustCommit(cmd Command) Receipt {
	f.t.Helper()
	r, err := f.commit(cmd)
	if err != nil {
		f.t.Fatalf("commit %s %s: %v", cmd.Kind, cmd.IdempotencyKey, err)
	}
	return r
}

func (f *storyFixture) detail(caseID string) Detail {
	f.t.Helper()
	d, err := f.s.Detail(f.ctx, f.actor, caseID)
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *storyFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.Read.QueryRowContext(f.ctx, query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func sp[T any](v T) *T { return &v }

func findOperation(d Detail, id int64) *Operation {
	for i := range d.Operations {
		if d.Operations[i].ID == id {
			return &d.Operations[i]
		}
	}
	return nil
}

func linkFor(links []Link, mailID, role string) *Link {
	for i := range links {
		if links[i].Mail.ID == mailID && links[i].Role == role {
			return &links[i]
		}
	}
	return nil
}
