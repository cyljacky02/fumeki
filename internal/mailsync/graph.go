package mailsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type FailureKind string

const (
	FailureReauth        FailureKind = "reauth_required"
	FailureDenied        FailureKind = "permission_denied"
	FailureThrottled     FailureKind = "throttled"
	FailureUnavailable   FailureKind = "unavailable"
	FailureMissing       FailureKind = "not_found"
	FailureInvalid       FailureKind = "invalid_response"
	FailureGuard         FailureKind = "egress_denied"
	FailureKeychain      FailureKind = "keychain_unavailable"
	FailureOAuth         FailureKind = "oauth_blocked"
	FailureNotConfigured FailureKind = "graph_not_configured"
	// The token grants a scope beyond read-only access (for example
	// Mail.ReadWrite or Mail.Send). Ask IT for a Mail.Read-only client.
	FailureWriteScope FailureKind = "write_scope_granted"
)

// Failure excludes URLs, mail data, response bodies and upstream error strings.
// Detail may hold only a static non-secret operational hint (for example how to
// configure a credential store).
type Failure struct {
	Kind       FailureKind
	Status     int
	RetryAfter time.Duration
	Detail     string
}

func (f *Failure) Error() string {
	base := "graph: " + string(f.Kind)
	if f.Status != 0 {
		base = fmt.Sprintf("%s (HTTP %d)", base, f.Status)
	}
	if f.Detail != "" {
		return base + ": " + f.Detail
	}
	return base
}

func (f *Failure) Retryable() bool {
	return f.Kind == FailureThrottled || f.Kind == FailureUnavailable
}

type TokenSource interface {
	Token(context.Context) (string, error)
}

type TokenSourceFunc func(context.Context) (string, error)

func (fn TokenSourceFunc) Token(ctx context.Context) (string, error) { return fn(ctx) }

type Mailbox struct {
	TenantID string
	ID       string
}

// MailboxSource supplies the authenticated account behind /me. DeviceAuth
// implements both sources. Injected sources can provide a TARGETED identity.
type MailboxSource interface {
	Mailbox(context.Context) (Mailbox, error)
}

// MailboxTokenSource supplies the bearer only if it still represents the expected mailbox.
type MailboxTokenSource interface {
	TokenForMailbox(context.Context, Mailbox) (string, error)
}

type Graph struct {
	tokens TokenSource
	client *http.Client
}

func NewGraph(tokens TokenSource, transport http.RoundTripper) *Graph {
	if transport == nil {
		native := http.DefaultTransport.(*http.Transport).Clone()
		native.Proxy = nil
		transport = native
	}
	return &Graph{tokens: tokens, client: &http.Client{
		Timeout:       30 * time.Second,
		Transport:     readOnlyTransport{next: transport},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

const graphOrigin = "https://graph.microsoft.com"

type readOnlyTransport struct{ next http.RoundTripper }

func allowedGraphURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.Host != "graph.microsoft.com" || u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return false
	}
	// $expand could pull attachment bytes or other content into any read.
	if u.Query().Has("$expand") {
		return false
	}
	parts := strings.Split(u.EscapedPath(), "/")
	if len(parts) < 4 || parts[0] != "" || parts[1] != "v1.0" || parts[2] != "me" {
		return false
	}
	if len(parts) > 4 {
		segment, err := url.PathUnescape(parts[4])
		if err != nil || !validGraphID(segment) {
			return false
		}
	}
	switch parts[3] {
	case "mailFolders":
		switch {
		case len(parts) == 4 || len(parts) == 5:
			return true
		case len(parts) == 6:
			return parts[5] == "messages" || parts[5] == "childFolders"
		case len(parts) < 7 || parts[5] != "messages" || !validEscapedGraphID(parts[6]):
			return false
		case len(parts) == 7:
			// A message by ID, or the folder's messages/delta collection.
			return true
		case len(parts) == 8 && parts[7] == "attachments":
			return metadataOnlyAttachmentList(u.Query())
		case len(parts) == 9 && parts[7] == "attachments":
			// A single on-demand attachment read, authorized by the caller.
			return validEscapedGraphID(parts[8]) && u.RawQuery == ""
		}
	case "messages":
		return len(parts) == 5
	}
	return false
}

// metadataOnlyAttachmentList admits an attachments listing only with an
// explicit $select that excludes contentBytes, because Graph returns
// attachment bytes in the listing by default.
func metadataOnlyAttachmentList(q url.Values) bool {
	if q.Has("$expand") || len(q["$select"]) != 1 {
		return false
	}
	for _, field := range strings.Split(q.Get("$select"), ",") {
		switch strings.TrimSpace(field) {
		case "id", "name", "contentType", "size", "isInline", "lastModifiedDateTime":
		default:
			return false
		}
	}
	return true
}

func (t readOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !allowedGraphURL(req.URL) || (req.Host != "" && req.Host != "graph.microsoft.com") || req.Body != nil {
		return nil, &Failure{Kind: FailureGuard}
	}
	out := req.Clone(req.Context())
	out.Header.Del("X-HTTP-Method")
	out.Header.Del("X-HTTP-Method-Override")
	out.Header.Del("X-Method-Override")
	out.Header.Set("Prefer", `IdType="ImmutableId"`)
	if strings.HasSuffix(out.URL.Path, "/messages/delta") {
		out.Header.Add("Prefer", "odata.maxpagesize=50")
	}
	return t.next.RoundTrip(out)
}

func validEscapedGraphID(s string) bool {
	id, err := url.PathUnescape(s)
	return err == nil && validGraphID(id)
}

func validGraphID(id string) bool {
	if id == "" || len(id) > 2048 || id == "." || id == ".." {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-+=/", c)) {
			return false
		}
	}
	return true
}

func graphURL(path string, query url.Values) string {
	if len(query) == 0 {
		return graphOrigin + path
	}
	return graphOrigin + path + "?" + query.Encode()
}

func (g *Graph) mailbox(ctx context.Context) (Mailbox, error) {
	if g == nil || g.tokens == nil {
		return Mailbox{}, &Failure{Kind: FailureNotConfigured}
	}
	source, ok := g.tokens.(MailboxSource)
	if !ok {
		return Mailbox{}, &Failure{Kind: FailureReauth}
	}
	m, err := source.Mailbox(ctx)
	if err != nil {
		return Mailbox{}, safeTokenError(ctx, err)
	}
	if m.TenantID == "" || m.ID == "" {
		return Mailbox{}, &Failure{Kind: FailureReauth}
	}
	return m, nil
}

func safeTokenError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var failure *Failure
	if errors.As(err, &failure) {
		return failure
	}
	return &Failure{Kind: FailureReauth}
}

const maxGraphResponse = 12 << 20

// RejectedTokenRefresher refreshes credentials after Graph rejected an
// unexpired access token. DeviceAuth implements it.
type RejectedTokenRefresher interface {
	RefreshRejected(ctx context.Context, expected Mailbox, rejected string) (string, error)
}

func (g *Graph) get(ctx context.Context, target string, expected Mailbox, out any) error {
	if g == nil || g.tokens == nil {
		return &Failure{Kind: FailureNotConfigured}
	}
	var token string
	var err error
	if source, ok := g.tokens.(MailboxTokenSource); ok && expected != (Mailbox{}) {
		token, err = source.TokenForMailbox(ctx, expected)
	} else {
		token, err = g.tokens.Token(ctx)
	}
	if err != nil {
		return safeTokenError(ctx, err)
	}
	err = g.getWith(ctx, target, token, out)
	var failure *Failure
	refresher, ok := g.tokens.(RejectedTokenRefresher)
	if !ok || !errors.As(err, &failure) || failure.Status != http.StatusUnauthorized {
		return err
	}
	// Story 37: one controlled refresh, then one retry; never a loop.
	fresh, refreshErr := refresher.RefreshRejected(ctx, expected, token)
	if refreshErr != nil {
		return safeTokenError(ctx, refreshErr)
	}
	return g.getWith(ctx, target, fresh, out)
}

func (g *Graph) getWith(ctx context.Context, target, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil || !allowedGraphURL(req.URL) {
		return &Failure{Kind: FailureGuard}
	}
	if token == "" || strings.ContainsAny(token, "\r\n\t ") {
		return &Failure{Kind: FailureReauth}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	res, err := g.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var failure *Failure
		if errors.As(err, &failure) {
			return failure
		}
		return &Failure{Kind: FailureUnavailable}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return graphFailure(res.StatusCode, retryAfter(res.Header.Get("Retry-After"), time.Now()))
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxGraphResponse+1))
	if err != nil {
		return &Failure{Kind: FailureUnavailable}
	}
	if len(body) > maxGraphResponse || json.Unmarshal(body, out) != nil {
		return &Failure{Kind: FailureInvalid}
	}
	return nil
}

func graphFailure(status int, wait time.Duration) *Failure {
	f := &Failure{Status: status, Kind: FailureInvalid, RetryAfter: wait}
	switch {
	case status == http.StatusUnauthorized:
		f.Kind = FailureReauth
	case status == http.StatusForbidden:
		f.Kind = FailureDenied
	case status == http.StatusNotFound:
		f.Kind = FailureMissing
	case status == http.StatusGone:
		f.Kind = FailureResync
	case status == http.StatusTooManyRequests:
		f.Kind = FailureThrottled
	case status == http.StatusRequestTimeout || status >= 500:
		f.Kind = FailureUnavailable
	case status >= 300 && status < 400:
		f.Kind = FailureGuard
	}
	return f
}

func retryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 31); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

func checkContinuation(target, expectedPath string) error {
	if target == "" {
		return nil
	}
	u, err := url.Parse(target)
	if err != nil || !allowedGraphURL(u) || u.EscapedPath() != expectedPath || u.RawQuery == "" {
		return &Failure{Kind: FailureGuard}
	}
	return nil
}
