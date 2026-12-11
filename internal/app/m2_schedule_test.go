package app_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/codexstub"
	"github.com/cyljacky02/fumeki/internal/jobs"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
)

// TARGETED (stories 1, 10, 17, 30): the scheduler polls on the configured
// interval and reconciles on its cadence, driven by the injected clock;
// overlapping rounds and repeated manual requests are deduplicated; sync
// settings are bounded and audited.
func TestTARGETEDSchedulerCadenceAndSettings(t *testing.T) {
	h, g := graphHarness(t)
	g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	var settings mailsync.Settings
	h.api.call("GET", "/mail/sync-config", "", 200, &settings)
	if settings.PollSeconds != 300 || settings.ReconcileSeconds != 86400 {
		t.Fatalf("default settings = %+v", settings)
	}
	h.api.call("PUT", "/mail/sync-config", `{"poll_seconds":10,"reconcile_seconds":86400}`, 400, nil)
	h.api.call("PUT", "/mail/sync-config", `{"poll_seconds":600,"reconcile_seconds":7200}`, 200, &settings)

	first := h.tick()
	if first.Poll == nil {
		t.Fatal("no baseline on the first tick")
	}
	if again := h.tick(); again.Poll != nil {
		t.Fatal("a second poll overlapped the queued round")
	}
	var manual, repeat mailsync.Round
	h.api.call("POST", "/intake", `{}`, 202, &manual)
	h.api.call("POST", "/intake", `{}`, 202, &repeat)
	if manual.ID != first.Poll.ID || repeat.ID != first.Poll.ID {
		t.Fatal("manual sync requests were not deduplicated against the active round")
	}
	if n := h.count(`SELECT count(*) FROM jobs WHERE kind='intake'`); n != 1 {
		t.Fatalf("intake jobs = %d", n)
	}
	h.startWorkers()
	h.waitRound(first.Poll.ID, "complete")

	h.clock.Advance(5 * time.Minute)
	tick := h.tick()
	if tick.Poll != nil || tick.Reconcile == nil {
		t.Fatalf("tick at 5 minutes with a 10-minute interval = %+v", tick)
	}
	h.waitRound(tick.Reconcile.ID, "complete")
	h.clock.Advance(5 * time.Minute)
	if tick = h.tick(); tick.Poll == nil || tick.Reconcile != nil {
		t.Fatalf("tick at 10 minutes = %+v", tick)
	}
	h.waitRound(tick.Poll.ID, "complete")
	h.clock.Advance(2 * time.Hour)
	if tick = h.tick(); tick.Reconcile == nil {
		t.Fatalf("no reconciliation after its 2-hour cadence: %+v", tick)
	}
	var records []struct{ Outcome, Resource string }
	h.api.call("GET", "/audit", "", 200, &records)
	found := false
	for _, r := range records {
		found = found || (r.Resource == "mail-sync-config" && r.Outcome == "changed")
	}
	if !found {
		t.Fatal("settings change not audited")
	}
}

// TARGETED (A05 independent processing): with Codex hanging mid-analysis,
// recurring polls, evidence fetch and reconciliation keep completing, and
// System Health separates healthy sync from the analysis backlog.
func TestTARGETEDCodexHangDoesNotStallMailSync(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "signed-in")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(t.TempDir(), "release")
	stub := codexstub.Write(t, t.TempDir(), codexstub.Scenario{Version: "codex-cli 0.0.0-stub", LoginMarkerPath: marker, WaitForFile: release})
	g := mailsynctest.NewFakeGraph()
	h := newHarnessRunner(t, newGraphSource(g), newClock(), stub)
	g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	h.startWorkers()
	defer os.WriteFile(release, nil, 0o600)
	h.waitRound(h.tick().Poll.ID, "complete")
	a := h.evidenceReady("A")
	h.api.call("POST", "/registry", `{"systems":[{"name":"Billing","primary_owner":{"name":"Alice"}}]}`, 201, nil)
	h.api.call("POST", "/mail/"+a.Item.ID+"/analyze", `{}`, 202, nil)
	awaitFor(t, 10*time.Second, func() bool {
		return h.count(`SELECT count(*) FROM jobs WHERE kind='analysis' AND state='running'`) == 1
	})

	// The first scheduled reconciliation follows the baseline.
	h.clock.Advance(time.Minute)
	h.waitRound(h.tick().Reconcile.ID, "complete")
	for i, id := range []string{"B", "C"} {
		g.Add(graphMail(id, "inbox", h.clock.Now()))
		h.clock.Advance(5 * time.Minute)
		tick := h.tick()
		if r := h.waitRound(tick.Poll.ID, "complete"); r.Added != 1 || tick.Reconcile != nil {
			t.Fatalf("poll %d while Codex hangs = %+v (reconcile %v)", i, r, tick.Reconcile)
		}
		h.evidenceReady(id)
	}
	var rec mailsync.Round
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &rec)
	if r := h.waitRound(rec.ID, "complete"); r.Matched != 3 {
		t.Fatalf("reconciliation while Codex hangs = %+v", r)
	}
	health := h.health()
	if health.Sync.Incomplete || len(health.Sync.Warnings) != 0 || health.Sync.Folders[0].Stale {
		t.Fatalf("sync health while Codex hangs = %+v", health.Sync)
	}
	var analysis *jobs.KindBacklog
	for i := range health.Backlog.Kinds {
		if health.Backlog.Kinds[i].Kind == "analysis" {
			analysis = &health.Backlog.Kinds[i]
		}
	}
	if analysis == nil || analysis.Running != 1 {
		t.Fatalf("processing backlog = %+v", health.Backlog)
	}
	if health.Boundary.SourceMode != mailsync.SyncModeGraphDelta || len(health.Boundary.FolderIDs) != 1 || health.Boundary.Unobservable == "" {
		t.Fatalf("observation boundary = %+v", health.Boundary)
	}
}
