package app_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
)

const (
	comStore  = "0000000038A1BB1005E5101AA1BB08002B2A56C2"
	comInbox  = "00000000INBOX01"
	comSent   = "00000000SENT01"
	comOther  = "00000000OTHER01"
	requester = "requester@example.invalid"
)

func comHarness(t *testing.T) (*harness, *mailsynctest.FakeOutlook) {
	clock := newClock()
	fake := mailsynctest.NewFakeOutlook(comStore, clock.Now,
		mailsynctest.Folder{ID: comInbox, Name: "Inbox"}, mailsynctest.Folder{ID: comSent, Name: "Sent Items"}, mailsynctest.Folder{ID: comOther, Name: "Archive"})
	fake.SentFolder = comSent
	h := newHarness(t, mailsync.NewOutlookCOMWithExec(comStore, fake.Exec), clock)
	return h, fake
}

func comMail(id, folder, subject string, at time.Time) *mailsynctest.Item {
	return &mailsynctest.Item{ID: id, Folder: folder, Subject: subject, Sender: requester, MessageID: "<" + id + "@example.invalid>",
		Received: at, Sent: at, Body: "<p>" + subject + "</p>", HTML: true}
}

// TARGETED (A02/A03, Classic Outlook COM): Sync Baseline, recurring
// watermark polls, read/unread stability, stable paging under concurrent
// modification, a linked email moved between selected folders (EntryID
// changes), independent ID-set reconciliation and removal.
func TestTARGETEDCOMRecurringSyncMoveAndReconcile(t *testing.T) {
	h, fake := comHarness(t)
	now := h.clock.Now()
	fake.Add(comMail("00A", comInbox, "Order A", now.Add(-time.Hour)))
	fake.Add(comMail("00B", comInbox, "Order B", now.Add(-2*time.Hour)))
	fake.Add(comMail("00S1", comSent, "Re: Order B", now.Add(-30*time.Minute)))
	h.setScope(7, comInbox, comSent)
	h.startWorkers()

	tick := h.tick()
	if tick.Poll == nil || tick.Poll.Kind != mailsync.RoundBaseline || tick.Reconcile != nil {
		t.Fatalf("first tick = %+v, want a baseline round only", tick)
	}
	baseline := h.waitRound(tick.Poll.ID, "complete")
	if baseline.Added != 3 {
		t.Fatalf("baseline = %+v", baseline)
	}
	for _, f := range h.health().Sync.Folders {
		if f.BaselineAt == nil || f.LastCompleteAt == nil || f.State != "ok" || f.SyncMode != mailsync.SyncModeCOMWatermark {
			t.Fatalf("checkpoint after baseline = %+v", f)
		}
	}

	// Within the polling interval no poll starts; reconciliation follows the baseline.
	h.clock.Advance(time.Minute)
	tick = h.tick()
	if tick.Poll != nil || tick.Reconcile == nil {
		t.Fatalf("tick inside poll interval = %+v", tick)
	}
	rec := h.waitRound(tick.Reconcile.ID, "complete")
	if rec.Matched != 3 || rec.Missing != 0 || rec.Unresolved != 0 || rec.Removed != 0 {
		t.Fatalf("stable reconciliation = %+v, want 100%% match", rec)
	}

	// A read/unread toggle and one new email.
	awaitFor(t, 10*time.Second, func() bool {
		return h.count(`SELECT count(*) FROM jobs WHERE kind='evidence' AND state='succeeded'`) == 3
	})
	evidenceJobs := h.count(`SELECT count(*) FROM jobs WHERE kind='evidence'`)
	fake.Touch("00A")
	h.clock.Advance(5 * time.Minute)
	fake.Add(comMail("00C", comInbox, "Order C", h.clock.Now()))
	tick = h.tick()
	poll := h.waitRound(tick.Poll.ID, "complete")
	if poll.Kind != mailsync.RoundPoll || poll.Added != 1 || poll.Updated != 0 {
		t.Fatalf("poll after read toggle = %+v", poll)
	}
	if n := h.count(`SELECT count(*) FROM jobs WHERE kind='evidence'`); n != evidenceJobs+1 {
		t.Fatalf("evidence jobs = %d, want %d (read/unread must not refetch)", n, evidenceJobs+1)
	}

	// Stable paging: 120 items; between pages one seen item is modified and
	// one new item arrives. Nothing in the window may be skipped.
	base := h.clock.Now().Add(-10 * time.Minute)
	for i := range 120 {
		fake.Add(&mailsynctest.Item{ID: fmt.Sprintf("00P%03d", i), Folder: comInbox, Subject: fmt.Sprintf("Bulk %03d", i), Sender: requester,
			MessageID: fmt.Sprintf("<p%03d@example.invalid>", i), Received: base, Sent: base, Modified: base.Add(time.Duration(i) * time.Second), Body: "bulk"})
	}
	fake.BeforeSync = func(f *mailsynctest.FakeOutlook, page int) {
		if page == 2 { // the second inbox page of this round
			f.Touch("00P001")
			f.Add(comMail("00D", comInbox, "Arrived mid-round", f.Now()))
		}
	}
	h.clock.Advance(5 * time.Minute)
	tick = h.tick()
	h.waitRound(tick.Poll.ID, "complete")
	fake.BeforeSync = nil
	if n := h.count(`SELECT count(*) FROM mailbox_items WHERE subject LIKE 'Bulk %'`); n != 120 {
		t.Fatalf("bulk items = %d, want 120 (paging skipped items)", n)
	}
	if n := h.count(`SELECT count(*) FROM mailbox_items WHERE immutable_id='00D'`); n != 1 {
		t.Fatalf("mid-round arrival ingested %d times", n)
	}

	// A linked email moves Inbox -> Sent; COM gives it a new EntryID.
	a := h.itemID("00A")
	var detail evidence.Detail
	awaitFor(t, 10*time.Second, func() bool {
		h.api.call("GET", "/mail/"+a, "", 200, &detail)
		return detail.Revision != nil
	})
	var receipt cases.Receipt
	h.api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"create","idempotency_key":"case-a","mail_id":%q,"fields":{"title":"Track order A"},"reason":"operator confirmed"}`, a), 200, &receipt)
	fake.Move("00A", comSent, "00A2")
	h.clock.Advance(5 * time.Minute)
	tick = h.tick()
	h.waitRound(tick.Poll.ID, "complete")
	if n := h.count(`SELECT count(*) FROM mailbox_items WHERE internet_message_id='<00A@example.invalid>'`); n != 1 {
		t.Fatalf("moved email has %d Mailbox Items, want 1", n)
	}
	if id := h.itemID("00A2"); id != a {
		t.Fatalf("moved email rebound to %s, want %s", id, a)
	}
	h.api.call("GET", "/mail/"+a, "", 200, &detail)
	if len(detail.Item.FolderIDs) != 1 || detail.Item.FolderIDs[0] != comSent || len(detail.Item.RemovedFolderIDs) != 1 || detail.Item.RemovedFolderIDs[0] != comInbox {
		t.Fatalf("membership after move = %+v / %+v", detail.Item.FolderIDs, detail.Item.RemovedFolderIDs)
	}
	if detail.Revision == nil || !detail.Item.Candidate {
		t.Fatalf("moved email lost evidence or scope: %+v", detail)
	}
	var current cases.Detail
	h.api.call("GET", "/cases/"+receipt.CaseID, "", 200, &current)
	if len(current.Links) == 0 || current.Links[0].Mail.ID != a || current.Links[0].Mail.OutsideScope {
		t.Fatalf("case link after move = %+v", current.Links)
	}

	// An item the incremental scan misses is found by the independent
	// reconciliation enumeration.
	fake.Add(&mailsynctest.Item{ID: "00H", Folder: comInbox, Subject: "Missed by scan", Sender: requester, MessageID: "<h@example.invalid>",
		Received: h.clock.Now(), Sent: h.clock.Now(), Body: "hidden", HiddenFromScan: true})
	h.clock.Advance(5 * time.Minute)
	tick = h.tick()
	h.waitRound(tick.Poll.ID, "complete")
	if n := h.count(`SELECT count(*) FROM mailbox_items WHERE immutable_id='00H'`); n != 0 {
		t.Fatal("injected scan miss was seen by the scan")
	}
	var manual mailsync.Round
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &manual)
	manual = h.waitRound(manual.ID, "complete")
	if manual.Missing != 1 || manual.Unresolved != 0 || h.count(`SELECT count(*) FROM mailbox_items WHERE immutable_id='00H'`) != 1 {
		t.Fatalf("reconciliation did not recover the scan miss: %+v", manual)
	}

	// Removal from the folder keeps the item, its evidence and the case.
	b := h.itemID("00B")
	fake.Delete("00B")
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &manual)
	manual = h.waitRound(manual.ID, "complete")
	if manual.Removed != 1 {
		t.Fatalf("reconciliation removal = %+v", manual)
	}
	h.api.call("GET", "/mail/"+b, "", 200, &detail)
	if len(detail.Item.FolderIDs) != 0 || len(detail.Item.RemovedFolderIDs) != 1 || detail.Revision == nil || detail.Item.Candidate {
		t.Fatalf("removed item = %+v", detail)
	}
	// A deletion is also detected by the next poll's ID comparison, without
	// waiting for the daily reconciliation.
	fake.Delete("00C")
	h.clock.Advance(5 * time.Minute)
	if p := h.waitRound(h.tick().Poll.ID, "complete"); p.Removed != 1 {
		t.Fatalf("poll after deletion = %+v", p)
	}
	if gaps := h.health().Sync.OpenGaps; len(gaps) != 0 {
		t.Fatalf("unexpected open gaps %+v", gaps)
	}
}

// TARGETED (A02/A03/A05, Classic Outlook COM): Backfill never moves the
// checkpoint, ageing out is never a removal, a disconnected Outlook cache
// opens a gap that an independent reconciliation closes after reconnect,
// and a closed Outlook is a retryable unavailability.
func TestTARGETEDCOMBackfillAgeingCacheAndUnavailability(t *testing.T) {
	h, fake := comHarness(t)
	now := h.clock.Now()
	fake.Add(comMail("00W", comInbox, "Ageing soon", now.Add(-6*24*time.Hour)))
	fake.Add(comMail("00O", comInbox, "Old correspondence", now.Add(-20*24*time.Hour)))
	h.setScope(7, comInbox)
	h.startWorkers()
	h.waitRound(h.tick().Poll.ID, "complete")
	if n := h.count(`SELECT count(*) FROM mailbox_items WHERE immutable_id='00O'`); n != 0 {
		t.Fatal("baseline captured mail outside the Observation Boundary")
	}
	checkpoint := func() string {
		var c string
		if err := h.db.Read.QueryRow(`SELECT cursor||'#'||generation||'#'||last_complete_at FROM mail_sync_checkpoints`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	before := checkpoint()

	var backfill mailsync.Round
	h.api.call("POST", "/mail/backfill", fmt.Sprintf(`{"start":%q,"end":%q}`, now.Add(-25*24*time.Hour).Format(time.RFC3339), now.Add(-15*24*time.Hour).Format(time.RFC3339)), 202, &backfill)
	backfill = h.waitRound(backfill.ID, "complete")
	if backfill.Added != 1 || checkpoint() != before {
		t.Fatalf("backfill %+v moved the checkpoint %q -> %q", backfill, before, checkpoint())
	}
	var old evidence.Detail
	awaitFor(t, 10*time.Second, func() bool {
		h.api.call("GET", "/mail/"+h.itemID("00O"), "", 200, &old)
		return old.Revision != nil
	})
	if !old.Item.Candidate || !old.Item.SentAt.Equal(now.Add(-20*24*time.Hour)) {
		t.Fatalf("backfilled item = %+v", old.Item)
	}
	h.api.call("POST", "/mail/backfill", `{"start":"2020-01-01T00:00:00Z","end":"2020-02-01T00:00:00Z"}`, 400, nil)

	// Two days later the 6-day-old email ages out of the 7-day window.
	h.clock.Advance(2 * 24 * time.Hour)
	var rec mailsync.Round
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &rec)
	rec = h.waitRound(rec.ID, "complete")
	if rec.Removed != 0 {
		t.Fatalf("ageing out was recorded as removal: %+v", rec)
	}
	var state, removed string
	if err := h.db.Read.QueryRow(`SELECT window_state,removed_at FROM mail_folder_memberships WHERE item_id=?`, h.itemID("00W")).Scan(&state, &removed); err != nil || state != "outside_window" || removed != "" {
		t.Fatalf("aged item membership = %q/%q, %v", state, removed, err)
	}
	var aged evidence.Detail
	h.api.call("GET", "/mail/"+h.itemID("00W"), "", 200, &aged)
	if aged.Item.Reason != "outside_window" || len(aged.Item.FolderIDs) != 1 {
		t.Fatalf("aged item = %+v", aged.Item)
	}
	if gaps := h.health().Sync.OpenGaps; len(gaps) != 0 {
		t.Fatalf("ageing opened gaps %+v", gaps)
	}

	// Outlook works offline: the round still reads the cache but the
	// interval cannot be vouched for.
	fake.ConnectionMode = 300
	h.clock.Advance(5 * time.Minute)
	h.waitRound(h.tick().Poll.ID, "complete")
	health := h.health()
	if len(health.Sync.OpenGaps) != 1 || health.Sync.OpenGaps[0].Kind != "outlook_cache_unsynced" || !health.Sync.Incomplete {
		t.Fatalf("disconnected Outlook health = %+v", health.Sync)
	}
	fake.ConnectionMode = 800
	h.clock.Advance(5 * time.Minute)
	h.waitRound(h.tick().Poll.ID, "complete")
	awaitFor(t, 10*time.Second, func() bool { return len(h.health().Sync.OpenGaps) == 0 })
	var gaps []mailsync.Gap
	h.api.call("GET", "/mail/gaps", "", 200, &gaps)
	if len(gaps) != 1 || gaps[0].ResolvedAt == nil || gaps[0].ResolutionRoundID == "" {
		t.Fatalf("gap history = %+v", gaps)
	}
	var resolver mailsync.Round
	for _, r := range h.health().Sync.RecentRounds {
		if r.ID == gaps[0].ResolutionRoundID {
			resolver = r
		}
	}
	if resolver.Kind != mailsync.RoundReconcile || resolver.Trigger != "cache_reconnected" {
		t.Fatalf("gap resolved by %+v, want an independent reconciliation", resolver)
	}

	// Classic Outlook closed: retry_wait, then resumes once it is open.
	fake.Unavailable = true
	h.clock.Advance(5 * time.Minute)
	poll := h.tick().Poll
	h.waitRound(poll.ID, "retry_wait")
	awaitFor(t, 10*time.Second, func() bool {
		return h.count(`SELECT count(*) FROM jobs WHERE kind='intake' AND job_key=? AND state='retry_wait'`, poll.ID) == 1
	})
	fake.Unavailable = false
	h.clock.Advance(time.Minute)
	h.waitRound(poll.ID, "complete")

	// Restart: checkpoints and history survive.
	h.restart()
	h.startWorkers()
	after := h.health()
	if after.Sync.Folders[0].LastCompleteAt == nil || after.Sync.Folders[0].Generation != 1 || len(after.Sync.OpenGaps) != 0 {
		t.Fatalf("health after restart = %+v", after.Sync.Folders)
	}
	h.clock.Advance(5 * time.Minute)
	if p := h.waitRound(h.tick().Poll.ID, "complete"); p.Kind != mailsync.RoundPoll || p.Added != 0 {
		t.Fatalf("poll after restart = %+v", p)
	}
}

// TARGETED (P06, stories 19/20/25): the original moves to an unselected
// folder (its EntryID changes, so the old ID is gone) and a distinct copy
// with the same Message-ID, sender and sent time appears in a selected
// folder. The copy must stay a distinct Mailbox Item; the original keeps
// its row, evidence and case link.
func TestTARGETEDCOMCopyIsNotConflatedWithMovedOriginal(t *testing.T) {
	h, fake := comHarness(t)
	now := h.clock.Now()
	fake.Add(comMail("00X", comInbox, "Original", now.Add(-time.Hour)))
	h.setScope(7, comInbox, comSent)
	h.startWorkers()
	h.waitRound(h.tick().Poll.ID, "complete")
	x := h.itemID("00X")
	h.evidenceReady("00X")
	var receipt cases.Receipt
	h.api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"create","idempotency_key":"case-x","mail_id":%q,"fields":{"title":"Track X"},"reason":"operator confirmed"}`, x), 200, &receipt)

	h.clock.Advance(time.Minute)
	fake.Move("00X", comOther, "00X2") // original now in an unselected folder
	copyItem := comMail("00X3", comSent, "Original", now.Add(-time.Hour))
	copyItem.MessageID = "<00X@example.invalid>"
	fake.Add(copyItem) // a copy: new EntryID and new creation time
	h.clock.Advance(5 * time.Minute)
	h.waitRound(h.tick().Poll.ID, "complete")

	if id := h.itemID("00X"); id != x {
		t.Fatal("original row lost its source ID")
	}
	if id := h.itemID("00X3"); id == x {
		t.Fatal("a distinct copy was conflated with the moved original")
	}
	var current cases.Detail
	h.api.call("GET", "/cases/"+receipt.CaseID, "", 200, &current)
	if len(current.Links) != 1 || current.Links[0].Mail.ID != x {
		t.Fatalf("case link = %+v", current.Links)
	}
}

// TARGETED (story 25 fallback, final spec review 2): if a real Outlook move
// also resets CreationTime, the moved email becomes a distinct Mailbox Item
// (never conflated); the case link still resolves through the Logical Email
// to the observed copy, so it is not orphaned.
func TestTARGETEDCOMMoveWithoutProofResolvesCaseLinkThroughLogicalEmail(t *testing.T) {
	h, fake := comHarness(t)
	fake.Add(comMail("00Y", comInbox, "Order Y", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, comInbox, comSent)
	h.startWorkers()
	h.waitRound(h.tick().Poll.ID, "complete")
	y := h.itemID("00Y")
	h.evidenceReady("00Y")
	var receipt cases.Receipt
	h.api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"create","idempotency_key":"case-y","mail_id":%q,"fields":{"title":"Track Y"},"reason":"operator confirmed"}`, y), 200, &receipt)
	h.clock.Advance(5 * time.Minute)
	fake.MoveResettingCreation("00Y", comSent, "00Y2")
	h.waitRound(h.tick().Poll.ID, "complete")
	moved := h.evidenceReady("00Y2")
	if moved.Item.ID == y {
		t.Fatal("unproven move was rebound")
	}
	var original evidence.Detail
	h.api.call("GET", "/mail/"+y, "", 200, &original)
	if original.Item.Candidate || original.ObservedAs != moved.Item.ID || original.LogicalEmailID != moved.LogicalEmailID {
		t.Fatalf("original %+v does not resolve to the observed copy %s", original, moved.Item.ID)
	}
	var current cases.Detail
	h.api.call("GET", "/cases/"+receipt.CaseID, "", 200, &current)
	if len(current.Links) != 1 || current.Links[0].Mail.ID != y {
		t.Fatalf("case link = %+v", current.Links)
	}
}
