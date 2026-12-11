package app_test

import (
	"errors"
	"testing"
	"time"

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
	var failure *mailsync.Failure
	if !errors.As(err, &failure) || !failure.Retryable() {
		t.Fatalf("round with a failing folder = %v, want a retryable failure", err)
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
