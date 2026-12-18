package app_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
)

func (h *harness) evidenceReady(sourceID string) evidence.Detail {
	h.t.Helper()
	var d evidence.Detail
	id := h.itemID(sourceID)
	awaitFor(h.t, 10*time.Second, func() bool {
		h.api.call("GET", "/mail/"+id, "", 200, &d)
		return d.Revision != nil
	})
	return d
}

// TARGETED (A03, Evidence): attachment metadata without byte download and
// an authorized, audited, size-limited on-demand read; copies dedup on
// Message-ID + sender + sent time even when HTML bytes differ; a missing
// Message-ID stays pending_identity; a new revision never re-splits its
// Logical Email; a late reply refreshes suggestions without touching a
// human-confirmed link.
func TestTARGETEDAttachmentsIdentityAndLateReplies(t *testing.T) {
	h, g := graphHarness(t)
	now := h.clock.Now()
	invoice := bytes.Repeat([]byte("%PDF-1.7 "), 100)
	att := graphMail("Att", "inbox", now.Add(-4*time.Hour))
	att.Attachments = []mailsynctest.Attachment{{Name: "invoice.pdf", ContentType: "application/pdf", Data: invoice}, {Name: "huge.bin", ContentType: "application/octet-stream", Data: make([]byte, 9<<20)}}
	g.Add(att)
	copy1 := graphMail("Copy1", "inbox", now.Add(-5*time.Hour))
	copy1.HTML, copy1.Body = true, `<p>Hello <a href="https://safelinks.example/1">our portal</a></p>`
	copy2 := graphMail("Copy2", "archive", now.Add(-5*time.Hour))
	copy2.MessageID, copy2.HTML, copy2.Body = copy1.MessageID, true, `<div><p>Hello   <a href="https://other.example/2?x=1">our portal</a></p></div>`
	g.Add(copy1)
	g.Add(copy2)
	noID := graphMail("NoID", "inbox", now.Add(-3*time.Hour))
	noID.MessageID = ""
	g.Add(noID)
	g.Add(graphMail("Parent", "inbox", now.Add(-3*time.Hour)))
	reply1 := graphMail("Reply1", "inbox", now.Add(-2*time.Hour))
	reply1.InReplyTo = "<parent@example.invalid>"
	g.Add(reply1)
	h.setScope(7, "inbox", "archive")
	h.startWorkers()
	h.waitRound(h.tick().Poll.ID, "complete")

	// Attachment metadata only; no byte download during evidence fetch.
	detail := h.evidenceReady("Att")
	if len(detail.Revision.Attachments) != 2 || detail.Revision.Attachments[0].Name != "invoice.pdf" || detail.Revision.Attachments[0].SizeBytes != int64(len(invoice)) || detail.Revision.Attachments[0].FetchStatus != "unfetched" {
		t.Fatalf("attachment metadata = %+v", detail.Revision.Attachments)
	}
	if g.Count("/attachments?%24select=id%2Cname%2CcontentType%2Csize%2CisInline") != 1 || g.Count("/attachments/") != 0 {
		t.Fatalf("attachment requests = %v", g.Requests)
	}
	rec := h.api.call("GET", "/mail/items/"+detail.Item.ID+"/attachments/"+detail.Revision.Attachments[0].ID, "", 200, nil)
	if !bytes.Equal(rec.Body.Bytes(), invoice) || rec.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("attachment response headers %v", rec.Header())
	}
	h.api.call("GET", "/mail/items/"+detail.Item.ID+"/attachments/"+detail.Revision.Attachments[1].ID, "", 413, nil)
	if g.Count("/attachments/att-2") != 0 {
		t.Fatal("an oversized attachment was downloaded")
	}
	h.api.call("GET", "/mail/items/"+detail.Item.ID+"/attachments/not-an-attachment", "", 404, nil)
	var records []struct{ Outcome, Resource string }
	h.api.call("GET", "/audit", "", 200, &records)
	audited := 0
	for _, r := range records {
		if r.Outcome == "sensitive-read" && strings.Contains(r.Resource, "/attachments/") {
			audited++
		}
	}
	if audited != 3 {
		t.Fatalf("attachment reads audited %d times, want 3: %+v", audited, records)
	}
	detail = h.evidenceReady("Att")
	if detail.Revision.Attachments[0].FetchStatus != "fetched" || detail.Revision.Attachments[0].FetchedAt == nil || detail.Revision.Attachments[1].FetchStatus != "too_large" {
		t.Fatalf("fetch status = %+v", detail.Revision.Attachments)
	}

	// Copies with byte-different, text-identical HTML are one Logical Email.
	c1, c2 := h.evidenceReady("Copy1"), h.evidenceReady("Copy2")
	if c1.LogicalEmailID != c2.LogicalEmailID || c1.IdentityState != "observed" {
		t.Fatalf("copies: %s/%s %s", c1.LogicalEmailID, c2.LogicalEmailID, c1.IdentityState)
	}
	if d := h.evidenceReady("NoID"); d.IdentityState != "pending_identity" || d.LogicalEmailID == c1.LogicalEmailID {
		t.Fatalf("missing Message-ID identity = %s", d.IdentityState)
	}
	// A business change re-fetches Copy1 with new HTML bytes: a new
	// revision, the same Logical Email, no collision.
	g.Items[1].Subject, g.Items[1].Body = "Subject Copy1 (edited)", `<p>Hello <a href="https://safelinks.example/rewritten">our portal</a> </p>`
	g.Touch("Copy1")
	h.clock.Advance(5 * time.Minute)
	h.waitRound(h.tick().Poll.ID, "complete")
	var again evidence.Detail
	awaitFor(t, 10*time.Second, func() bool {
		h.api.call("GET", "/mail/"+c1.Item.ID, "", 200, &again)
		return again.Revision != nil && again.Revision.ID != c1.Revision.ID
	})
	if again.LogicalEmailID != c1.LogicalEmailID || again.IdentityState != "observed" {
		t.Fatalf("re-fetch re-split the Logical Email: %s %s", again.LogicalEmailID, again.IdentityState)
	}

	// Case on Parent with a human-confirmed reply.
	parent := h.evidenceReady("Parent")
	h.evidenceReady("Reply1")
	var receipt cases.Receipt
	h.api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"create","idempotency_key":"case-parent","mail_id":%q,"fields":{"title":"Parent issue"},"reason":"operator confirmed"}`, parent.Item.ID), 200, &receipt)
	h.api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"confirm_reply","idempotency_key":"confirm-r1","mail_id":%q,"case_id":%q,"reason":"addresses the issue"}`, h.itemID("Reply1"), receipt.CaseID), 200, nil)
	// A delayed reply the delta feed never reported arrives through Backfill.
	late := graphMail("Reply0", "inbox", now.Add(-150*time.Minute))
	late.InReplyTo, late.HiddenFromDelta = "<parent@example.invalid>", true
	g.Add(late)
	var backfill mailsync.Round
	h.api.call("POST", "/mail/backfill", fmt.Sprintf(`{"start":%q,"end":%q}`, now.Add(-24*time.Hour).Format(time.RFC3339), h.clock.Now().Format(time.RFC3339)), 202, &backfill)
	h.waitRound(backfill.ID, "complete")
	h.evidenceReady("Reply0")
	var current cases.Detail
	h.api.call("GET", "/cases/"+receipt.CaseID, "", 200, &current)
	if len(current.ObservedReplies) != 1 || current.ObservedReplies[0].Mail.ID != h.itemID("Reply1") || !current.ObservedReplies[0].Confirmed {
		t.Fatalf("confirmed reply changed: %+v", current.ObservedReplies)
	}
	pending := 0
	for _, l := range current.Links {
		if l.Mail.ID == h.itemID("Reply0") && !l.Confirmed {
			pending++
		}
	}
	if pending != 1 {
		t.Fatalf("late reply not suggested: %+v", current.Links)
	}
}
