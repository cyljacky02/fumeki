package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/web"
)

// TestScopedMailCaseRestart uses the documented TARGETED Graph seam and a real
// SQLite directory. The operator workflow goes through the versioned HTTP API.
func TestScopedMailCaseRestart(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "data")
	itemTime := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	transport := targetedTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Prefer") != `IdType="ImmutableId"` || req.Method != http.MethodGet || req.URL.Host != "graph.microsoft.com" {
			t.Errorf("unexpected Graph egress %s to %s", req.Method, req.URL.Host)
		}
		if req.URL.Path == "/v1.0/me/mailFolders/sentitems" { // Sent Items policy lookup (Q70)
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"sentitems"}`))}, nil
		}
		var raw string
		switch req.URL.Path {
		case "/v1.0/me/mailFolders/inbox/messages/delta", "/v1.0/me/mailFolders/inbox/messages": // delta, or the reconciliation listing
			raw = fmt.Sprintf(`{"value":[{"id":"Parent","changeKey":"p1","subject":"Settle order","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<parent@example.invalid>","receivedDateTime":%q,"sentDateTime":%q},{"id":"Reply","changeKey":"r1","subject":"Order update","internetMessageHeaders":[{"name":"In-Reply-To","value":"<parent@example.invalid>"}],"from":{"emailAddress":{"address":"responder@example.invalid"}},"internetMessageId":"<reply@example.invalid>","receivedDateTime":%q,"sentDateTime":%q}],"@odata.deltaLink":"https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=t1"}`, itemTime, itemTime, itemTime, itemTime)
		case "/v1.0/me/mailFolders/inbox/messages/Parent":
			raw = fmt.Sprintf(`{"id":"Parent","changeKey":"p1","subject":"Settle order","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<parent@example.invalid>","receivedDateTime":%q,"sentDateTime":%q,"body":{"contentType":"html","content":"<p>Please settle order</p><img src='https://tracker.invalid/pixel' />"}}`, itemTime, itemTime)
		case "/v1.0/me/mailFolders/inbox/messages/Reply":
			return &http.Response{StatusCode: 403, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		default:
			t.Errorf("unexpected endpoint %s", req.URL.Path)
			return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, nil
	})

	db, err := app.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := app.New(db, mailsync.NewGraph(targetedTokens{}, transport), nil, decision.RunnerConfig{DataDir: directory}, "test")
	api := openSession(t, a)
	api.call("POST", "/scope", `{"folder_ids":["inbox"],"days":7}`, 201, nil)
	workerCtx, stop := context.WithCancel(t.Context())
	workers := make(chan error, 1)
	go func() { workers <- a.Workers(workerCtx) }()
	defer func() {
		if stop != nil {
			stop()
			<-workers
		}
	}()
	api.call("POST", "/intake", `{}`, 202, nil)
	var items []mailsync.Item
	var primary, reply string
	await(t, func() bool {
		api.call("GET", "/mail", "", 200, &items)
		if len(items) != 2 {
			return false
		}
		for _, item := range items {
			if item.Subject == "Settle order" {
				primary = item.ID
			}
			if item.Subject == "Order update" {
				reply = item.ID
			}
		}
		return primary != "" && reply != ""
	})
	var detail evidence.Detail
	await(t, func() bool {
		api.call("GET", "/mail/"+primary, "", 200, &detail)
		return detail.Revision != nil
	})
	if !strings.Contains(detail.Revision.BodyText, "Please settle order") || strings.Contains(detail.Revision.BodyHTML, "tracker.invalid") {
		t.Fatalf("unexpected sanitized evidence: %+v", detail.Revision)
	}
	command := fmt.Sprintf(`{"kind":"create","idempotency_key":"create-first","mail_id":%q,"fields":{"title":"Review settlement"},"reason":"operator confirmed an issue"}`, primary)
	api.call("POST", "/cases/commit", command, 200, nil)
	var receipt cases.Receipt
	api.call("POST", "/cases/commit", command, 200, &receipt)
	if !receipt.Replay || receipt.CaseID == "" {
		t.Fatalf("idempotency receipt: %+v", receipt)
	}
	var current cases.Detail
	api.call("GET", "/cases/"+receipt.CaseID, "", 200, &current)
	if len(current.ObservedReplies) != 0 || len(current.Links) != 2 {
		t.Fatalf("expected one pending reply: %+v", current.Links)
	}
	link := fmt.Sprintf(`{"kind":"confirm_reply","idempotency_key":"link-reply","mail_id":%q,"case_id":%q,"reason":"reply addresses settlement"}`, reply, receipt.CaseID)
	api.call("POST", "/cases/commit", link, 200, nil)
	api.call("POST", "/scope", `{"folder_ids":["sentitems"],"days":7}`, 201, nil)
	var classifications []decision.Classification
	await(t, func() bool {
		api.call("GET", "/proposals", "", 200, &classifications)
		return len(classifications) == 2
	})
	for _, record := range classifications {
		if record.Kind != "excluded" || record.Reason != "outside_folders" {
			t.Fatalf("missing scope exclusion reason: %+v", record)
		}
	}
	stop()
	<-workers
	stop = nil
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := app.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rest := openSession(t, app.New(reopened, mailsync.NewGraph(nil, nil), nil, decision.RunnerConfig{}, "test"))
	rest.call("GET", "/cases/"+receipt.CaseID, "", 200, &current)
	if current.Case.Title.Value != "Review settlement" || len(current.ObservedReplies) != 1 || len(current.Operations) != 2 || current.ObservedReplies[0].Mail.ID != reply {
		t.Fatalf("restored case: %+v", current)
	}
	var records []struct {
		Outcome  string
		Resource string
	}
	rest.call("GET", "/audit", "", 200, &records)
	if len(records) == 0 {
		t.Fatal("sensitive reads absent after restart")
	}
}

type targetedTransport func(*http.Request) (*http.Response, error)

func (tr targetedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return tr(r) }

type targetedTokens struct{}

func (targetedTokens) Token(context.Context) (string, error) { return "targeted-token", nil }
func (targetedTokens) Mailbox(context.Context) (mailsync.Mailbox, error) {
	return mailsync.Mailbox{TenantID: "targeted-tenant", ID: "targeted-mailbox"}, nil
}

type client struct {
	t      *testing.T
	server *web.Server
	csrf   string
	cookie *http.Cookie
}

func openSession(t *testing.T, a *app.App) *client {
	t.Helper()
	server, err := web.New(a.DB, web.Config{BoundAddr: "127.0.0.1:10971"})
	if err != nil {
		t.Fatal(err)
	}
	a.Routes(server)
	api := &client{t: t, server: server}
	var session struct{ CSRF string }
	response := api.call("POST", "/session", fmt.Sprintf(`{"key":%q}`, server.LoginKey()), 200, &session)
	api.csrf, api.cookie = session.CSRF, response.Result().Cookies()[0]
	return api
}

func (c *client) call(method, path, body string, want int, out any) *httptest.ResponseRecorder {
	c.t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:10971/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Origin", "http://127.0.0.1:10971")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", c.csrf)
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	c.server.ServeHTTP(rec, req)
	if rec.Code != want {
		c.t.Fatalf("%s %s returned %d, want %d. %s", method, path, rec.Code, want, rec.Body)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			c.t.Fatal(err)
		}
	}
	return rec
}

func await(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("durable workers did not produce the expected state")
}
