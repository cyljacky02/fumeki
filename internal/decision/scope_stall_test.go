package decision

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/codexstub"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/store"
)

type stallTransport func(*http.Request) (*http.Response, error)

func (f stallTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type stallTokens struct{}

func (stallTokens) Token(context.Context) (string, error) { return "targeted-token", nil }
func (stallTokens) Mailbox(context.Context) (mailsync.Mailbox, error) {
	return mailsync.Mailbox{TenantID: "targeted-tenant", ID: "targeted-mailbox"}, nil
}

// TARGETED (SB-02c regression): a long Codex run inside Mail.WithCandidate (as
// app.runAnalysis does) must not hold the scope lock. Otherwise a scope change
// waits for the write lock, Go's RWMutex blocks every new reader behind it, and
// an intake page stalls until Codex returns (up to the runner deadline).
func TestTARGETEDScopeChangeDuringAnalysisDoesNotStallIntake(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), audit.Schema, mailsync.Schema, mailsync.SyncSchema, mailsync.BoundarySchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	graph := mailsync.NewGraph(stallTokens{}, stallTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1.0/me/mailFolders/sentitems" {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"sentitems"}`))}, nil
		}
		raw := fmt.Sprintf(`{"value":[{"id":"Origin","changeKey":"v1","subject":"Settle order","from":{"emailAddress":{"address":"requester@example.invalid"}},"internetMessageId":"<origin@example.invalid>","receivedDateTime":%q,"sentDateTime":%q}],"@odata.deltaLink":"https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=t1"}`, at, at)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, nil
	}))
	mail := mailsync.New(db, graph, nil)
	operator, worker := access.Operator(), access.System()
	scope := mailsync.ScopeInput{FolderIDs: []string{"inbox"}, Days: 7}
	if _, err := mail.SetScope(ctx, operator, scope); err != nil {
		t.Fatal(err)
	}
	if _, err := mail.Intake(ctx, operator); err != nil {
		t.Fatal(err)
	}
	items, err := mail.List(ctx, operator, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items %+v: %v", items, err)
	}
	queued, err := mail.StartIntake(ctx, operator, nil)
	if err != nil {
		t.Fatal(err)
	}

	const codexSeconds = 3
	env := testEnvironment(t, codexstub.Scenario{})
	started := filepath.Join(env.root, "started")
	codexstub.Update(t, env.config.CodexPath, codexstub.Scenario{
		TouchFile: started,
		SleepMS:   codexSeconds * 1000,
	})
	analysis := make(chan error, 1)
	go func() {
		analysis <- mail.WithCandidate(ctx, worker, items[0].ID, items[0].Fingerprint, func(mailsync.Item) error {
			return env.execute(ctx, []byte(`{}`), []byte("synthetic")).err
		})
	}()
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stub Codex run did not start")
		}
	}
	scopeChange := make(chan error, 1)
	go func() { _, err := mail.SetScope(ctx, operator, scope); scopeChange <- err }()
	time.Sleep(200 * time.Millisecond) // SetScope is now waiting for the scope write lock.

	intake := make(chan error, 1)
	begun := time.Now()
	go func() { _, err := mail.RunIntake(ctx, worker, queued.ID); intake <- err }()
	select {
	case err := <-intake:
		if err != nil {
			t.Fatalf("intake: %v", err)
		}
	case <-time.After(time.Second):
		<-intake
		t.Errorf("intake page stalled for %s behind a pending scope change and a running analysis", time.Since(begun).Round(100*time.Millisecond))
	}
	if err := <-analysis; err != nil {
		t.Logf("stub analysis: %v", err)
	}
	if err := <-scopeChange; err != nil {
		t.Fatal(err)
	}
}
