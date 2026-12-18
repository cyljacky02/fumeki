package decision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/codexstub"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/registry"
	"github.com/cyljacky02/fumeki/internal/store"
)

type cannedTransport func(*http.Request) (*http.Response, error)

func (f cannedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type cannedTokens struct{}

func (cannedTokens) Token(context.Context) (string, error) { return "targeted-token", nil }
func (cannedTokens) Mailbox(context.Context) (mailsync.Mailbox, error) {
	return mailsync.Mailbox{TenantID: "targeted-tenant", ID: "targeted-mailbox"}, nil
}

// One inbox message with a body, served at the Graph transport seam.
func oneMessageGraph(t *testing.T) *mailsync.Graph {
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	return mailsync.NewGraph(cannedTokens{}, cannedTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1.0/me/mailFolders/sentitems" { // Sent Items policy lookup (Q70)
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"sentitems"}`))}, nil
		}
		var raw string
		switch req.URL.Path {
		case "/v1.0/me/mailFolders/inbox/messages/delta":
			raw = fmt.Sprintf(`{"value":[{"id":"Origin","changeKey":"v1","subject":"Settle order","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<origin@example.invalid>","receivedDateTime":%q,"sentDateTime":%q}],"@odata.deltaLink":"https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=t1"}`, at, at)
		case "/v1.0/me/mailFolders/inbox/messages/Origin":
			raw = fmt.Sprintf(`{"id":"Origin","changeKey":"v1","subject":"Settle order","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<origin@example.invalid>","receivedDateTime":%q,"sentDateTime":%q,"body":{"contentType":"text","content":"Please settle order 42"}}`, at, at)
		default:
			t.Errorf("unexpected Graph endpoint %s", req.URL.Path)
			return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, nil
	}))
}

func scalar(t *testing.T, db *store.DB, query string) int {
	t.Helper()
	var n int
	if err := db.Read.QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// TARGETED (SB-02b): a finished provider run is journaled, publication is
// aborted by a storage failpoint, and the process restarts. Recovery publishes
// the journaled result without another provider call, and committing the
// resulting proposal repeatedly (same key, another key, a conflicting command)
// creates at most one case.
func TestTARGETEDCrashAfterProviderRunCreatesAtMostOneCase(t *testing.T) {
	ctx := t.Context()
	directory := filepath.Join(t.TempDir(), "data")
	db, err := app.Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := app.New(db, oneMessageGraph(t), nil, decision.RunnerConfig{DataDir: directory}, "test")
	operator := access.Operator()
	if _, err := a.Mail.SetScope(ctx, operator, mailsync.ScopeInput{FolderIDs: []string{"inbox"}, Days: 7}); err != nil {
		t.Fatal(err)
	}
	if round, err := a.Mail.Intake(ctx, operator); err != nil || round.State != "complete" {
		t.Fatalf("intake %+v: %v", round, err)
	}
	items, err := a.Mail.List(ctx, operator, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items %+v: %v", items, err)
	}
	detail, err := a.Evidence.Fetch(ctx, operator, items[0].ID)
	if err != nil || detail.Revision == nil {
		t.Fatalf("evidence %+v: %v", detail, err)
	}
	rev, err := registry.Import(ctx, db, operator, strings.NewReader(`{"systems":[{"name":"Billing","primary_owner":{"name":"Alice"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	// The stub CLI answers through the production runner and Analyze path.
	answer := fmt.Sprintf(`{"kind":"actionable","reason":"settlement request","issues":[{"title":"Settle order 42","system_id":%q,"owner_id":%q,"evidence_ids":[%q]}]}`,
		rev.Systems[0].ID, rev.Systems[0].PrimaryOwner.ID, detail.Revision.ID)
	event, err := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]string{"type": "agent_message", "text": answer}})
	if err != nil {
		t.Fatal(err)
	}
	stub := codexstub.Write(t, t.TempDir(), codexstub.Scenario{
		Version:    "codex-cli 0.0.0-stub",
		LoginOut:   "Logged in",
		ExecStdout: string(event) + "\n{\"type\":\"turn.completed\"}\n",
	})
	a = app.New(db, oneMessageGraph(t), nil, decision.RunnerConfig{DataDir: directory, CodexPath: stub}, "test")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TEMP TRIGGER targeted_fail_publication BEFORE INSERT ON decision_classifications BEGIN SELECT RAISE(ABORT, 'targeted failpoint'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	req := decision.Request{LogicalEmailID: detail.LogicalEmailID, MailboxID: detail.Item.ID, IdempotencyKey: "analysis-job:0"}
	if _, err := a.Decision.Analyze(ctx, access.System(), req); err == nil || !strings.Contains(err.Error(), "targeted failpoint") {
		t.Fatalf("publication error = %v, want the failpoint", err)
	}
	if scalar(t, db, `SELECT count(*) FROM decision_classifications`) != 0 || scalar(t, db, `SELECT count(*) FROM decision_finished_classifications`) != 1 {
		t.Fatal("journal state before restart: want one journaled and no published classification")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = app.Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a = app.New(db, oneMessageGraph(t), nil, decision.RunnerConfig{DataDir: directory}, "test")
	if err := a.Decision.Recover(ctx, access.System()); err != nil {
		t.Fatal(err)
	}
	// The same request replays the recovered record; no CLI is configured now, so
	// a second provider call would be BLOCKED rather than replayed.
	replayed, err := a.Decision.Analyze(ctx, access.System(), req)
	if err != nil || replayed.Kind != "actionable" || replayed.Disposition != decision.Review || len(replayed.Issues) != 1 {
		t.Fatalf("recovered classification %+v: %v", replayed, err)
	}
	proposalID := replayed.Issues[0].ProposalID
	command := cases.Command{Kind: cases.KindCreate, IdempotencyKey: "accept-1", ProposalID: proposalID, Reason: "operator accepts the proposal"}
	first, err := a.Cases.Commit(ctx, operator, command)
	if err != nil || first.Replay || first.CaseID == "" {
		t.Fatalf("first commit %+v: %v", first, err)
	}
	again, err := a.Cases.Commit(ctx, operator, command)
	if err != nil || !again.Replay || again.CaseID != first.CaseID {
		t.Fatalf("same-key commit %+v: %v", again, err)
	}
	command.IdempotencyKey = "accept-2"
	other, err := a.Cases.Commit(ctx, operator, command)
	if err != nil || !other.Replay || other.CaseID != first.CaseID || other.OperationID != first.OperationID {
		t.Fatalf("different-key commit of the same proposal %+v: %v", other, err)
	}
	command.IdempotencyKey, command.Reason = "accept-3", "a different review of the same issue"
	if conflict, err := a.Cases.Commit(ctx, operator, command); !errors.Is(err, cases.ErrConflict) {
		t.Fatalf("conflicting commit of the same proposal %+v: %v, want ErrConflict", conflict, err)
	}
	for query, want := range map[string]int{
		`SELECT count(*) FROM mail_cases`:                                       1,
		`SELECT count(*) FROM case_operations`:                                  1,
		`SELECT count(*) FROM case_proposal_applications`:                       1,
		`SELECT count(*) FROM decision_provider_attempts`:                       1,
		`SELECT count(*) FROM decision_provider_runs WHERE status='completed'`:  1,
		`SELECT count(*) FROM decision_provider_runs`:                           1,
		`SELECT count(*) FROM decision_classifications WHERE kind='actionable'`: 1,
	} {
		if got := scalar(t, db, query); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
	c, err := a.Cases.Detail(ctx, operator, first.CaseID)
	if err != nil || c.Case.Title.Value != "Settle order 42" || len(c.Operations) != 1 || c.Operations[0].BasisID != replayed.BasisID {
		t.Fatalf("case %+v: %v", c.Case, err)
	}
}
