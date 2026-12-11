package app_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/codexstub"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/jobs"
	"github.com/cyljacky02/fumeki/internal/mailsync"
)

func TestMain(m *testing.M) {
	codexstub.MaybeMain()
	os.Exit(m.Run())
}

// TARGETED (SB-02c): with no Codex CLI configured, analysis is BLOCKED. A queued analysis ends Deferred with its reason
// preserved on both the Classification Record and the job, while intake rounds
// keep completing and storing new mail.
func TestTARGETEDBlockedCodexDefersAnalysisAndIntakeContinues(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "data")
	db, err := app.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mu sync.Mutex
	visible := []string{"Alpha"}
	upstream := newCannedMail()
	upstream.ids = func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(visible) }
	a := app.New(db, mailsync.NewGraph(targetedTokens{}, upstream.transport(t)), nil, decision.RunnerConfig{DataDir: directory}, "test")
	api := openSession(t, a)
	api.call("POST", "/scope", `{"folder_ids":["inbox"],"days":7}`, 201, nil)
	workerCtx, stop := context.WithCancel(t.Context())
	workers := make(chan error, 1)
	go func() { workers <- a.Workers(workerCtx) }()
	defer func() { stop(); <-workers }()

	api.call("POST", "/intake", `{}`, 202, nil)
	var items []mailsync.Item
	await(t, func() bool { api.call("GET", "/mail", "", 200, &items); return len(items) == 1 })
	alpha := items[0].ID
	var detail evidence.Detail
	await(t, func() bool { api.call("GET", "/mail/"+alpha, "", 200, &detail); return detail.Revision != nil })
	api.call("POST", "/registry", `{"systems":[{"name":"Billing","primary_owner":{"name":"Alice"}}]}`, 201, nil)
	api.call("POST", "/mail/"+alpha+"/analyze", `{}`, 202, nil)

	mu.Lock()
	visible = append(visible, "Beta")
	mu.Unlock()
	var round mailsync.Round
	api.call("POST", "/intake", `{}`, 202, &round)

	var analysis jobs.Job
	await(t, func() bool {
		var listed []jobs.Job
		api.call("GET", "/jobs", "", 200, &listed)
		for _, job := range listed {
			if job.Kind == "analysis" && job.State == "needs_attention" {
				analysis = job
				return true
			}
		}
		return false
	})
	var rounds []mailsync.Round
	await(t, func() bool {
		api.call("GET", "/intake", "", 200, &rounds)
		api.call("GET", "/mail", "", 200, &items)
		// A scheduled reconciliation may also run; count sync rounds only.
		rounds = slices.DeleteFunc(rounds, func(r mailsync.Round) bool { return r.Kind == mailsync.RoundReconcile })
		return len(rounds) == 2 && rounds[0].ID == round.ID && rounds[0].State == "complete" && len(items) == 2
	})
	if rounds[1].State != "complete" {
		t.Fatalf("first round = %+v", rounds[1])
	}
	var records []decision.Classification
	api.call("GET", "/proposals?mail_id="+alpha, "", 200, &records)
	if len(records) != 1 || records[0].Disposition != decision.Deferred || records[0].Kind != "unclassified" || records[0].Reason == "" || len(records[0].Issues) != 0 {
		t.Fatalf("blocked analysis record = %+v", records)
	}
	if analysis.Reason != records[0].Reason {
		t.Fatalf("job reason %q differs from the Deferred reason %q", analysis.Reason, records[0].Reason)
	}
	t.Logf("deferred reason: %s", analysis.Reason)
	if n := count(t, db, `SELECT count(*) FROM decision_provider_runs WHERE status='blocked'`); n != 1 {
		t.Fatalf("blocked provider runs = %d, want 1", n)
	}
}

// TARGETED (ER-11): requesting analysis again must not report "queued" when
// nothing is queued. A failed analysis is requeued with a new retry
// generation (a new Decision Basis); a completed one returns 409.
func TestTARGETEDRepeatedAnalysisRequestIsHonest(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "data")
	db, err := app.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	marker := filepath.Join(t.TempDir(), "signed-in")
	stub := codexstub.Write(t, t.TempDir(), codexstub.Scenario{
		Version:         "codex-cli 0.0.0-stub",
		LoginMarkerPath: marker,
		ExecStdout:      `{"type":"item.completed","item":{"type":"agent_message","text":"{\"kind\":\"no_case\",\"reason\":\"informational\",\"issues\":[]}"}}` + "\n" + `{"type":"turn.completed"}` + "\n",
	})
	upstream := newCannedMail()
	upstream.ids = func() []string { return []string{"Alpha"} }
	a := app.New(db, mailsync.NewGraph(targetedTokens{}, upstream.transport(t)), nil, decision.RunnerConfig{DataDir: directory, CodexPath: stub}, "test")
	api := openSession(t, a)
	api.call("POST", "/scope", `{"folder_ids":["inbox"],"days":7}`, 201, nil)
	workerCtx, stop := context.WithCancel(t.Context())
	workers := make(chan error, 1)
	go func() { workers <- a.Workers(workerCtx) }()
	defer func() { stop(); <-workers }()
	api.call("POST", "/intake", `{}`, 202, nil)
	var items []mailsync.Item
	await(t, func() bool { api.call("GET", "/mail", "", 200, &items); return len(items) == 1 })
	alpha := items[0].ID
	var detail evidence.Detail
	await(t, func() bool { api.call("GET", "/mail/"+alpha, "", 200, &detail); return detail.Revision != nil })
	api.call("POST", "/registry", `{"systems":[{"name":"Billing","primary_owner":{"name":"Alice"}}]}`, 201, nil)
	analysisJob := func(state string) bool {
		var listed []jobs.Job
		api.call("GET", "/jobs", "", 200, &listed)
		for _, job := range listed {
			if job.Kind == "analysis" && job.State == state {
				return true
			}
		}
		return false
	}

	api.call("POST", "/mail/"+alpha+"/analyze", `{}`, 202, nil) // Codex signed out: Deferred.
	await(t, func() bool { return analysisJob("needs_attention") })
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	api.call("POST", "/mail/"+alpha+"/analyze", `{}`, 202, nil) // Requeued, not a silent no-op.
	var records []decision.Classification
	await(t, func() bool {
		api.call("GET", "/proposals?mail_id="+alpha, "", 200, &records)
		return len(records) == 2 && slices.ContainsFunc(records, func(c decision.Classification) bool { return c.Kind == "no_case" })
	})
	if records[0].BasisID == records[1].BasisID {
		t.Fatalf("requeue reused the Decision Basis: %+v", records)
	}
	kinds := []string{records[0].Kind, records[1].Kind}
	if !slices.Contains(kinds, "no_case") || !slices.Contains(kinds, "unclassified") {
		t.Fatalf("records = %+v", records)
	}
	await(t, func() bool {
		return !analysisJob("queued") && !analysisJob("running") && !analysisJob("needs_attention")
	})
	api.call("POST", "/mail/"+alpha+"/analyze", `{}`, 409, nil) // Already analyzed for this revision and Registry.
}
