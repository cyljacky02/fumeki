package app_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
)

func (h *harness) lastComplete(folder string) string {
	h.t.Helper()
	var at string
	if err := h.db.Read.QueryRow(`SELECT last_complete_at FROM mail_sync_checkpoints WHERE folder_id=? ORDER BY rowid DESC LIMIT 1`, folder).Scan(&at); err != nil {
		h.t.Fatal(err)
	}
	return at
}

// TARGETED (P07, story 3): a folder-local transient failure gets its own
// durable retry state; the healthy folder still advances its checkpoint
// within the same round, and the failing folder resumes after its backoff.
func TestTARGETEDFolderLocalRetryDoesNotStallHealthyFolder(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	g.Add(graphMail("A", "inbox", now.Add(-time.Hour)))
	g.Add(graphMail("B", "archive", now.Add(-time.Hour)))
	h.setScope(7, "inbox", "archive")
	if _, err := h.runRound(h.tick().Poll.ID); err != nil {
		t.Fatal(err)
	}
	before := h.lastComplete("archive")
	inboxBefore := h.lastComplete("inbox")

	g.Faults = []*mailsynctest.Fault{{Match: "/inbox/messages/delta", Status: 503, Times: 2}}
	g.Add(graphMail("C", "archive", now))
	h.clock.Advance(5 * time.Minute)
	poll := h.tick().Poll
	_, err := h.runRound(poll.ID)
	var backoff *mailsync.FolderBackoffError
	if !errors.As(err, &backoff) || backoff.RetryAfter <= 0 {
		t.Fatalf("round with a failing folder = %v, want a folder backoff", err)
	}
	if h.lastComplete("archive") == before || h.count(`SELECT count(*) FROM mailbox_items WHERE immutable_id='C'`) != 1 {
		t.Fatal("healthy folder did not advance while another folder was failing")
	}
	if h.lastComplete("inbox") != inboxBefore {
		t.Fatal("failing folder's checkpoint moved")
	}
	var retryAt string
	var attempts int
	if err := h.db.Read.QueryRow(`SELECT retry_at,attempts FROM mail_folder_progress WHERE round_id=? AND folder_id='inbox'`, poll.ID).Scan(&retryAt, &attempts); err != nil || retryAt == "" || attempts != 1 {
		t.Fatalf("failing folder retry state = %q/%d, %v", retryAt, attempts, err)
	}
	// Before its retry time the failing folder is not retried (no busy loop).
	requests := g.Count("/inbox/messages/delta")
	if _, err := h.runRound(poll.ID); err == nil || g.Count("/inbox/messages/delta") != requests {
		t.Fatalf("folder retried before its retry time: %v", err)
	}
	h.clock.Advance(time.Minute)
	if _, err := h.runRound(poll.ID); err == nil {
		t.Fatal("second transient failure not reported")
	}
	h.clock.Advance(5 * time.Minute)
	if r, err := h.runRound(poll.ID); err != nil || r.State != "complete" || h.lastComplete("inbox") == inboxBefore {
		t.Fatalf("failing folder did not resume: %+v, %v", r, err)
	}
}

// TARGETED (P01, stories 33-35): a reconciliation that covers only the
// in-window part of an older gap resolves just that part; the unobserved
// remainder stays an open (historical) gap, so SyncCoverage never certifies
// it, while it no longer raises the current-boundary warning.
func TestTARGETEDPartialGapCoverageIsNotCertified(t *testing.T) {
	h, g := graphHarness(t)
	t0 := h.clock.Now()
	g.Add(graphMail("A", "inbox", t0.Add(-time.Hour)))
	locked := &mailsynctest.GraphItem{ID: "Locked", Folder: "inbox", Subject: "locked", Sender: requester, MessageID: "<locked@example.invalid>",
		Received: t0.Add(-time.Hour), Sent: t0.Add(-time.Hour), Body: "x", HiddenFromDelta: true, Forbidden: true}
	g.Add(locked)
	h.setScope(7, "inbox")
	if _, err := h.runRound(h.tick().Poll.ID); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Minute)
	rec := h.tick().Reconcile
	if r, err := h.runRound(rec.ID); err != nil || r.Unresolved != 1 {
		t.Fatalf("reconcile with an inaccessible item = %+v, %v", r, err)
	}
	var gaps []mailsync.Gap
	h.api.call("GET", "/mail/gaps", "", 200, &gaps)
	if len(gaps) != 1 || gaps[0].Kind != "reconcile_unresolved" {
		t.Fatalf("gaps = %+v", gaps)
	}
	original := gaps[0]
	// Three days later the item is accessible; the scheduled reconciliation
	// covers today's rolling window, which starts after the gap began.
	locked.Forbidden = false
	h.clock.Advance(3 * 24 * time.Hour)
	for _, tick := range []mailsync.TickResult{h.tick()} {
		if tick.Poll != nil {
			h.runRound(tick.Poll.ID)
		}
		if tick.Reconcile == nil {
			t.Fatal("no scheduled reconciliation")
		}
		if r, err := h.runRound(tick.Reconcile.ID); err != nil || r.Unresolved != 0 {
			t.Fatalf("second reconcile = %+v, %v", r, err)
		}
	}
	windowStart := h.clock.Now().AddDate(0, 0, -7)
	coverage := func(start, end time.Time) string {
		var c mailsync.Coverage
		h.api.call("GET", fmt.Sprintf("/mail/coverage?start=%s&end=%s&known_at=%s", start.Format(time.RFC3339), end.Format(time.RFC3339), h.clock.Now().Add(time.Second).Format(time.RFC3339)), "", 200, &c)
		return c.Status
	}
	if s := coverage(original.Start.Add(time.Hour), windowStart.Add(-time.Hour)); s != mailsync.CoveragePartial {
		t.Fatalf("unverified older span reported %s", s)
	}
	if s := coverage(windowStart.Add(time.Hour), h.clock.Now().Add(-time.Hour)); s != mailsync.CoverageCovered && s != mailsync.CoverageUnknown {
		t.Fatalf("verified span reported %s", s)
	}
	h.api.call("GET", "/mail/gaps", "", 200, &gaps)
	var resolved, remainder int
	for _, gap := range gaps {
		switch {
		case gap.ID == original.ID && gap.ResolvedAt != nil:
			resolved++
		case gap.ID != original.ID && gap.ResolvedAt == nil && gap.End != nil && !gap.End.After(windowStart.Add(time.Second)) && gap.Start.Equal(original.Start):
			remainder++
		}
	}
	if resolved != 1 || remainder != 1 {
		t.Fatalf("gap history = %+v", gaps)
	}
	health := h.health()
	if len(health.Sync.OpenGaps) != 0 || len(health.Sync.HistoricalGaps) != 1 {
		t.Fatalf("health gaps: open %+v historical %+v", health.Sync.OpenGaps, health.Sync.HistoricalGaps)
	}
	// A historical remainder must not suppress a new gap of the same kind
	// (final review finding 1): a new inaccessible item opens a new gap.
	g.Add(&mailsynctest.GraphItem{ID: "Locked2", Folder: "inbox", Subject: "locked2", Sender: requester, MessageID: "<locked2@example.invalid>",
		Received: h.clock.Now().Add(-time.Hour), Sent: h.clock.Now().Add(-time.Hour), Body: "x", HiddenFromDelta: true, Forbidden: true})
	var rec3 mailsync.Round
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &rec3)
	if r, err := h.runRound(rec3.ID); err != nil || r.Unresolved != 1 {
		t.Fatalf("third reconcile = %+v, %v", r, err)
	}
	health = h.health()
	if len(health.Sync.OpenGaps) != 1 || health.Sync.Coverage.Status == mailsync.CoverageCovered {
		t.Fatalf("new gap suppressed by a historical remainder: open %+v coverage %s", health.Sync.OpenGaps, health.Sync.Coverage.Status)
	}
}

// TARGETED (P02, stories 11/14/32): a reconciliation that compared sets
// before a concurrent poll committed must not apply stale conclusions:
// (a) it never removes a membership the poll re-observed after the
// comparison; (b) it never overwrites item fields the poll committed after
// the reconciliation fetched older metadata. Deterministic barriers, no sleeps.
func TestTARGETEDReconcileDoesNotCommitStaleObservations(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	x := g.Add(graphMail("X", "inbox", now.Add(-time.Hour)))
	h.setScope(7, "inbox")
	if _, err := h.runRound(h.tick().Poll.ID); err != nil {
		t.Fatal(err)
	}
	// M1 and M2 are missing locally (delta never reported them), so the
	// reconciliation fetches them one by one after its comparison.
	m1 := g.Add(&mailsynctest.GraphItem{ID: "M1", Folder: "inbox", Subject: "old subject", Sender: requester, MessageID: "<m1@example.invalid>", Received: now, Sent: now, Body: "m1", HiddenFromDelta: true})
	g.Add(&mailsynctest.GraphItem{ID: "M2", Folder: "inbox", Subject: "m2", Sender: requester, MessageID: "<m2@example.invalid>", Received: now, Sent: now, Body: "m2", HiddenFromDelta: true})
	x.HiddenFromList = true // the listing misses X: X looks removed
	h.clock.Advance(time.Minute)
	rec := h.tick().Reconcile
	release, paused := make(chan struct{}), make(chan struct{})
	g.BeforeRequest = func(path string) {
		if path == "/v1.0/me/messages/M2" {
			g.BeforeRequest = nil
			close(paused)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() { _, err := h.runRound(rec.ID); done <- err }()
	<-paused // compared, fetched M1 ("old subject"), not yet committed
	// A poll now observes X again and a newer M1.
	x.HiddenFromList = false
	m1.HiddenFromDelta, m1.Subject = false, "new subject"
	g.Touch("X")
	g.Touch("M1")
	h.clock.Advance(time.Minute)
	h.clock.Advance(5 * time.Minute)
	poll := h.tick().Poll
	if r, err := h.runRound(poll.ID); err != nil || r.State != "complete" {
		t.Fatalf("concurrent poll = %+v, %v", r, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var removed string
	if err := h.db.Read.QueryRow(`SELECT f.removed_at FROM mail_folder_memberships f JOIN mailbox_items m ON m.id=f.item_id WHERE m.immutable_id='X'`).Scan(&removed); err != nil || removed != "" {
		t.Fatalf("stale reconciliation removed a re-observed membership (removed_at=%q, %v)", removed, err)
	}
	var subject string
	if err := h.db.Read.QueryRow(`SELECT subject FROM mailbox_items WHERE immutable_id='M1'`).Scan(&subject); err != nil || subject != "new subject" {
		t.Fatalf("stale reconciliation overwrote newer item state: %q, %v", subject, err)
	}
}

// TARGETED (P05, stories 15/18, Q70): Inbox and custom folders use
// received time, Sent Items uses sent time, everywhere: candidates, body
// fetch, reconciliation enumeration and window state. Messages whose two
// timestamps fall on opposite sides of the cutoff prove the rule.
func TestTARGETEDFolderSpecificObservationBoundary(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	in, out := now.Add(-24*time.Hour), now.Add(-10*24*time.Hour)
	mk := func(id, folder string, received, sent time.Time) {
		g.Add(&mailsynctest.GraphItem{ID: id, Folder: folder, Subject: id, Sender: requester, MessageID: "<" + id + "@example.invalid>", Received: received, Sent: sent, Body: "body " + id})
	}
	mk("InboxRecvIn", "inbox", in, out)     // inside: received counts
	mk("SentSentIn", "sentitems", in, in)   // inside (received >= sent always holds)
	mk("SentSentOut", "sentitems", in, out) // outside although received is inside
	h.setScope(7, "inbox", "sentitems")
	var scope mailsync.Scope
	h.api.call("GET", "/scope", "", 200, &scope)
	if scope.EventFields["sentitems"] != "sent" || scope.EventFields["inbox"] != "received" {
		t.Fatalf("folder policy = %+v", scope.EventFields)
	}
	h.startWorkers()
	h.waitRound(h.tick().Poll.ID, "complete")
	h.evidenceReady("InboxRecvIn")
	h.evidenceReady("SentSentIn")
	var detail evidence.Detail
	h.api.call("GET", "/mail/"+h.itemID("SentSentOut"), "", 200, &detail)
	if detail.Item.Candidate || detail.Item.Reason != "outside_window" {
		t.Fatalf("Sent Items message sent before the window = %+v", detail.Item)
	}
	h.api.call("POST", "/mail/"+h.itemID("SentSentOut")+"/body", `{}`, 409, nil)
	if n := g.Count("/sentitems/messages/SentSentOut"); n != 0 {
		t.Fatalf("an out-of-boundary body was requested %d times", n)
	}
	// Reconciliation enumerates Sent Items by sent time; the out-of-window
	// item is neither missing nor removed.
	h.clock.Advance(time.Minute)
	if r := h.waitRound(h.tick().Reconcile.ID, "complete"); r.Matched != 2 || r.Removed != 0 || r.Missing != 0 {
		t.Fatalf("reconciliation = %+v", r)
	}
	if !strings.Contains(strings.Join(g.Requests, "\n"), "/sentitems/messages?%24filter=sentDateTime+ge") {
		t.Fatal("Sent Items enumeration did not filter on sentDateTime")
	}
	var state string
	if err := h.db.Read.QueryRow(`SELECT window_state FROM mail_folder_memberships WHERE item_id=?`, h.itemID("SentSentOut")).Scan(&state); err != nil || state != "outside_window" {
		t.Fatalf("window state = %q, %v", state, err)
	}
}

// TARGETED (P08, story 30): a manual reconciliation for a different date
// range is queued as its own round; identical requests deduplicate.
func TestTARGETEDReconcileDedupRespectsRange(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	g.Add(graphMail("A", "inbox", now.Add(-time.Hour)))
	h.setScope(7, "inbox")
	body := func(from, to time.Duration) string {
		return fmt.Sprintf(`{"start":%q,"end":%q}`, now.Add(-from).Format(time.RFC3339), now.Add(-to).Format(time.RFC3339))
	}
	var narrow, same, disjoint, rolling, rollingAgain mailsync.Round
	h.api.call("POST", "/mail/reconcile", body(72*time.Hour, 48*time.Hour), 202, &narrow)
	h.api.call("POST", "/mail/reconcile", body(72*time.Hour, 48*time.Hour), 202, &same)
	h.api.call("POST", "/mail/reconcile", body(144*time.Hour, 120*time.Hour), 202, &disjoint)
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &rolling)
	h.clock.Advance(time.Minute)
	h.api.call("POST", "/mail/reconcile", `{}`, 202, &rollingAgain)
	if same.ID != narrow.ID {
		t.Fatal("identical reconciliation requests were not deduplicated")
	}
	if disjoint.ID == narrow.ID || rolling.ID == narrow.ID || rolling.ID == disjoint.ID {
		t.Fatalf("a different range reused another round: narrow %s disjoint %s rolling %s", narrow.ID, disjoint.ID, rolling.ID)
	}
	if rollingAgain.ID != rolling.ID {
		t.Fatal("repeated rolling-window reconciliation was not deduplicated")
	}
	if !disjoint.WindowStart.Equal(now.Add(-144 * time.Hour).Truncate(time.Second)) {
		t.Fatalf("disjoint window = %v", disjoint.WindowStart)
	}
}

// TARGETED (P09, story 37): after a 401 the scheduler pauses automatic polls
// (no loop); re-authentication (setup -reauth needs the instance lock, so
// it always happens across a restart) resumes from the saved checkpoint on
// the first tick, with no manual Sync and no rebaseline.
func TestTARGETEDReauthResumesFromCheckpointAfterRestart(t *testing.T) {
	h, g := graphHarness(t)
	g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	if _, err := h.runRound(h.tick().Poll.ID); err != nil {
		t.Fatal(err)
	}
	cursor, generation, _ := h.checkpoint("inbox")
	g.Faults = []*mailsynctest.Fault{{Match: "/messages/delta", Status: 401, Times: 1}}
	h.clock.Advance(5 * time.Minute)
	if _, err := h.runRound(h.tick().Poll.ID); err == nil {
		t.Fatal("401 did not block")
	}
	h.clock.Advance(10 * time.Minute)
	if tick := h.tick(); tick.Paused != "reauth_required" || tick.Poll != nil {
		t.Fatalf("tick after 401 = %+v", tick)
	}
	// The operator re-authenticates (restart with refreshed credentials).
	h.restart()
	h.clock.Advance(time.Second)
	g.Add(graphMail("B", "inbox", h.clock.Now()))
	tick := h.tick()
	if tick.Poll == nil || tick.Poll.Kind != mailsync.RoundPoll {
		t.Fatalf("first tick after re-authentication = %+v", tick)
	}
	if r, err := h.runRound(tick.Poll.ID); err != nil || r.Added != 1 {
		t.Fatalf("resumed poll = %+v, %v", r, err)
	}
	if c, gen, _ := h.checkpoint("inbox"); gen != generation || c == cursor {
		t.Fatalf("resume did not continue from the checkpoint (gen %d->%d)", generation, gen)
	}
}

// TARGETED (P04 a, stories 22-24): evidence is never committed against a
// stale business observation. A business change upstream between the
// metadata commit and the body fetch is rejected (no revision under the old
// fingerprint); the next poll's new fingerprint then yields the revision. A
// metadata-only change (read/unread) does not block evidence.
func TestTARGETEDEvidenceNeverCommitsAgainstStaleObservation(t *testing.T) {
	h, g := graphHarness(t)
	it := g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	g.Add(graphMail("B", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	if _, err := h.runRound(h.tick().Poll.ID); err != nil {
		t.Fatal(err)
	}
	item := func(id string) mailsync.Item {
		d, err := h.app.Mail.Item(t.Context(), access.Operator(), h.itemID(id))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// Metadata-only change before the fetch: evidence proceeds.
	g.Touch("B")
	b := item("B")
	if _, err := h.app.Evidence.Process(t.Context(), access.System(), evidence.Input{ItemID: b.ID, Fingerprint: b.Fingerprint}); err != nil {
		t.Fatalf("read/unread change blocked evidence: %v", err)
	}
	// Business change before the fetch: no revision under the old fingerprint.
	a := item("A")
	it.Subject, it.Body = "Edited subject", "edited body"
	g.Touch("A")
	if _, err := h.app.Evidence.Process(t.Context(), access.System(), evidence.Input{ItemID: a.ID, Fingerprint: a.Fingerprint}); !errors.Is(err, evidence.ErrStale) {
		t.Fatalf("stale observation = %v, want ErrStale", err)
	}
	if n := h.count(`SELECT count(*) FROM evidence_revisions WHERE item_id=?`, a.ID); n != 0 {
		t.Fatalf("%d revision(s) committed against a stale observation", n)
	}
	h.clock.Advance(5 * time.Minute)
	if _, err := h.runRound(h.tick().Poll.ID); err != nil {
		t.Fatal(err)
	}
	fresh := item("A")
	if fresh.Fingerprint == a.Fingerprint {
		t.Fatal("business change did not change the fingerprint")
	}
	d, err := h.app.Evidence.Process(t.Context(), access.System(), evidence.Input{ItemID: fresh.ID, Fingerprint: fresh.Fingerprint})
	if err != nil || d.Revision == nil || *d.Revision.Subject != "Edited subject" || !strings.Contains(d.Revision.BodyText, "edited body") {
		t.Fatalf("revision after the change = %+v, %v", d.Revision, err)
	}
}

// TARGETED (final review 6): a store without a Sent Items folder (for
// example a PST archive) can still be scoped; every folder uses received
// time. Other lookup failures still fail closed.
func TestTARGETEDStoreWithoutSentItemsCanBeScoped(t *testing.T) {
	h, g := graphHarness(t)
	g.SentFolder = ""
	h.setScope(7, "inbox")
	var scope mailsync.Scope
	h.api.call("GET", "/scope", "", 200, &scope)
	if scope.EventFields["inbox"] != "received" {
		t.Fatalf("folder policy = %+v", scope.EventFields)
	}
	g.SentFolder = "sentitems"
	g.Faults = []*mailsynctest.Fault{{Match: "/mailFolders/sentitems", Status: 503, Times: 1}}
	h.api.call("POST", "/scope", `{"folder_ids":["inbox"],"days":3}`, 503, nil)
}

// TARGETED (final spec review 1, stories 36/41): a folder whose transient
// faults exhaust the round's folder retries is not blocked for scheduled
// polls; once the fault clears, the next scheduled poll recovers it and
// resolves its gap without operator action.
func TestTARGETEDTransientFolderExhaustionRecoversAutomatically(t *testing.T) {
	h, g := graphHarness(t)
	g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	if _, err := h.runRound(h.tick().Poll.ID); err != nil {
		t.Fatal(err)
	}
	g.Faults = []*mailsynctest.Fault{{Match: "/inbox/messages/delta", Status: 503, Times: 5}}
	h.clock.Advance(5 * time.Minute)
	poll := h.tick().Poll
	for range 10 {
		if r, _ := h.runRound(poll.ID); r.State == "blocked" {
			break
		}
		h.clock.Advance(20 * time.Minute)
	}
	if _, _, state := h.checkpoint("inbox"); state == "blocked" {
		t.Fatal("transient exhaustion blocked the folder for scheduled polls")
	}
	if gaps := h.health().Sync.OpenGaps; len(gaps) != 1 || gaps[0].Kind != "folder_unavailable" {
		t.Fatalf("gaps after exhaustion = %+v", gaps)
	}
	g.Add(graphMail("B", "inbox", h.clock.Now()))
	h.clock.Advance(10 * time.Minute)
	next := h.tick().Poll
	if next == nil {
		t.Fatal("scheduled poll skipped the transiently failing folder")
	}
	if r, err := h.runRound(next.ID); err != nil || r.Added != 1 {
		t.Fatalf("recovery poll = %+v, %v", r, err)
	}
	if gaps := h.health().Sync.OpenGaps; len(gaps) != 0 {
		t.Fatalf("gap not resolved after recovery: %+v", gaps)
	}
}
