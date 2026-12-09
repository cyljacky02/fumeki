package decision

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/registry"
	"github.com/cyljacky02/fumeki/internal/store"
)

const miniRegistry = `{"systems":[{"id":"billing","name":"Billing","primary_owner":{"id":"alice","name":"Alice"}}]}`

func TestAnalyzePersistsBasisAndDefersWithoutCodexCLI(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "db")
	db, err := store.Open(ctx, dir, audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rev, err := registry.Import(ctx, db, access.Operator(), strings.NewReader(miniRegistry))
	if err != nil {
		t.Fatal(err)
	}
	s := Service{DB: db, Runner: RunnerConfig{}, Evidence: func(context.Context, access.Actor, string, string) ([]Evidence, error) {
		return []Evidence{{RevisionID: "revision-1", Subject: "synthetic-subject", Text: "synthetic-body"}}, nil
	}}
	req := Request{LogicalEmailID: "logical-email", MailboxID: "representative-item", IdempotencyKey: "job-1"}
	c, err := s.Analyze(ctx, access.System(), req)
	if err != nil || c.Disposition != Deferred || !strings.Contains(c.Reason, "Codex CLI not found") {
		t.Fatalf("blocked classification %+v: %v", c, err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		basis, err := GetBasisTx(ctx, tx, access.Operator(), c.BasisID)
		if err != nil {
			return err
		}
		schema := string(basis.RenderedSchema)
		if basis.RegistryRevision != rev.ID || basis.PromptVersion != PromptVersion || len(basis.EvidenceRevisions) != 1 || basis.EvidenceRevisions[0] != "revision-1" ||
			!strings.Contains(string(basis.CandidateView), "Billing") || !strings.Contains(schema, `"enum":["billing"]`) || !strings.Contains(schema, `"enum":["alice"]`) || !strings.Contains(schema, `"enum":["revision-1"]`) || strings.Contains(schema, "synthetic-body") {
			t.Fatalf("unexpected decision basis %+v", basis)
		}
		_, err = GetProposalTx(ctx, tx, access.Operator(), c.BasisID)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("blocked basis unexpectedly has a proposal: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, dir, audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s.DB, s.Evidence = reopened, nil // The first outcome remains authoritative on replay.
	replayed, err := s.Analyze(ctx, access.System(), req)
	if err != nil || replayed.BasisID != c.BasisID || replayed.Reason != c.Reason {
		t.Fatalf("replayed classification %+v: %v", replayed, err)
	}
	rows, err := s.List(ctx, access.Operator(), "representative-item")
	if err != nil || len(rows) != 1 || rows[0].BasisID != c.BasisID {
		t.Fatalf("classification queue %+v: %v", rows, err)
	}
}

func TestFinishedProviderRunIsPublishedAfterRestart(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "db")
	db, err := store.Open(ctx, dir, audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Service{DB: db}
	req := Request{LogicalEmailID: "logical-email", MailboxID: "representative-item", IdempotencyKey: "job-1"}
	basis, err := s.newBasis(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := renderBasis(&basis, candidateView{Systems: []registry.System{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.persistBasis(ctx, basis, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.persistAttempt(ctx, basis.ID, "provider-config", ProbeResult{CLIVersion: "codex-cli 0.172.0"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Abort publication after the finished provider response has been stored.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TEMP TRIGGER test_fail_classification BEFORE INSERT ON decision_classifications BEGIN SELECT RAISE(ABORT, 'test failpoint'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c := classificationFor(basis, "no_case", Review, "test response")
	if err := s.finishAttempt(ctx, basis.ID, "provider-config", time.Now(), "completed", processResult{}, c); err != nil {
		t.Fatal(err)
	}
	if err := s.publishFinished(ctx, basis.ID); err == nil {
		t.Fatal("expected the publication transaction failpoint")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s.DB, err = store.Open(ctx, dir, audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err := s.Recover(ctx, access.System()); err != nil {
		t.Fatal(err)
	}
	c, err = s.Analyze(ctx, access.System(), req)
	if err != nil || c.Disposition != Review || c.BasisID != basis.ID || c.Reason != "test response" {
		t.Fatalf("recovered classification %+v: %v", c, err)
	}
	var attempts, results int
	if err := s.DB.Read.QueryRow(`SELECT (SELECT count(*) FROM decision_provider_attempts), (SELECT count(*) FROM decision_provider_runs)`).Scan(&attempts, &results); err != nil || attempts != 1 || results != 1 {
		t.Fatalf("persisted attempts %d and results %d: %v", attempts, results, err)
	}
}

// Without a usable CLI the probe is BLOCKED for that reason and still reports
// best-effort isolation with its residual risks, never isolation=true.
func TestDoctorProbeReportsBestEffortIsolation(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"), audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := Service{DB: db, Runner: RunnerConfig{}}.Probe(ctx, access.Operator())
	if err != nil || p.Status != "BLOCKED" || p.Isolation || p.Mechanism != "best-effort" || len(p.ResidualRisks) == 0 || p.CLIAvailable {
		t.Fatalf("probe = %+v: %v", p, err)
	}
}

// TARGETED: the scope admission check runs immediately before the provider
// call, so mail that left the analysis scope while the runner was probed is
// deferred and never sent to Codex.
func TestAnalyzeDefersMailThatLeftScopeBeforeTheProviderCall(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"), audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := registry.Import(ctx, db, access.Operator(), strings.NewReader(miniRegistry)); err != nil {
		t.Fatal(err)
	}
	s := Service{DB: db, Runner: RunnerConfig{}, Evidence: func(context.Context, access.Actor, string, string) ([]Evidence, error) {
		return []Evidence{{RevisionID: "revision-1", Subject: "synthetic-subject", Text: "synthetic-body"}}, nil
	}}
	admitted := 0
	req := Request{LogicalEmailID: "logical-email", MailboxID: "item", IdempotencyKey: "job-1", Admit: func(context.Context) error {
		admitted++
		return errors.New("mail is outside the current analysis scope")
	}}
	c, err := s.Analyze(ctx, access.System(), req)
	if err != nil || admitted != 1 || c.Disposition != Deferred || !strings.Contains(c.Reason, "left the analysis scope") {
		t.Fatalf("classification %+v (admit calls %d): %v", c, admitted, err)
	}
}

// TARGETED: the synthetic preflight sends no mail and stays BLOCKED without a
// verified runner, so Doctor can exercise the real exec path before any mail.
func TestPreflightIsSyntheticAndFailsClosed(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"), audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := Service{DB: db, Runner: RunnerConfig{}}.Preflight(ctx, access.Operator())
	if err != nil || p.Status != "blocked" || p.Probe.Status != "BLOCKED" || !strings.Contains(p.Reason, "Codex CLI not found") {
		t.Fatalf("preflight = %+v: %v", p, err)
	}
	prompt, err := renderPrompt(preflightView, preflightEvidence)
	if err != nil || !strings.Contains(string(prompt), "synthetic") {
		t.Fatalf("preflight prompt: %v", err)
	}
}

// TARGETED (ER-08): an evidence loader can name why evidence is not ready
// (for example a legacy schema 8 revision without its subject); the Deferred
// record carries that reason instead of a generic one.
func TestAnalyzeKeepsThePreciseEvidenceNotReadyReason(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"), audit.Schema, registry.Schema, Schema, CompletionSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := Service{DB: db, Evidence: func(context.Context, access.Actor, string, string) ([]Evidence, error) {
		return nil, &EvidenceNotReady{Reason: "legacy evidence revision lacks its immutable subject"}
	}}
	c, err := s.Analyze(ctx, access.System(), Request{LogicalEmailID: "l", MailboxID: "m", IdempotencyKey: "k"})
	if err != nil || c.Disposition != Deferred || c.Reason != "legacy evidence revision lacks its immutable subject" {
		t.Fatalf("classification %+v: %v", c, err)
	}
}
