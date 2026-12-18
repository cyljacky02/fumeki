package mailsync

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TARGETED (P09, story 37): Graph rejects an unexpired cached access token
// (HTTP 401). MailOps performs exactly one refresh-token grant and retries
// once; if the refresh fails the request reports reauth_required. Tokens
// never appear in errors and there is no retry loop.
func TestTARGETEDGraph401TriggersOneControlledRefresh(t *testing.T) {
	const tenant, client = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	mailbox := Mailbox{TenantID: tenant, ID: "33333333-3333-3333-3333-333333333333"}
	for _, tc := range []struct {
		name          string
		refreshStatus int
		graphAccepts  string
		wantErr       FailureKind
	}{
		{name: "refresh succeeds", refreshStatus: 200, graphAccepts: "fresh-access", wantErr: ""},
		{name: "refresh rejected", refreshStatus: 400, graphAccepts: "fresh-access", wantErr: FailureReauth},
		{name: "refreshed token also rejected", refreshStatus: 200, graphAccepts: "never", wantErr: FailureReauth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secrets := &memorySecretStore{items: map[string][]byte{}}
			auth, err := NewDeviceAuth(tenant, client, secrets)
			if err != nil {
				t.Fatal(err)
			}
			cached, _ := json.Marshal(credentials{Access: "revoked-access", Refresh: "refresh-secret", Expiry: time.Now().Add(time.Hour), Scopes: []string{"Mail.Read"}, Mailbox: mailbox})
			secrets.items[auth.cacheKey] = cached
			var grants atomic.Int32
			auth.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				grants.Add(1)
				body := `{"error":"invalid_grant"}`
				if tc.refreshStatus == 200 {
					body = `{"access_token":"fresh-access","token_type":"Bearer","expires_in":3600,"scope":"Mail.Read"}`
				}
				return &http.Response{StatusCode: tc.refreshStatus, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			var graphCalls atomic.Int32
			graph := NewGraph(auth, roundTripFunc(func(r *http.Request) (*http.Response, error) {
				graphCalls.Add(1)
				if r.Header.Get("Authorization") == "Bearer "+tc.graphAccepts {
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"value":[]}`))}, nil
				}
				return &http.Response{StatusCode: 401, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}))
			var out collection[graphFolder]
			err = graph.get(context.Background(), graphURL(foldersPath, nil), mailbox, &out)
			var failure *Failure
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("get = %v", err)
			case tc.wantErr != "" && (!errors.As(err, &failure) || failure.Kind != tc.wantErr):
				t.Fatalf("get = %v, want %s", err, tc.wantErr)
			}
			if err != nil && (strings.Contains(err.Error(), "access") || strings.Contains(err.Error(), "secret")) {
				t.Fatalf("error leaks token material: %v", err)
			}
			if grants.Load() != 1 {
				t.Fatalf("refresh grants = %d, want exactly 1", grants.Load())
			}
			if want := int32(2); tc.refreshStatus == 200 && graphCalls.Load() != want {
				t.Fatalf("Graph calls = %d, want %d (one retry)", graphCalls.Load(), want)
			}
			if tc.refreshStatus != 200 && graphCalls.Load() != 1 {
				t.Fatalf("Graph calls = %d after a failed refresh", graphCalls.Load())
			}
		})
	}
}
