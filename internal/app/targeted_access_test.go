package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/registry"
	"github.com/cyljacky02/fumeki/internal/store"
)

// cannedMail is a TARGETED Graph upstream at the transport seam. It serves
// one inbox page and the bodies of the listed messages.
type cannedMail struct {
	itemTime string
	ids      func() []string
}

func newCannedMail(ids ...string) *cannedMail {
	return &cannedMail{itemTime: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), ids: func() []string { return ids }}
}

func (c *cannedMail) transport(t *testing.T) http.RoundTripper {
	return targetedTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1.0/me/mailFolders/sentitems" { // Sent Items policy lookup (Q70)
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"sentitems"}`))}, nil
		}
		const page = "/v1.0/me/mailFolders/inbox/messages"
		ok := func(raw string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, nil
		}
		if req.URL.Path == page+"/delta" || req.URL.Path == page { // delta, or the reconciliation listing
			var values []string
			for _, id := range c.ids() {
				values = append(values, fmt.Sprintf(`{"id":%q,"changeKey":"v1","subject":"Subject %s","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<%s@example.invalid>","receivedDateTime":%q,"sentDateTime":%q}`, id, id, id, c.itemTime, c.itemTime))
			}
			if req.URL.Path == page {
				return ok(`{"value":[` + strings.Join(values, ",") + `]}`)
			}
			return ok(`{"value":[` + strings.Join(values, ",") + `],"@odata.deltaLink":"https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=t1"}`)
		}
		if id, found := strings.CutPrefix(req.URL.Path, "/v1.0/me/messages/"); found { // reconciliation targeted fetch
			return ok(fmt.Sprintf(`{"id":%q,"parentFolderId":"inbox","changeKey":"v1","subject":"Subject %s","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<%s@example.invalid>","receivedDateTime":%q,"sentDateTime":%q}`, id, id, id, c.itemTime, c.itemTime))
		}
		if id, found := strings.CutPrefix(req.URL.Path, page+"/"); found {
			return ok(fmt.Sprintf(`{"id":%q,"changeKey":"v1","subject":"Subject %s","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<%s@example.invalid>","receivedDateTime":%q,"sentDateTime":%q,"body":{"contentType":"text","content":"Please settle order %s"}}`, id, id, id, c.itemTime, c.itemTime, id))
		}
		t.Errorf("unexpected Graph endpoint %s", req.URL.Path)
		return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
}

func count(t *testing.T, db *store.DB, query string) int {
	t.Helper()
	var n int
	if err := db.Read.QueryRowContext(context.Background(), query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// TARGETED (SB-01): a denied Actor at module entry points gets access.ErrDenied,
// changes no state, and leaves a denial audit record that survives a restart
// (it is written in its own transaction). Opening a mail body as the operator
// writes a sensitive-read audit record.
func TestTARGETEDDeniedActorChangesNothingAndIsAudited(t *testing.T) {
	ctx := t.Context()
	directory := filepath.Join(t.TempDir(), "data")
	db, err := app.Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	upstream := newCannedMail("Alpha")
	a := app.New(db, mailsync.NewGraph(targetedTokens{}, upstream.transport(t)), nil, decision.RunnerConfig{DataDir: directory}, "test")
	operator := access.Operator()
	if _, err := a.Mail.SetScope(ctx, operator, mailsync.ScopeInput{FolderIDs: []string{"inbox"}, Days: 7}); err != nil {
		t.Fatal(err)
	}
	if round, err := a.Mail.Intake(ctx, operator); err != nil || round.State != "complete" {
		t.Fatalf("intake %+v: %v", round, err)
	}
	items, err := a.Mail.List(ctx, operator, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items %+v: %v", items, err)
	}
	mailID := items[0].ID

	// Operator body open: sensitive-read audit for exactly this item.
	before := count(t, db, `SELECT count(*) FROM audit_records WHERE outcome='sensitive-read'`)
	detail, err := a.Evidence.Fetch(ctx, operator, mailID)
	if err != nil || detail.Revision == nil || !strings.Contains(detail.Revision.BodyText, "settle order") {
		t.Fatalf("operator body fetch %+v: %v", detail.Revision, err)
	}
	var actor, action string
	if err := db.Read.QueryRowContext(ctx, `SELECT actor,action FROM audit_records WHERE outcome='sensitive-read' AND resource=? ORDER BY id DESC LIMIT 1`, mailID).Scan(&actor, &action); err != nil || actor != operator.ID || action != "read" {
		t.Fatalf("sensitive-read audit actor=%q action=%q: %v", actor, action, err)
	}
	if after := count(t, db, `SELECT count(*) FROM audit_records WHERE outcome='sensitive-read'`); after <= before {
		t.Fatalf("body open wrote no sensitive-read audit (%d -> %d)", before, after)
	}

	reader := access.Actor{ID: "targeted-reader", Roles: []string{"reader"}, Grants: []string{"local", "mailbox"}}
	ungranted := access.Actor{ID: "targeted-ungranted", Roles: []string{"operator", "reviewer", "reader"}, Grants: []string{"local"}}
	tables := []string{"mail_cases", "case_operations", "case_command_keys", "registry_revisions", "evidence_revisions", "decision_bases"}
	snapshot := func() map[string]int {
		counts := make(map[string]int)
		for _, table := range tables {
			counts[table] = count(t, db, "SELECT count(*) FROM "+table)
		}
		return counts
	}
	baseline := snapshot()
	denials := []struct {
		name, actor, resource string
		run                   func() error
	}{
		{"case create by reader", reader.ID, mailID, func() error {
			_, err := a.Cases.Commit(ctx, reader, cases.Command{Kind: cases.KindCreate, IdempotencyKey: "denied-create", MailID: mailID, Reason: "not allowed", Fields: cases.Fields{Title: ptr("Denied")}})
			return err
		}},
		{"case create without mailbox grant", ungranted.ID, mailID, func() error {
			_, err := a.Cases.Commit(ctx, ungranted, cases.Command{Kind: cases.KindCreate, IdempotencyKey: "denied-create", MailID: mailID, Reason: "not allowed", Fields: cases.Fields{Title: ptr("Denied")}})
			return err
		}},
		{"registry import by reader", reader.ID, "registry", func() error {
			_, err := registry.Import(ctx, db, reader, strings.NewReader(`{"systems":[{"name":"Billing","primary_owner":{"name":"Alice"}}]}`))
			return err
		}},
		{"evidence detail without mailbox grant", ungranted.ID, mailID, func() error {
			_, err := a.Evidence.Detail(ctx, ungranted, mailID)
			return err
		}},
		{"body fetch without mailbox grant", ungranted.ID, mailID, func() error {
			_, err := a.Evidence.Fetch(ctx, ungranted, mailID)
			return err
		}},
	}
	for _, denial := range denials {
		t.Run(denial.name, func(t *testing.T) {
			auditBefore := count(t, db, `SELECT count(*) FROM audit_records`)
			if err := denial.run(); !errors.Is(err, access.ErrDenied) {
				t.Fatalf("error = %v, want access.ErrDenied", err)
			}
			if got := snapshot(); fmt.Sprint(got) != fmt.Sprint(baseline) {
				t.Fatalf("denied action changed state: %v -> %v", baseline, got)
			}
			var outcome, resource string
			if err := db.Read.QueryRowContext(ctx, `SELECT outcome,resource FROM audit_records WHERE actor=? ORDER BY id DESC LIMIT 1`, denial.actor).Scan(&outcome, &resource); err != nil || outcome != "denied" || resource != denial.resource {
				t.Fatalf("denial audit outcome=%q resource=%q: %v", outcome, resource, err)
			}
			if after := count(t, db, `SELECT count(*) FROM audit_records`); after != auditBefore+1 {
				t.Fatalf("audit rows %d -> %d, want exactly one denial record", auditBefore, after)
			}
		})
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := app.Open(ctx, directory)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if n := count(t, reopened, `SELECT count(*) FROM audit_records WHERE outcome='denied' AND actor IN ('targeted-reader','targeted-ungranted')`); n != len(denials) {
		t.Fatalf("persisted denial audits after restart = %d, want %d", n, len(denials))
	}
	if n := count(t, reopened, `SELECT count(*) FROM audit_records WHERE outcome='sensitive-read' AND resource='`+mailID+`'`); n == 0 {
		t.Fatal("sensitive-read audit lost on restart")
	}
}

func ptr[T any](v T) *T { return &v }
