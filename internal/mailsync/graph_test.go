package mailsync

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTARGETEDReadOnlyEgress(t *testing.T) {
	var outbound int
	guard := readOnlyTransport{next: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		outbound++
		if got := r.Header.Get("Prefer"); got != `IdType="ImmutableId"` {
			t.Errorf("immutable preference = %q", got)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}
	for _, tt := range []struct{ method, target string }{
		{"POST", graphOrigin + foldersPath},
		{"DELETE", graphOrigin + foldersPath + "/Inbox"},
		{"GET", graphOrigin + "/v1.0/$batch"},
		{"GET", "https://custom.example/v1.0/me/mailFolders"},
		{"GET", "https://graph.microsoft.com:443/v1.0/me/mailFolders"},
		{"GET", graphOrigin + "/v1.0/me/mailFolders/../mailFolders"},
	} {
		req, err := http.NewRequest(tt.method, tt.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		requireFailure(t, func() error { _, err := guard.RoundTrip(req); return err }(), FailureGuard)
	}
	if outbound != 0 {
		t.Fatalf("%d rejected requests reached network", outbound)
	}
	req, _ := http.NewRequest("GET", graphOrigin+foldersPath+"/Inbox/messages/Ab%2FCD", nil)
	if _, err := guard.RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if outbound != 1 {
		t.Fatalf("guarded reads = %d", outbound)
	}
}

func TestTARGETEDGraphFaultsAreRedactedAndNotRetried(t *testing.T) {
	for _, tt := range []struct {
		status int
		kind   FailureKind
		wait   time.Duration
	}{
		{401, FailureReauth, 0}, {403, FailureDenied, 0}, {429, FailureThrottled, 23 * time.Second}, {503, FailureUnavailable, 0}, {302, FailureGuard, 0},
	} {
		t.Run(string(tt.kind), func(t *testing.T) {
			calls := 0
			g := NewGraph(TokenSourceFunc(func(context.Context) (string, error) { return "synthetic", nil }), roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("Authorization") != "Bearer synthetic" || r.Header.Get("Prefer") != `IdType="ImmutableId"` {
					t.Errorf("request missing authentication or immutable preference")
				}
				header := http.Header{"Location": {"https://untrusted.example/opaque"}}
				if tt.wait > 0 {
					header.Set("Retry-After", "23")
				}
				return &http.Response{StatusCode: tt.status, Header: header, Body: io.NopCloser(strings.NewReader(`{"error":"private-body"}`))}, nil
			}))
			var out any
			err := g.get(t.Context(), graphOrigin+foldersPath+"?$skiptoken=private-link", Mailbox{}, &out)
			failure := requireFailure(t, err, tt.kind)
			if calls != 1 || failure.RetryAfter != tt.wait || failure.Status != tt.status {
				t.Fatalf("unexpected fault: %v, wait=%v, calls=%d", err, failure.RetryAfter, calls)
			}
		})
	}
	g := NewGraph(TokenSourceFunc(func(context.Context) (string, error) { return "", errors.New("private-token") }), roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("failed bearer acquisition reached the transport")
		return nil, nil
	}))
	var out any
	requireFailure(t, g.get(t.Context(), graphOrigin+foldersPath, Mailbox{}, &out), FailureReauth)
}

func requireFailure(t *testing.T, err error, want FailureKind) *Failure {
	t.Helper()
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != want || strings.Contains(err.Error(), "private-") {
		t.Fatalf("failure = %v, want redacted %s", err, want)
	}
	return failure
}
