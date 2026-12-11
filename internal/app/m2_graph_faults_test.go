package app_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
)

func (h *harness) checkpoint(folder string) (cursor string, generation int, state string) {
	h.t.Helper()
	if err := h.db.Read.QueryRow(`SELECT cursor,generation,state FROM mail_sync_checkpoints WHERE folder_id=? ORDER BY rowid DESC LIMIT 1`, folder).Scan(&cursor, &generation, &state); err != nil {
		h.t.Fatal(err)
	}
	return
}

// TARGETED (A05, delegated Graph): transient 503 backs off and recovers;
// 401 pauses automatic polling without losing the checkpoint; 403 blocks
// only the denied folder; 410 bumps the generation, opens a Sync Gap and
// triggers reconciliation; an offline interval is a gap only when catch-up
// cannot vouch for it; SyncCoverage reports covered, partial and unknown
// as of a cutoff.
func TestTARGETEDGraphFaultsRebaselineOfflineAndCoverage(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	g.Add(graphMail("A", "inbox", now.Add(-2*time.Hour)))
	g.Add(graphMail("B", "archive", now.Add(-2*time.Hour)))
	h.setScope(7, "inbox", "archive")
	beforeBaseline := h.clock.Now()
	var coverage mailsync.Coverage
	coverageAt := func(start, end, knownAt time.Time) mailsync.Coverage {
		coverage = mailsync.Coverage{}
		h.api.call("GET", fmt.Sprintf("/mail/coverage?start=%s&end=%s&known_at=%s", start.Format(time.RFC3339), end.Format(time.RFC3339), knownAt.Format(time.RFC3339)), "", 200, &coverage)
		return coverage
	}
	h.startWorkers()
	h.waitRound(h.tick().Poll.ID, "complete")
	h.clock.Advance(time.Minute)
	h.waitRound(h.tick().Reconcile.ID, "complete")
	if c := coverageAt(beforeBaseline.Add(-6*24*time.Hour), beforeBaseline.Add(-time.Hour), h.clock.Now()); c.Status != mailsync.CoverageCovered {
		t.Fatalf("coverage after baseline = %+v", c)
	}
	if c := coverageAt(beforeBaseline.Add(-6*24*time.Hour), beforeBaseline.Add(-time.Hour), beforeBaseline); c.Status != mailsync.CoverageUnknown {
		t.Fatalf("coverage known before the baseline = %+v", c)
	}

	// 503 without Retry-After: retry_wait with capped jittered backoff.
	g.Faults = []*mailsynctest.Fault{{Match: "/inbox/messages/delta", Status: 503, Times: 1}}
	h.clock.Advance(5 * time.Minute)
	poll := h.tick().Poll
	h.waitRound(poll.ID, "retry_wait")
	var available int64
	awaitFor(t, 10*time.Second, func() bool {
		return h.db.Read.QueryRow(`SELECT available_at FROM jobs WHERE kind='intake' AND job_key=? AND state='retry_wait'`, poll.ID).Scan(&available) == nil
	})
	// The failing folder backs off on its own (first step 30 s, capped).
	if wait := time.UnixMilli(available).Sub(h.clock.Now()); wait <= 0 || wait > 31*time.Second {
		t.Fatalf("backoff after first 503 = %v, want (0,31s]", wait)
	}
	h.clock.Advance(31 * time.Second)
	h.waitRound(poll.ID, "complete")

	// 401: blocked reauth_required; automatic polling pauses; checkpoint kept.
	cursor, generation, _ := h.checkpoint("inbox")
	g.Faults = []*mailsynctest.Fault{{Match: "/messages/delta", Status: 401, Times: 1}}
	h.clock.Advance(5 * time.Minute)
	poll = h.tick().Poll
	if r := h.waitRound(poll.ID, "blocked"); r.Reason != "reauth_required" {
		t.Fatalf("401 round = %+v", r)
	}
	h.clock.Advance(10 * time.Minute)
	if tick := h.tick(); tick.Poll != nil || tick.Paused != "reauth_required" {
		t.Fatalf("tick while reauth is required = %+v", tick)
	}
	if c, gen, _ := h.checkpoint("inbox"); c != cursor || gen != generation {
		t.Fatal("401 discarded the checkpoint")
	}
	if h.health().Sync.Paused != "reauth_required" {
		t.Fatal("health does not show the reauth pause")
	}
	var manual mailsync.Round
	h.api.call("POST", "/intake", `{}`, 202, &manual) // the operator signed in again
	if r := h.waitRound(manual.ID, "complete"); r.Kind != mailsync.RoundPoll {
		t.Fatalf("manual sync after reauth = %+v (must resume from the deltaLink, not rebaseline)", r)
	}

	// 403 on one folder: that folder is blocked with a gap, the other syncs.
	g.Faults = []*mailsynctest.Fault{{Match: "/archive/messages/delta", Status: 403, Times: 100}}
	g.Add(graphMail("C", "inbox", h.clock.Now()))
	h.clock.Advance(5 * time.Minute)
	poll = h.tick().Poll
	if r := h.waitRound(poll.ID, "blocked"); r.Reason != "permission_denied" || r.Added != 1 {
		t.Fatalf("403 round = %+v", r)
	}
	if _, _, state := h.checkpoint("archive"); state != "blocked" {
		t.Fatalf("archive checkpoint state = %s", state)
	}
	h.clock.Advance(5 * time.Minute)
	denied := g.Count("/archive/messages/delta")
	poll = h.tick().Poll
	h.waitRound(poll.ID, "complete")
	if g.Count("/archive/messages/delta") != denied {
		t.Fatal("scheduled poll retried the denied folder in a loop")
	}
	g.Faults = nil
	h.api.call("POST", "/intake", `{}`, 202, &manual)
	h.waitRound(manual.ID, "complete")
	if gaps := h.health().Sync.OpenGaps; len(gaps) != 0 {
		t.Fatalf("permission gap not resolved after the folder recovered: %+v", gaps)
	}

	// 410 shortly after the last sync: generation bump, gap, rebaseline and
	// reconciliation, which resolves the gap.
	_, generation, _ = h.checkpoint("inbox")
	g.ExpireDeltaTokens()
	h.clock.Advance(5 * time.Minute)
	h.stop() // hold the follow-up reconciliation so the open gap is observable
	h.stop = nil
	poll = h.tick().Poll
	if r, err := h.runRound(poll.ID); err != nil || r.State != "complete" {
		t.Fatalf("rebaseline round = %+v, %v", r, err)
	}
	if c := h.health().Sync.Coverage; c.Status != mailsync.CoveragePartial || len(c.Gaps) != 2 {
		t.Fatalf("coverage with open rebaseline gaps = %+v", c)
	}
	h.clock.Advance(time.Minute)
	h.startWorkers()
	if _, gen, state := h.checkpoint("inbox"); gen != generation+1 || state != "ok" {
		t.Fatalf("410 checkpoint generation %d -> %d (%s)", generation, gen, state)
	}
	var gaps []mailsync.Gap
	h.api.call("GET", "/mail/gaps", "", 200, &gaps)
	kinds := map[string]int{}
	for _, gap := range gaps {
		kinds[gap.Kind]++
	}
	if kinds["rebaseline_410"] != 2 {
		t.Fatalf("410 gaps = %+v", gaps)
	}
	awaitFor(t, 10*time.Second, func() bool { return len(h.health().Sync.OpenGaps) == 0 })
	h.api.call("GET", "/mail/gaps", "", 200, &gaps)
	var rebaselineGap mailsync.Gap
	for _, gap := range gaps {
		if gap.Kind == "rebaseline_410" && gap.FolderID == "inbox" {
			rebaselineGap = gap
		}
	}
	if rebaselineGap.ResolvedAt == nil || rebaselineGap.End == nil {
		t.Fatalf("rebaseline gap unresolved: %+v", rebaselineGap)
	}
	// As of the moment the gap opened, the interval was only partially
	// covered; after resolution it is covered.
	start, end := rebaselineGap.Start.Add(-time.Hour), *rebaselineGap.End
	if c := coverageAt(start, end, rebaselineGap.OpenedAt.Add(time.Second)); c.Status != mailsync.CoveragePartial {
		t.Fatalf("coverage while the gap was open = %+v", c)
	}
	if c := coverageAt(start, end, h.clock.Now().Add(time.Second)); c.Status != mailsync.CoverageCovered {
		t.Fatalf("coverage after resolution = %+v", c)
	}

	// Process offline for two hours with a valid cursor: catch-up vouches.
	h.clock.Advance(2 * time.Hour)
	h.waitRound(h.tick().Poll.ID, "complete")
	if gaps := h.health().Sync.OpenGaps; len(gaps) != 0 {
		t.Fatalf("offline interval with a valid cursor opened gaps %+v", gaps)
	}
	// The same interval with an expired cursor cannot be vouched for.
	h.clock.Advance(2 * time.Hour)
	g.ExpireDeltaTokens()
	h.waitRound(h.tick().Poll.ID, "complete")
	h.api.call("GET", "/mail/gaps", "", 200, &gaps)
	if gaps[0].Kind != "offline_unverifiable" {
		t.Fatalf("expired cursor after a long offline interval opened %+v", gaps[0])
	}
	awaitFor(t, 10*time.Second, func() bool { return len(h.health().Sync.OpenGaps) == 0 })
}

// TARGETED (A03 writer ownership): a Backfill running concurrently with a
// poll on the same folder never moves the checkpoint, delta cursor or
// generation; only the poll advances them, and no item is duplicated.
func TestTARGETEDBackfillConcurrentWithPollOwnsNoCheckpoint(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	g.Add(graphMail("A", "inbox", now.Add(-time.Hour)))
	g.Add(graphMail("Old", "inbox", now.Add(-20*24*time.Hour)))
	h.setScope(7, "inbox")
	baseline := h.tick().Poll
	if _, err := h.runRound(baseline.ID); err != nil {
		t.Fatal(err)
	}
	cursor, generation, _ := h.checkpoint("inbox")
	g.Add(graphMail("New", "inbox", now))
	h.clock.Advance(5 * time.Minute)
	poll := h.tick().Poll
	release, entered := make(chan struct{}), make(chan struct{})
	var once bool
	g.BeforeRequest = func(path string) {
		if strings.HasSuffix(path, "/inbox/messages/delta") && !once {
			once = true
			close(entered)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() { _, err := h.runRound(poll.ID); done <- err }()
	<-entered
	backfill, err := h.app.QueueRound(t.Context(), access.Operator(), mailsync.RoundBackfill, now.Add(-25*24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := h.runRound(backfill.ID); err != nil || r.State != "complete" || r.Added != 2 {
		t.Fatalf("backfill = %+v, %v", r, err)
	}
	if c, gen, _ := h.checkpoint("inbox"); c != cursor || gen != generation {
		t.Fatal("backfill moved the checkpoint")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if c, gen, _ := h.checkpoint("inbox"); c == cursor || gen != generation {
		t.Fatalf("poll did not advance the checkpoint (%q, %d)", c, gen)
	}
	if n := h.count(`SELECT count(*) FROM mailbox_items`); n != 3 {
		t.Fatalf("items = %d, want 3 without duplicates", n)
	}
}

// TARGETED (P03, story 43): a folder whose retries never succeed blocks
// the round and leaves the job in needs_attention with a redacted reason;
// the operator retry then reopens and really processes the round (no false
// success), and retrying the completed round is refused.
func TestTARGETEDFolderRetriesExhaustedThenOperatorRetry(t *testing.T) {
	h, g := graphHarness(t)
	g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	g.Faults = []*mailsynctest.Fault{{Match: "/messages/delta", Status: 503, Times: 1000}}
	h.startWorkers()
	first := h.tick().Poll
	var jobID int64
	awaitFor(t, 20*time.Second, func() bool {
		h.clock.Advance(20 * time.Minute)
		return h.db.Read.QueryRow(`SELECT id FROM jobs WHERE kind='intake' AND job_key=? AND state='needs_attention'`, first.ID).Scan(&jobID) == nil
	})
	if r := h.waitRound(first.ID, "blocked"); r.Reason != "unavailable" {
		t.Fatalf("round after exhausted folder retries = %+v", r)
	}
	var reason string
	if err := h.db.Read.QueryRow(`SELECT reason FROM jobs WHERE id=?`, jobID).Scan(&reason); err != nil || strings.Contains(reason, "private") || !strings.Contains(reason, "unavailable") {
		t.Fatalf("job reason %q, %v", reason, err)
	}
	g.Faults = nil
	h.api.call("POST", fmt.Sprintf("/jobs/%d/retry", jobID), `{}`, 202, nil)
	if r := h.waitRound(first.ID, "complete"); r.Added != 1 {
		t.Fatalf("retried round = %+v", r)
	}
	awaitFor(t, 10*time.Second, func() bool { return h.count(`SELECT count(*) FROM jobs WHERE id=? AND state='succeeded'`, jobID) == 1 })
	if h.lastComplete("inbox") == "" {
		t.Fatal("retried round did not advance the checkpoint")
	}
	h.api.call("POST", fmt.Sprintf("/jobs/%d/retry", jobID), `{}`, 409, nil)
	var records []struct{ Outcome, Resource string }
	h.api.call("GET", "/audit", "", 200, &records)
	audited := false
	for _, r := range records {
		audited = audited || (r.Outcome == "retried" && strings.HasPrefix(r.Resource, "job/intake/"))
	}
	if !audited {
		t.Fatal("operator retry not audited")
	}
}

// TARGETED (story 43, scheduler liveness): mailbox-wide throttling that
// outlasts the job's retries settles the round (worker_gave_up) on the next
// tick, which starts a replacement poll instead of stalling; reopening the
// old round is refused while the replacement is the active writer.
func TestTARGETEDAbandonedRoundIsReplacedNotStalled(t *testing.T) {
	h, g := graphHarness(t)
	g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	g.Faults = []*mailsynctest.Fault{{Match: "/messages/delta", Status: 429, RetryAfter: "1", Times: 1000}}
	h.startWorkers()
	first := h.tick().Poll
	var jobID int64
	awaitFor(t, 20*time.Second, func() bool {
		h.clock.Advance(20 * time.Minute)
		return h.db.Read.QueryRow(`SELECT id FROM jobs WHERE kind='intake' AND job_key=? AND state='needs_attention'`, first.ID).Scan(&jobID) == nil
	})
	g.Faults = nil
	next := h.tick()
	if r := h.waitRound(first.ID, "blocked"); r.Reason != "worker_gave_up" {
		t.Fatalf("abandoned round = %+v", r)
	}
	if next.Poll == nil || next.Poll.ID == first.ID {
		t.Fatalf("scheduler stayed behind the dead round: %+v", next)
	}
	h.api.call("POST", fmt.Sprintf("/jobs/%d/retry", jobID), `{}`, 409, nil)
	h.waitRound(next.Poll.ID, "complete")
}

// TARGETED (P03): an operator retry never reopens a round while a newer poll
// is active (single checkpoint writer) or after its scope was superseded.
func TestTARGETEDOperatorRetryRefusesUnsafeReopen(t *testing.T) {
	h, g := graphHarness(t)
	g.Add(graphMail("A", "inbox", h.clock.Now().Add(-time.Hour)))
	h.setScope(7, "inbox")
	g.Faults = []*mailsynctest.Fault{{Match: "/messages/delta", Status: 403, Times: 1}}
	blocked := h.tick().Poll
	if _, err := h.runRound(blocked.ID); err == nil {
		t.Fatal("403 round did not block")
	}
	// The job exists (queued); mark it as the worker would after a 403.
	h.exec(`UPDATE jobs SET state='needs_attention',reason='mail round blocked: permission_denied' WHERE kind='intake'`)
	var jobID int64
	if err := h.db.Read.QueryRow(`SELECT id FROM jobs WHERE job_key=?`, blocked.ID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	var newer mailsync.Round
	h.api.call("POST", "/intake", `{}`, 202, &newer)
	if newer.ID == blocked.ID {
		t.Fatal("no newer poll")
	}
	h.api.call("POST", fmt.Sprintf("/jobs/%d/retry", jobID), `{}`, 409, nil)
	h.setScope(7, "inbox", "archive")
	h.api.call("POST", fmt.Sprintf("/jobs/%d/retry", jobID), `{}`, 409, nil)
	if n := h.count(`SELECT count(*) FROM jobs WHERE id=? AND state='needs_attention'`, jobID); n != 1 {
		t.Fatal("a refused retry changed the job")
	}
}
