package app_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/app"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/mailsync"
)

// failingTokens works until broken is set: the scope (which resolves the
// Sent Items policy through Graph) is configured first, then tokens fail.
type failingTokens struct {
	targetedTokens
	broken *atomic.Bool
}

func (f failingTokens) Token(ctx context.Context) (string, error) {
	if f.broken.Load() {
		return "", errors.New("private token failure")
	}
	return f.targetedTokens.Token(ctx)
}

// TARGETED (SB-02d): a Graph fault during an intake round, driven through the
// durable intake worker, leaves the documented round state. A 429 is not
// retried silently: the round waits in retry_wait until Retry-After and the
// job is rescheduled no earlier. 401, 403 and token failure block the round
// with reauth_required or permission_denied and need operator attention.
func TestTARGETEDGraphFaultsLeaveDurableRoundState(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		retryAfter  string
		tokens      mailsync.TokenSource
		state       string
		reason      string
		jobState    string
		transported int64
	}{
		{name: "429 retry-after", status: 429, retryAfter: "120", state: "retry_wait", reason: "throttled", jobState: "retry_wait", transported: 1},
		{name: "401", status: 401, state: "blocked", reason: "reauth_required", jobState: "needs_attention", transported: 1},
		{name: "403", status: 403, state: "blocked", reason: "permission_denied", jobState: "needs_attention", transported: 1},
		{name: "token failure", tokens: failingTokens{broken: new(atomic.Bool)}, state: "blocked", reason: "reauth_required", jobState: "needs_attention", transported: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "data")
			db, err := app.Open(t.Context(), directory)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var calls atomic.Int64
			transport := targetedTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1.0/me/mailFolders/sentitems" { // Sent Items policy lookup (Q70)
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"sentitems"}`))}, nil
				}
				calls.Add(1)
				if req.URL.Path != "/v1.0/me/mailFolders/inbox/messages/delta" {
					t.Errorf("unexpected Graph endpoint %s", req.URL.Path)
				}
				header := make(http.Header)
				if tc.retryAfter != "" {
					header.Set("Retry-After", tc.retryAfter)
				}
				return &http.Response{StatusCode: tc.status, Header: header, Body: io.NopCloser(strings.NewReader(`{"error":"private-body"}`))}, nil
			})
			tokens := tc.tokens
			if tokens == nil {
				tokens = targetedTokens{}
			}
			a := app.New(db, mailsync.NewGraph(tokens, transport), nil, decision.RunnerConfig{DataDir: directory}, "test")
			api := openSession(t, a)
			api.call("POST", "/scope", `{"folder_ids":["inbox"],"days":7}`, 201, nil)
			if f, ok := tokens.(failingTokens); ok {
				f.broken.Store(true)
			}
			workerCtx, stop := context.WithCancel(t.Context())
			workers := make(chan error, 1)
			go func() { workers <- a.Workers(workerCtx) }()
			defer func() { stop(); <-workers }()
			var round mailsync.Round
			queuedAt := time.Now()
			api.call("POST", "/intake", `{}`, 202, &round)

			var rounds []mailsync.Round
			await(t, func() bool {
				api.call("GET", "/intake", "", 200, &rounds)
				return len(rounds) == 1 && rounds[0].State == tc.state
			})
			var jobState, jobReason string
			var availableAt int64
			await(t, func() bool {
				return db.Read.QueryRow(`SELECT state,reason,available_at FROM jobs WHERE kind='intake'`).Scan(&jobState, &jobReason, &availableAt) == nil && jobState == tc.jobState
			})
			got := rounds[0]
			if got.ID != round.ID || got.Reason != tc.reason || got.Pages != 0 || got.Items != 0 {
				t.Fatalf("round = %+v, want %s/%s with no pages", got, tc.state, tc.reason)
			}
			if strings.Contains(jobReason, "private") || !strings.Contains(jobReason, tc.reason) {
				t.Fatalf("job reason %q is not the redacted %s failure", jobReason, tc.reason)
			}
			if tc.state == "retry_wait" {
				if got.RetryAt == nil || got.RetryAt.Before(queuedAt.Add(115*time.Second)) || got.RetryAt.After(time.Now().Add(125*time.Second)) {
					t.Fatalf("round retry_at %v ignores Retry-After 120s", got.RetryAt)
				}
				if time.UnixMilli(availableAt).Before(queuedAt.Add(115 * time.Second)) {
					t.Fatalf("job rescheduled at %v, before Retry-After", time.UnixMilli(availableAt))
				}
				// A repeated click returns the waiting round; nothing reaches Graph early.
				var again mailsync.Round
				api.call("POST", "/intake", `{}`, 202, &again)
				if again.ID != round.ID {
					t.Fatalf("intake click during retry_wait created round %s", again.ID)
				}
				var failure *mailsync.Failure
				if _, err := a.Mail.RunIntake(t.Context(), access.System(), round.ID); !errors.As(err, &failure) || failure.Kind != mailsync.FailureThrottled || failure.RetryAfter < 100*time.Second {
					t.Fatalf("intake before Retry-After = %v, want throttled with the remaining wait", err)
				}
			} else if got.RetryAt != nil {
				t.Fatalf("blocked round has retry_at %v", got.RetryAt)
			}
			time.Sleep(1200 * time.Millisecond) // more than two worker polls
			if n := calls.Load(); n != tc.transported {
				t.Fatalf("Graph page requests = %d, want %d (no silent retry)", n, tc.transported)
			}
			api.call("GET", "/intake", "", 200, &rounds)
			if len(rounds) != 1 || rounds[0].State != tc.state {
				t.Fatalf("round state moved to %+v", rounds)
			}
		})
	}
}
