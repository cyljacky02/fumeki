package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/mailsync"
)

// faultyInbox is a TARGETED Graph upstream at the transport seam: one inbox
// page whose message bodies answer with a canned status or body per ID.
type faultyInbox struct {
	itemTime string
	headers  map[string]string // ID -> In-Reply-To value on the listing
	bodies   map[string]func(id string) *http.Response
	order    []string
}

func (f *faultyInbox) transport(t *testing.T) http.RoundTripper {
	return targetedTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1.0/me/mailFolders/sentitems" { // Sent Items policy lookup (Q70)
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"sentitems"}`))}, nil
		}
		const page = "/v1.0/me/mailFolders/inbox/messages"
		if req.Method != http.MethodGet || req.URL.Host != "graph.microsoft.com" {
			t.Errorf("unexpected Graph egress %s to %s", req.Method, req.URL.Host)
		}
		if req.URL.Path == page+"/delta" || req.URL.Path == page { // delta, or the reconciliation listing
			var values []string
			for _, id := range f.order {
				values = append(values, f.metadata(id))
			}
			if req.URL.Path == page {
				return reply(200, `{"value":[`+strings.Join(values, ",")+`]}`), nil
			}
			return reply(200, `{"value":[`+strings.Join(values, ",")+`],"@odata.deltaLink":"https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=t1"}`), nil
		}
		if id, found := strings.CutPrefix(req.URL.Path, page+"/"); found {
			if body, ok := f.bodies[id]; ok {
				return withMetadata(body(id), f.metadata(id)), nil
			}
		}
		t.Errorf("unexpected Graph endpoint %s", req.URL.Path)
		return reply(404, `{}`), nil
	})
}

// metadata is the item's business metadata, which Graph also returns with a
// body read when those fields are selected.
func (f *faultyInbox) metadata(id string) string {
	headers := ""
	if parent := f.headers[id]; parent != "" {
		headers = fmt.Sprintf(`,"internetMessageHeaders":[{"name":"In-Reply-To","value":%q}]`, parent)
	}
	return fmt.Sprintf(`{"id":%q,"changeKey":"%s-v1","subject":"Subject %s","from":{"emailAddress":{"address":"%s@example.invalid"}},"internetMessageId":"<%s@example.invalid>","receivedDateTime":%q,"sentDateTime":%q%s}`,
		id, id, id, strings.ToLower(id), id, f.itemTime, f.itemTime, headers)
}

// withMetadata merges metadata fields into a successful JSON body response.
func withMetadata(res *http.Response, metadata string) *http.Response {
	if res.StatusCode != 200 {
		return res
	}
	raw, _ := io.ReadAll(res.Body)
	var body, meta map[string]any
	if json.Unmarshal(raw, &body) != nil || json.Unmarshal([]byte(metadata), &meta) != nil {
		return reply(200, string(raw))
	}
	for k, v := range meta {
		if _, ok := body[k]; !ok {
			body[k] = v
		}
	}
	merged, _ := json.Marshal(body)
	return reply(200, string(merged))
}

func reply(status int, raw string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}
}

func status(code int) func(string) *http.Response {
	return func(string) *http.Response { return reply(code, `{"error":{"message":"private upstream text"}}`) }
}

func body(contentType, content string) func(string) *http.Response {
	return func(id string) *http.Response {
		return reply(200, fmt.Sprintf(`{"id":%q,"changeKey":"%s-v1","body":{"contentType":%q,"content":%q}}`, id, id, contentType, content))
	}
}

func startWorkers(t *testing.T, a *app.App) func() {
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.Workers(ctx) }()
	return func() { stop(); <-done }
}

// awaitEvidence waits until the evidence worker has settled the item.
func awaitEvidence(t *testing.T, api *client, id string) evidence.Detail {
	t.Helper()
	var detail evidence.Detail
	await(t, func() bool {
		api.call("GET", "/mail/"+id, "", 200, &detail)
		return detail.Reason != "body_not_fetched"
	})
	return detail
}

// TARGETED (#20): a candidate whose body cannot be fetched (403, 404) or
// parsed stays listed and its evidence shows pending with the reason, also
// after a restart. Nothing is silently dropped.
func TestTARGETEDUnfetchableMailShownPendingWithReason(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "data")
	inbox := &faultyInbox{itemTime: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), order: []string{"Fine", "Denied", "Gone", "Garbled"},
		bodies: map[string]func(string) *http.Response{
			"Fine": body("text", "Please settle order"), "Denied": status(403), "Gone": status(404), "Garbled": body("rtf", `{\rtf1 private}`),
		}}
	db, err := app.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := app.New(db, mailsync.NewGraph(targetedTokens{}, inbox.transport(t)), nil, decision.RunnerConfig{DataDir: directory}, "test")
	api := openSession(t, a)
	api.call("POST", "/scope", `{"folder_ids":["inbox"],"days":7}`, 201, nil)
	stop := startWorkers(t, a)
	api.call("POST", "/intake", `{}`, 202, nil)
	var items []mailsync.Item
	await(t, func() bool { api.call("GET", "/mail", "", 200, &items); return len(items) == 4 })
	ids := map[string]string{}
	for _, item := range items {
		ids[strings.TrimPrefix(item.Subject, "Subject ")] = item.ID
		if !item.Candidate {
			t.Fatalf("listed item %+v is not a candidate", item)
		}
	}
	want := map[string]string{"Denied": "permission_denied", "Gone": "not_found", "Garbled": "body_unparseable"}
	for name, reason := range want {
		d := awaitEvidence(t, api, ids[name])
		if d.Status != "pending" || d.Reason != reason || d.Revision != nil || d.Item.ID != ids[name] || !d.Item.Candidate {
			t.Errorf("%s evidence = status %q reason %q revision %v, want pending/%s", name, d.Status, d.Reason, d.Revision, reason)
		}
		if strings.Contains(d.Reason, "private") {
			t.Errorf("%s reason leaks upstream text: %q", name, d.Reason)
		}
	}
	if d := awaitEvidence(t, api, ids["Fine"]); d.Status != "available" || d.Revision == nil {
		t.Fatalf("fetchable mail evidence = %+v", d)
	}
	stop()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := app.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rest := openSession(t, app.New(reopened, mailsync.NewGraph(nil, nil), nil, decision.RunnerConfig{}, "test"))
	rest.call("GET", "/mail", "", 200, &items)
	if len(items) != 4 {
		t.Fatalf("items after restart = %d, want 4", len(items))
	}
	for name, reason := range want {
		var d evidence.Detail
		rest.call("GET", "/mail/"+ids[name], "", 200, &d)
		if d.Status != "pending" || d.Reason != reason {
			t.Errorf("%s after restart = %q/%q, want pending/%s", name, d.Status, d.Reason, reason)
		}
	}
}

// TARGETED (#46, #45): one header-backed reply suggested on two cases built
// from the same email is confirmed on one and rejected on the other through
// the HTTP API. Each case keeps its own link state; repeats return 409. The
// reply's own body is unfetchable, yet it is still observable from headers.
func TestTARGETEDOneReplyConfirmedOnOneCaseRejectedOnAnother(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "data")
	inbox := &faultyInbox{itemTime: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), order: []string{"Parent", "Reply"},
		headers: map[string]string{"Reply": "<Parent@example.invalid>"},
		bodies:  map[string]func(string) *http.Response{"Parent": body("text", "Two requests in one email"), "Reply": status(403)}}
	db, err := app.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := app.New(db, mailsync.NewGraph(targetedTokens{}, inbox.transport(t)), nil, decision.RunnerConfig{DataDir: directory}, "test")
	api := openSession(t, a)
	api.call("POST", "/scope", `{"folder_ids":["inbox"],"days":7}`, 201, nil)
	stop := startWorkers(t, a)
	defer stop()
	api.call("POST", "/intake", `{}`, 202, nil)
	var items []mailsync.Item
	await(t, func() bool { api.call("GET", "/mail", "", 200, &items); return len(items) == 2 })
	ids := map[string]string{}
	for _, item := range items {
		ids[strings.TrimPrefix(item.Subject, "Subject ")] = item.ID
	}
	parent, replyID := ids["Parent"], ids["Reply"]
	if d := awaitEvidence(t, api, parent); d.Revision == nil {
		t.Fatalf("parent evidence = %+v", d)
	}
	if d := awaitEvidence(t, api, replyID); d.Status != "pending" || d.Reason != "permission_denied" {
		t.Fatalf("reply evidence = %q/%q", d.Status, d.Reason)
	}

	var a1, b1 cases.Receipt
	api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"create","idempotency_key":"case-a","mail_id":%q,"fields":{"title":"Refund"},"reason":"first issue"}`, parent), 200, &a1)
	api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":"create","idempotency_key":"case-b","mail_id":%q,"fields":{"title":"Invoice copy"},"reason":"second issue"}`, parent), 200, &b1)
	for _, id := range []string{a1.CaseID, b1.CaseID} {
		var d cases.Detail
		api.call("GET", "/cases/"+id, "", 200, &d)
		if l := replyLink(d.Links, replyID); l == nil || l.State != cases.LinkStatePending || l.Source != cases.SourceRule {
			t.Fatalf("case %s reply suggestion = %+v in %+v", id, l, d.Links)
		}
	}
	decide := func(kind, key, caseID string, want int) {
		api.call("POST", "/cases/commit", fmt.Sprintf(`{"kind":%q,"idempotency_key":%q,"case_id":%q,"mail_id":%q,"reason":"operator decision"}`, kind, key, caseID, replyID), want, nil)
	}
	decide("confirm_reply", "confirm-a", a1.CaseID, 200)
	decide("reject_reply", "reject-b", b1.CaseID, 200)
	decide("reject_reply", "reject-b-again", b1.CaseID, 409)
	decide("confirm_reply", "confirm-a-again", a1.CaseID, 409)

	var da, db2 cases.Detail
	api.call("GET", "/cases/"+a1.CaseID, "", 200, &da)
	api.call("GET", "/cases/"+b1.CaseID, "", 200, &db2)
	if len(da.ObservedReplies) != 1 || da.ObservedReplies[0].Mail.ID != replyID || da.ObservedReplies[0].Mail.Sender != "reply@example.invalid" || da.ObservedReplies[0].EventTime.IsZero() {
		t.Fatalf("case A observed replies = %+v", da.ObservedReplies)
	}
	if l := replyLink(db2.Links, replyID); len(db2.ObservedReplies) != 0 || l == nil || l.State != cases.LinkStateRejected {
		t.Fatalf("case B replies = %+v, link %+v", db2.ObservedReplies, l)
	}
	if l := replyLink(da.Links, replyID); l == nil || l.State != cases.LinkStateConfirmed {
		t.Fatalf("case A link after case B rejection = %+v", l)
	}
	if n := count(t, a.DB, `SELECT count(*) FROM case_operations WHERE kind IN ('confirm_reply','reject_reply')`); n != 2 {
		t.Fatalf("reply operations = %d, want 2", n)
	}
}

func replyLink(links []cases.Link, mailID string) *cases.Link {
	for i := range links {
		if links[i].Mail.ID == mailID && links[i].Role == cases.LinkRoleReply {
			return &links[i]
		}
	}
	return nil
}
