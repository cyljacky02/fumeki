package app_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
)

func graphHarness(t *testing.T) (*harness, *mailsynctest.FakeGraph) {
	g := mailsynctest.NewFakeGraph()
	return newHarness(t, newGraphSource(g), newClock()), g
}

func graphMail(id, folder string, at time.Time) *mailsynctest.GraphItem {
	return &mailsynctest.GraphItem{ID: id, Folder: folder, Subject: "Subject " + id, Sender: requester, MessageID: "<" + strings.ToLower(id) + "@example.invalid>",
		Received: at, Sent: at, Body: "Body of " + id}
}

func (h *harness) exec(query string) {
	h.t.Helper()
	if err := h.db.Write(h.t.Context(), func(tx *sql.Tx) error { _, err := tx.ExecContext(h.t.Context(), query); return err }); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) runRound(id string) (mailsync.Round, error) {
	return h.app.Mail.RunIntake(h.t.Context(), access.System(), id)
}

// TARGETED (A02/A03, delegated Graph): an aborted page commits nothing,
// a restart resumes from the committed nextLink, delta follows changes and
// @removed tombstones, read/unread does not refetch, a move keeps the item,
// and independent reconciliation reaches 100% match, recovers a delta miss
// and records an inaccessible item as an unresolved Sync Gap.
func TestTARGETEDGraphDeltaAtomicityMoveAndReconcile(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	for i := range 5 {
		g.Add(graphMail(fmt.Sprintf("In%d", i), "inbox", now.Add(-time.Duration(i+1)*time.Hour)))
	}
	g.Add(graphMail("Arch0", "archive", now.Add(-3*time.Hour)))
	h.setScope(7, "inbox", "archive")

	// Page atomicity: the second inbox page aborts inside its transaction.
	h.exec(`CREATE TEMP TRIGGER stop_page BEFORE UPDATE ON mail_folder_progress WHEN NEW.pages=2 BEGIN SELECT RAISE(ABORT,'targeted abort'); END`)
	baseline := h.tick().Poll
	if _, err := h.runRound(baseline.ID); err == nil {
		t.Fatal("expected the failpoint to abort the second page")
	}
	if n := h.count(`SELECT count(*) FROM mailbox_items`); n != 2 {
		t.Fatalf("items after aborted page = %d, want exactly the first committed page (2)", n)
	}
	if n := h.count(`SELECT count(*) FROM jobs WHERE kind='evidence'`); n != 2 {
		t.Fatalf("evidence jobs after aborted page = %d", n)
	}
	if n := h.count(`SELECT count(*) FROM mail_sync_checkpoints WHERE cursor<>'' OR last_complete_at<>''`); n != 0 {
		t.Fatal("checkpoint advanced before the round finished")
	}
	// A restart mid-round resumes from the committed nextLink.
	h.restart()
	initial := func() int {
		n := 0
		for _, r := range g.Requests {
			if strings.Contains(r, "/inbox/messages/delta") && !strings.Contains(r, "token") {
				n++
			}
		}
		return n
	}
	baselineRequests := initial()
	if r, err := h.runRound(baseline.ID); err != nil || r.State != "complete" {
		t.Fatalf("resumed round %+v, %v", r, err)
	}
	if initial() != baselineRequests { // inbox resumed by $skiptoken
		t.Fatalf("restart re-requested the inbox baseline")
	}
	if n := h.count(`SELECT count(*) FROM mailbox_items`); n != 6 {
		t.Fatalf("items after replay = %d, want 6 with no duplicates", n)
	}
	if n := h.count(`SELECT count(*) FROM jobs WHERE kind='evidence'`); n != 6 {
		t.Fatalf("evidence jobs after replay = %d", n)
	}
	h.startWorkers()
	awaitFor(t, 10*time.Second, func() bool {
		return h.count(`SELECT count(*) FROM jobs WHERE kind='evidence' AND state='succeeded'`) == 6
	})

	// The first reconciliation after the baseline matches the stable set.
	h.clock.Advance(time.Minute)
	first := h.tick()
	if first.Poll != nil || first.Reconcile == nil {
		t.Fatalf("tick after baseline = %+v", first)
	}
	if r := h.waitRound(first.Reconcile.ID, "complete"); r.Matched != 6 || r.Missing != 0 || r.Removed != 0 {
		t.Fatalf("first reconciliation = %+v", r)
	}

	// Delta: a read toggle, a move between selected folders and a deletion.
	inbox0 := h.itemID("In0")
	var receipt cases.Receipt
	h.api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"create","idempotency_key":"case-in1","mail_id":%q,"fields":{"title":"Track In1"},"reason":"operator confirmed"}`, h.itemID("In1")), 200, &receipt)
	var before cases.Detail
	h.api.call("GET", "/cases/"+receipt.CaseID, "", 200, &before)
	g.Touch("In2")
	g.Move("In0", "archive")
	g.Delete("In1")
	g.Add(graphMail("In5", "inbox", now))
	h.clock.Advance(5 * time.Minute)
	tick := h.tick()
	if tick.Reconcile != nil {
		t.Fatal("reconciliation started before its daily interval")
	}
	poll := h.waitRound(tick.Poll.ID, "complete")
	if poll.Kind != mailsync.RoundPoll || poll.Added != 1 || poll.Removed != 2 || poll.Updated != 0 {
		t.Fatalf("delta poll = %+v", poll)
	}
	if !strings.Contains(strings.Join(g.Requests, "\n"), "%24deltatoken=") {
		t.Fatal("poll did not follow the committed deltaLink")
	}
	if n := h.count(`SELECT count(*) FROM jobs WHERE kind='evidence'`); n != 7 {
		t.Fatalf("evidence jobs = %d, want 7 (read toggle and move must not refetch)", n)
	}
	var detail evidence.Detail
	h.api.call("GET", "/mail/"+inbox0, "", 200, &detail)
	if h.itemID("In0") != inbox0 || len(detail.Item.FolderIDs) != 1 || detail.Item.FolderIDs[0] != "archive" || detail.Revision == nil {
		t.Fatalf("moved item = %+v", detail.Item)
	}
	if n := h.count(`SELECT count(*) FROM jobs WHERE kind='exclude' AND job_key LIKE ?`, inbox0+"%"); n != 0 {
		t.Fatal("a move between selected folders recorded an exclusion")
	}
	var current cases.Detail
	h.api.call("GET", "/cases/"+receipt.CaseID, "", 200, &current)
	if current.Case.Lifecycle.Value != before.Case.Lifecycle.Value || len(current.Operations) != len(before.Operations) || len(current.Links) != 1 || current.Links[0].Mail.ID != h.itemID("In1") {
		t.Fatalf("deleted mail changed its case: %+v", current)
	}
	h.api.call("GET", "/mail/"+h.itemID("In1"), "", 200, &detail)
	if detail.Revision == nil || len(detail.Item.RemovedFolderIDs) != 1 {
		t.Fatalf("deleted mail lost evidence: %+v", detail)
	}

	// Reconciliation: stable set first.
	var rec mailsync.Round
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &rec)
	rec = h.waitRound(rec.ID, "complete")
	if rec.Matched != 6 || rec.Missing != 0 || rec.Unresolved != 0 || rec.Removed != 0 {
		t.Fatalf("stable reconciliation = %+v", rec)
	}
	// A delta miss and an inaccessible item.
	g.Add(&mailsynctest.GraphItem{ID: "Missed", Folder: "inbox", Subject: "missed", Sender: requester, MessageID: "<missed@example.invalid>", Received: now, Sent: now, Body: "x", HiddenFromDelta: true})
	g.Add(&mailsynctest.GraphItem{ID: "Locked", Folder: "inbox", Subject: "locked", Sender: requester, MessageID: "<locked@example.invalid>", Received: now, Sent: now, Body: "x", HiddenFromDelta: true, Forbidden: true})
	h.clock.Advance(5 * time.Minute)
	h.waitRound(h.tick().Poll.ID, "complete")
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &rec)
	rec = h.waitRound(rec.ID, "complete")
	if rec.Missing != 2 || rec.Unresolved != 1 || h.count(`SELECT count(*) FROM mailbox_items WHERE immutable_id='Missed'`) != 1 {
		t.Fatalf("reconciliation with a miss and an inaccessible item = %+v", rec)
	}
	health := h.health()
	if len(health.Sync.OpenGaps) != 1 || health.Sync.OpenGaps[0].Kind != "reconcile_unresolved" || !health.Sync.Incomplete || health.Sync.Coverage.Status != mailsync.CoveragePartial {
		t.Fatalf("unresolved difference not surfaced: %+v", health.Sync)
	}
}
