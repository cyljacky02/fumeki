package mailsync

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/mailsync/mailsynctest"
)

// TARGETED: the egress guard admits delta and attachment metadata reads
// only, and rejects an attachments listing that would return contentBytes.
func TestTARGETEDEgressGuardDeltaAndAttachments(t *testing.T) {
	var outbound []*http.Request
	guard := readOnlyTransport{next: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		outbound = append(outbound, r)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}
	msg := graphOrigin + foldersPath + "/Inbox/messages/AAMk%2Fx"
	for _, target := range []string{
		msg + "/attachments",
		msg + "/attachments?$select=id,name,contentBytes",
		msg + "/attachments?$select=id,name&$expand=microsoft.graph.itemattachment/item",
		msg + "/attachments?$select=id&$select=contentBytes",
		msg + "/attachments/att-1?$select=contentBytes",
		msg + "/attachments/att-1/$value",
		graphOrigin + foldersPath + "/Inbox/messages/delta/extra",
	} {
		req, _ := http.NewRequest("GET", target, nil)
		requireFailure(t, func() error { _, err := guard.RoundTrip(req); return err }(), FailureGuard)
	}
	if len(outbound) != 0 {
		t.Fatalf("%d rejected requests reached the network", len(outbound))
	}
	for _, target := range []string{
		msg + "/attachments?$select=" + attachmentFields,
		msg + "/attachments/att-1",
		graphOrigin + foldersPath + "/Inbox/messages/delta?$deltatoken=abc",
	} {
		req, _ := http.NewRequest("GET", target, nil)
		if _, err := guard.RoundTrip(req); err != nil {
			t.Fatalf("%s: %v", target, err)
		}
	}
	if got := outbound[2].Header.Values("Prefer"); len(got) != 2 || got[0] != `IdType="ImmutableId"` || got[1] != "odata.maxpagesize=50" {
		t.Fatalf("delta Prefer headers = %q", got)
	}
}

// TARGETED: the business fingerprint ignores read/unread state and the raw
// change key, and changes with business content.
func TestTARGETEDBusinessDigestIgnoresMetadataOnlyChanges(t *testing.T) {
	base := graphMessage{ID: "A", ChangeKey: "ck-1", Subject: "Order", InternetMessageID: "<a@x>", Sent: "2026-12-01T10:00:00Z", Received: "2026-12-01T10:00:01Z",
		Headers: []Header{{Name: "In-Reply-To", Value: "<p@x>"}}}
	touched := base
	touched.ChangeKey = "ck-2"
	if businessDigest(base, "s@x") != businessDigest(touched, "s@x") {
		t.Fatal("a change key bump changed the business fingerprint")
	}
	edited := base
	edited.Subject = "Order (edited)"
	reply := base
	reply.Headers = []Header{{Name: "In-Reply-To", Value: "<other@x>"}}
	preview := base
	preview.BodyPreview = "Edited body preview text"
	sized := base
	sized.MessageSize = 4096
	for _, changed := range []graphMessage{edited, reply, preview, sized} {
		if businessDigest(base, "s@x") == businessDigest(changed, "s@x") {
			t.Fatalf("business change not detected: %+v", changed)
		}
	}
}

// TARGETED: SyncCoverage interval math (pure).
func TestTARGETEDEvaluateCoverage(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	ptr := func(t time.Time) *time.Time { return &t }
	spans := map[string]FolderCoverage{
		"inbox": {FolderID: "inbox", ObservedFrom: at(0), ObservedTo: at(10)},
		"sent":  {FolderID: "sent", ObservedFrom: at(0), ObservedTo: at(8)},
	}
	eval := func(a, b, known int, folders []string, gaps []Gap) string {
		return evaluateCoverage(Coverage{Interval: Range{Start: at(a), End: at(b)}, KnownAt: at(known)}, folders, spans, gaps).Status
	}
	both := []string{"inbox", "sent"}
	if s := eval(1, 7, 12, both, nil); s != CoverageCovered {
		t.Fatalf("observed interval = %s", s)
	}
	if s := eval(1, 9, 12, both, nil); s != CoverageUnknown {
		t.Fatalf("interval past one folder's last sync = %s", s)
	}
	if s := eval(1, 7, 12, []string{"inbox", "archive"}, nil); s != CoverageUnknown {
		t.Fatalf("folder without a baseline = %s", s)
	}
	open := Gap{FolderID: "inbox", Start: at(3), End: ptr(at(4)), OpenedAt: at(5)}
	if s := eval(1, 7, 12, both, []Gap{open}); s != CoveragePartial {
		t.Fatalf("open gap = %s", s)
	}
	if s := eval(5, 7, 12, both, []Gap{open}); s != CoverageCovered {
		t.Fatalf("gap outside interval = %s", s)
	}
	resolved := open
	resolved.ResolvedAt = ptr(at(6))
	if s := eval(1, 7, 12, both, []Gap{resolved}); s != CoverageCovered {
		t.Fatalf("resolved gap = %s", s)
	}
	if s := eval(1, 7, 5, both, []Gap{resolved}); s != CoveragePartial {
		t.Fatalf("gap as of before its resolution = %s", s)
	}
	openEnded := Gap{FolderID: "sent", Start: at(6), OpenedAt: at(6)}
	if s := eval(1, 7, 12, both, []Gap{openEnded}); s != CoveragePartial {
		t.Fatalf("open-ended gap = %s", s)
	}
}

// TARGETED: an idle Classic Outlook round never moves the watermark
// backwards by the overlap margin.
func TestTARGETEDCOMWatermarkNeverRegresses(t *testing.T) {
	o := &OutlookCOM{storeID: "S"}
	committed := comCursor{mod: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), id: "00AB", floor: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}.String()
	begin, err := o.beginSync("00F", committed, time.Time{}, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c, err := parseCOMCursor(begin)
	if err != nil || !c.mod.Equal(time.Date(2026, 12, 1, 9, 50, 0, 0, time.UTC)) || !c.floor.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("begin cursor = %+v, %v", c, err)
	}
	fake := mailsynctest.NewFakeOutlook("S", time.Now, mailsynctest.Folder{ID: "00F"})
	o = NewOutlookCOMWithExec("S", fake.Exec)
	page, err := o.syncPage(t.Context(), outlookMailbox("S"), "00F", EventReceived, begin, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	final, err := parseCOMCursor(page.Final)
	if err != nil || final.mod.Before(c.floor) {
		t.Fatalf("idle round final cursor %+v regressed below %v", final, c.floor)
	}
}
