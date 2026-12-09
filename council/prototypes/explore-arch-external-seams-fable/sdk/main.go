// Experiment E1: where does a fault-injecting transport sit, and what does the caller see?
// NOTE: the upstream here is a local httptest stand-in, NOT Microsoft Graph (no Graph call allowed in this task).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	kauth "github.com/microsoft/kiota-authentication-azure-go"
	khttp "github.com/microsoft/kiota-http-go"
)

// faultRT injects a scripted fault for the first N matching requests, then forwards to base.
type faultRT struct {
	base   http.RoundTripper
	status int
	header http.Header
	body   string
	left   atomic.Int32
	seen   atomic.Int32 // requests that reached this layer
}

func (f *faultRT) RoundTrip(r *http.Request) (*http.Response, error) {
	f.seen.Add(1)
	if f.left.Add(-1) >= 0 {
		rec := httptest.NewRecorder()
		for k, v := range f.header {
			rec.Header()[k] = v
		}
		rec.WriteHeader(f.status)
		rec.WriteString(f.body)
		resp := rec.Result()
		resp.Request = r
		return resp, nil
	}
	return f.base.RoundTrip(r)
}

// preferRT is the "one place" that stamps the immutable-id preference on every request.
type preferRT struct{ base http.RoundTripper }

func (p preferRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Add("Prefer", `IdType="ImmutableId"`)
	return p.base.RoundTrip(r)
}

// failingCred models an expired/revoked refresh token: the failure is in the token source, before any Graph HTTP.
type failingCred struct{ calls atomic.Int32 }

func (c *failingCred) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	c.calls.Add(1)
	return azcore.AccessToken{}, errors.New("injected: AADSTS700082 refresh token expired; interaction required")
}

func main() {
	var upstreamHits atomic.Int32
	var lastPrefer atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		lastPrefer.Store(fmt.Sprint(r.Header.Values("Prefer")))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"value":[],"@odata.deltaLink":"https://stand-in/delta?$deltatoken=x"}`)
	}))
	defer up.Close()

	newFault := func(status int, h http.Header, body string) *faultRT {
		f := &faultRT{base: http.DefaultTransport, status: status, header: h, body: body}
		f.left.Store(1)
		return f
	}
	get := func(c *http.Client) (*http.Response, time.Duration) {
		req, _ := http.NewRequest("GET", up.URL+"/v1.0/me/mailFolders/inbox/messages/delta", nil)
		req.Header.Add("Prefer", "odata.maxpagesize=50")
		t := time.Now()
		resp, err := c.Do(req)
		if err != nil {
			panic(err)
		}
		return resp, time.Since(t).Round(100 * time.Millisecond)
	}

	// (a) plain net/http: the caller sees the injected 429 and owns the backoff decision.
	f := newFault(429, http.Header{"Retry-After": {"2"}}, `{"error":{"code":"TooManyRequests"}}`)
	resp, d := get(&http.Client{Transport: preferRT{f}})
	fmt.Printf("(a) plain net/http + fault RT : status=%d Retry-After=%q elapsed=%v layerSeen=%d upstreamHits=%d\n",
		resp.StatusCode, resp.Header.Get("Retry-After"), d, f.seen.Load(), upstreamHits.Load())

	// (b) kiota default middleware with the fault RT as PARENT transport (below the SDK middleware).
	upstreamHits.Store(0)
	f = newFault(429, http.Header{"Retry-After": {"2"}}, `{"error":{"code":"TooManyRequests"}}`)
	kc := &http.Client{Transport: khttp.NewCustomTransportWithParentTransport(preferRT{f}, khttp.GetDefaultMiddlewares()...)}
	resp, d = get(kc)
	fmt.Printf("(b) kiota middleware over fault RT: status=%d elapsed=%v layerSeen=%d upstreamHits=%d  <- SDK RetryHandler slept and retried; caller never saw 429\n",
		resp.StatusCode, d, f.seen.Load(), upstreamHits.Load())
	fmt.Printf("    Prefer headers that reached upstream: %v\n", lastPrefer.Load())

	// (c) 410 injected for a delta call: the caller must classify it; note real Graph says "40X-series ... syncStateNotFound".
	f = newFault(410, nil, `{"error":{"code":"SyncStateNotFound","message":"injected"}}`)
	resp, _ = get(&http.Client{Transport: preferRT{f}})
	fmt.Printf("(c) injected sync reset        : status=%d (body shape is OUR guess, not captured from Graph)\n", resp.StatusCode)

	// (d) token source failure never reaches the HTTP transport.
	cred := &failingCred{}
	prov, err := kauth.NewAzureIdentityAccessTokenProviderWithScopesAndValidHosts(cred, []string{"Mail.Read"}, []string{"graph.microsoft.com"})
	if err != nil {
		panic(err)
	}
	u, _ := url.Parse("https://graph.microsoft.com/v1.0/me/messages")
	upstreamHits.Store(0)
	_, err = prov.GetAuthorizationToken(context.Background(), u, nil)
	fmt.Printf("(d) kiota auth provider accepts any azcore.TokenCredential; injected credential error=%q credCalls=%d httpHits=%d\n",
		err, cred.calls.Load(), upstreamHits.Load())
}
