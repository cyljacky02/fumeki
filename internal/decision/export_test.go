//go:build darwin || linux

package decision

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/registry"
)

// TARGETED: AnalyzeWithStubRunner follows Analyze's evidence, basis, attempt,
// journal and publication steps, but executes a stub executable through the
// real runner (testEnvironment). Production Analyze cannot reach a READY
// runner in tests because it requires a distinct runner OS UID.
//
// respond receives the Candidate View and evidence revision IDs and returns
// the agent message the stub prints. The returned error is the publication
// error, so a storage failpoint can interrupt it after the journal commits.
func AnalyzeWithStubRunner(t *testing.T, s Service, req Request, respond func(systems []registry.System, revisions []string) string) (Classification, error) {
	t.Helper()
	ctx := t.Context()
	actor := access.System()
	basis, err := s.newBasis(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := s.Evidence(ctx, actor, req.LogicalEmailID, req.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	var deferred string
	basis.EvidenceRevisions, deferred = evidenceStatus(evidence)
	if deferred != "" {
		t.Fatalf("evidence not ready: %s", deferred)
	}
	rev, err := registry.Latest(ctx, s.DB, actor)
	if err != nil {
		t.Fatal(err)
	}
	view := candidateView{Systems: rev.Systems}
	basis.RegistryRevision = rev.ID
	if err := renderBasis(&basis, view); err != nil {
		t.Fatal(err)
	}
	if inserted, err := s.persistBasis(ctx, basis, nil); err != nil || !inserted {
		t.Fatalf("basis inserted=%v: %v", inserted, err)
	}
	event, err := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]string{"type": "agent_message", "text": respond(rev.Systems, basis.EvidenceRevisions)}})
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvironment(t, "/bin/cat >/dev/null\nprintf '%s\\n' '"+string(event)+"' '{\"type\":\"turn.completed\"}'\n")
	const configHash = "targeted-stub-runner"
	started := time.Now()
	if err := s.persistAttempt(ctx, basis.ID, configHash, ProbeResult{Mechanism: isolationMechanism, CLIVersion: "codex-cli stub"}, started); err != nil {
		t.Fatal(err)
	}
	prompt, err := renderPrompt(view, evidence)
	if err != nil {
		t.Fatal(err)
	}
	r := env.execute(ctx, basis.RenderedSchema, prompt)
	status, record := finishAnalysis(basis, view, r)
	if status != "completed" {
		t.Fatalf("stub run %s: %+v (err %v, stderr %s)", status, record, r.err, r.stderr)
	}
	if err := s.finishAttempt(ctx, basis.ID, configHash, started, status, r, record); err != nil {
		t.Fatal(err)
	}
	return record, s.publishFinished(ctx, basis.ID)
}
