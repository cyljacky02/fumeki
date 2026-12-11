package mailsync

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const requestedScopes = "openid profile offline_access https://graph.microsoft.com/Mail.Read"

// DeviceAuth uses the Entra OAuth 2.0 device-code flow for a public client.
// The access token and refresh token are stored together through SecretStore.
type DeviceAuth struct {
	tenant   string
	clientID string
	cacheKey string
	secrets  SecretStore
	client   *http.Client
	mu       sync.Mutex
	cached   *credentials
}

type DevicePrompt struct {
	VerificationURI string
	UserCode        string
	ExpiresIn       time.Duration
}

type AuthStatus struct {
	SignedIn bool     `json:"signed_in"`
	Scopes   []string `json:"scopes"`
}

type credentials struct {
	Access  string    `json:"access_token"`
	Refresh string    `json:"refresh_token"`
	Expiry  time.Time `json:"expires_at"`
	Scopes  []string  `json:"scopes"`
	Mailbox Mailbox   `json:"mailbox"`
}

func NewDeviceAuth(tenantID, clientID string, secrets SecretStore) (*DeviceAuth, error) {
	tenantID, clientID = strings.ToLower(strings.TrimSpace(tenantID)), strings.ToLower(strings.TrimSpace(clientID))
	if (tenantID != "organizations" && !isUUID(tenantID)) || !isUUID(clientID) {
		return nil, &Failure{Kind: FailureNotConfigured}
	}
	if secrets == nil {
		secrets = unavailableSecretStore{detail: "credential store is not configured"}
	}
	sum := sha256.Sum256([]byte(tenantID + "/" + clientID))
	native := http.DefaultTransport.(*http.Transport).Clone()
	native.Proxy = nil
	return &DeviceAuth{tenant: tenantID, clientID: clientID, cacheKey: hex.EncodeToString(sum[:]), secrets: secrets, client: &http.Client{
		Timeout: 25 * time.Second, Transport: native,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func isUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, ch := range id {
		switch i {
		case 8, 13, 18, 23:
			if ch != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdef", ch) {
				return false
			}
		}
	}
	return true
}

func (a *DeviceAuth) Login(ctx context.Context, show func(DevicePrompt)) error {
	return a.login(ctx, show, nil)
}

func (a *DeviceAuth) login(ctx context.Context, show func(DevicePrompt), permit func(Mailbox) error) error {
	if show == nil {
		return &Failure{Kind: FailureOAuth}
	}
	if err := a.secrets.Check(ctx); err != nil {
		return secretStoreFailure(err, "credential store unavailable")
	}
	var device struct {
		Code     string `json:"device_code"`
		UserCode string `json:"user_code"`
		URI      string `json:"verification_uri"`
		Expires  int    `json:"expires_in"`
		Interval int    `json:"interval"`
	}
	_, err := a.post(ctx, "devicecode", url.Values{"client_id": {a.clientID}, "scope": {requestedScopes}}, &device)
	if err != nil {
		return err
	}
	u, parseErr := url.Parse(device.URI)
	if parseErr != nil || u.Scheme != "https" || u.User != nil || u.Host != "microsoft.com" || u.Path != "/devicelogin" || u.RawQuery != "" || u.Fragment != "" || device.Code == "" || len(device.UserCode) > 32 || device.UserCode == "" || device.Expires <= 0 || device.Expires > 1800 {
		return &Failure{Kind: FailureInvalid}
	}
	for _, char := range device.UserCode {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-", char) {
			return &Failure{Kind: FailureInvalid}
		}
	}
	lifetime := time.Duration(device.Expires) * time.Second
	show(DevicePrompt{VerificationURI: u.String(), UserCode: device.UserCode, ExpiresIn: lifetime})
	pollCtx, cancel := context.WithTimeout(ctx, lifetime)
	defer cancel()
	interval := time.Duration(max(5, device.Interval)) * time.Second
	for {
		timer := time.NewTimer(interval)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &Failure{Kind: FailureReauth}
		case <-timer.C:
		}
		var result oauthTokens
		code, err := a.post(pollCtx, "token", url.Values{
			"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "client_id": {a.clientID}, "device_code": {device.Code},
		}, &result)
		if code == "authorization_pending" {
			continue
		}
		if code == "slow_down" {
			interval += 5 * time.Second
			continue
		}
		if err != nil {
			return err
		}
		set, err := a.assemble(result, nil)
		if err != nil {
			return err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if permit != nil {
			if err := permit(set.Mailbox); err != nil {
				return err
			}
		}
		return a.save(ctx, set)
	}
}

func (a *DeviceAuth) Status(ctx context.Context) (AuthStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.secrets.Check(ctx); err != nil {
		return AuthStatus{}, secretStoreFailure(err, "credential store unavailable")
	}
	set, err := a.token(ctx)
	if err != nil {
		return AuthStatus{}, err
	}
	return AuthStatus{SignedIn: true, Scopes: append([]string(nil), set.Scopes...)}, nil
}

func (a *DeviceAuth) Mailbox(ctx context.Context) (Mailbox, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set, err := a.token(ctx)
	if err != nil {
		return Mailbox{}, err
	}
	return set.Mailbox, nil
}

func (a *DeviceAuth) Token(ctx context.Context) (string, error) {
	return a.TokenForMailbox(ctx, Mailbox{})
}

func (a *DeviceAuth) TokenForMailbox(ctx context.Context, expected Mailbox) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set, err := a.token(ctx)
	if err != nil {
		return "", err
	}
	if expected != (Mailbox{}) && set.Mailbox != expected {
		return "", &Failure{Kind: FailureDenied}
	}
	return set.Access, nil
}

// RefreshRejected handles Graph rejecting an unexpired access token (HTTP
// 401): it performs one refresh-token grant, unless another caller already
// replaced the rejected token, and returns the current token. A failed
// grant returns the token endpoint's redacted failure (reauth_required for
// invalid_grant).
func (a *DeviceAuth) RefreshRejected(ctx context.Context, expected Mailbox, rejected string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	set, err := a.token(ctx)
	if err != nil {
		return "", err
	}
	if set.Access == rejected {
		a.cached.Expiry = time.Time{} // force the refresh-token grant
		if set, err = a.token(ctx); err != nil {
			return "", err
		}
	}
	if expected != (Mailbox{}) && set.Mailbox != expected {
		return "", &Failure{Kind: FailureDenied}
	}
	return set.Access, nil
}

func (a *DeviceAuth) token(ctx context.Context) (*credentials, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.cached == nil {
		raw, err := a.secrets.Load(ctx, a.cacheKey)
		if errors.Is(err, ErrSecretNotFound) {
			return nil, &Failure{Kind: FailureReauth}
		}
		if err != nil {
			return nil, secretStoreFailure(err, "credential store read failed")
		}
		var set credentials
		if json.Unmarshal(raw, &set) != nil || set.Access == "" || set.Refresh == "" || !isUUID(set.Mailbox.TenantID) || !isUUID(set.Mailbox.ID) || !validScopes(set.Scopes) || (a.tenant != "organizations" && a.tenant != set.Mailbox.TenantID) {
			return nil, &Failure{Kind: FailureReauth}
		}
		a.cached = &set
	}
	if time.Until(a.cached.Expiry) > time.Minute {
		return a.cached, nil
	}
	var result oauthTokens
	_, err := a.post(ctx, "token", url.Values{
		"grant_type": {"refresh_token"}, "client_id": {a.clientID}, "refresh_token": {a.cached.Refresh}, "scope": {requestedScopes},
	}, &result)
	if err != nil {
		return nil, err
	}
	set, err := a.assemble(result, a.cached)
	if err != nil {
		return nil, err
	}
	if err := a.save(ctx, set); err != nil {
		return nil, err
	}
	return set, nil
}

func (a *DeviceAuth) save(ctx context.Context, set *credentials) error {
	raw, err := json.Marshal(set)
	if err != nil {
		return &Failure{Kind: FailureKeychain}
	}
	defer clear(raw)
	if err := a.secrets.Save(ctx, a.cacheKey, raw); err != nil {
		return secretStoreFailure(err, "credential store write failed")
	}
	a.cached = set
	return nil
}

type oauthTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	IDToken string `json:"id_token"`
	Scopes  string `json:"scope"`
	Type    string `json:"token_type"`
	Expires int    `json:"expires_in"`
}

func validScopes(scopes []string) bool { return admitScopes(scopes) == nil }

// admitScopes accepts a token that grants Mail.Read plus only read-only
// identity or *.Read/*.ReadBasic Graph scopes. Microsoft returns every scope
// already consented for the client, so extra read grants are tolerated (the
// egress guard still limits use to GET mail folders and messages). Any other
// scope, including a non-Graph resource, may carry write capability and blocks
// sign-in with a distinct reason.
func admitScopes(scopes []string) error {
	var mail bool
	for _, scope := range scopes {
		name := strings.ToLower(scope)
		if strings.Contains(name, "/") {
			trimmed, ok := strings.CutPrefix(name, graphOrigin+"/")
			if !ok {
				return &Failure{Kind: FailureWriteScope}
			}
			name = trimmed
		}
		switch {
		case name == "mail.read":
			mail = true
		case name == "openid", name == "profile", name == "offline_access", name == "email":
		case readOnlyScope(name):
		default:
			return &Failure{Kind: FailureWriteScope}
		}
	}
	if !mail {
		return &Failure{Kind: FailureDenied}
	}
	return nil
}

func readOnlyScope(name string) bool {
	parts := strings.Split(name, ".")
	if len(parts) < 2 || parts[0] == "" {
		return false
	}
	switch strings.Join(parts[1:], ".") {
	case "read", "readbasic", "read.all", "readbasic.all", "read.shared", "readbasic.shared", "read.selected":
		return true
	}
	return false
}

func (a *DeviceAuth) assemble(result oauthTokens, prior *credentials) (*credentials, error) {
	if result.Access == "" || !strings.EqualFold(result.Type, "Bearer") || result.Expires <= 0 || result.Expires > 86400 {
		return nil, &Failure{Kind: FailureInvalid}
	}
	scopes := strings.Fields(result.Scopes)
	if len(scopes) == 0 && prior != nil {
		scopes = prior.Scopes
	}
	if err := admitScopes(scopes); err != nil {
		return nil, err
	}
	set := &credentials{Access: result.Access, Refresh: result.Refresh, Scopes: scopes, Expiry: time.Now().Add(time.Duration(result.Expires) * time.Second)}
	if prior != nil {
		set.Mailbox = prior.Mailbox
		if set.Refresh == "" {
			set.Refresh = prior.Refresh
		}
	}
	if result.IDToken != "" {
		m, err := a.tokenMailbox(result.IDToken)
		if err != nil {
			return nil, err
		}
		if prior != nil && prior.Mailbox != m {
			return nil, &Failure{Kind: FailureDenied}
		}
		set.Mailbox = m
	}
	if set.Refresh == "" || set.Mailbox == (Mailbox{}) {
		return nil, &Failure{Kind: FailureReauth}
	}
	return set, nil
}

func (a *DeviceAuth) tokenMailbox(token string) (Mailbox, error) {
	// This ID token comes directly from the fixed Entra token endpoint over TLS.
	// OIDC permits TLS server validation in place of signature validation for
	// this direct token-endpoint response. It is never accepted from the UI.
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[2] == "" {
		return Mailbox{}, &Failure{Kind: FailureInvalid}
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Tenant string `json:"tid"`
		Object string `json:"oid"`
		Aud    string `json:"aud"`
		Iss    string `json:"iss"`
		Expiry int64  `json:"exp"`
	}
	if err != nil || json.Unmarshal(body, &claims) != nil || !isUUID(claims.Tenant) || !isUUID(claims.Object) || claims.Aud != a.clientID || claims.Iss != fmt.Sprintf("https://login.microsoftonline.com/%s/v2.0", claims.Tenant) || claims.Expiry <= time.Now().Unix() || (a.tenant != "organizations" && claims.Tenant != a.tenant) {
		return Mailbox{}, &Failure{Kind: FailureInvalid}
	}
	return Mailbox{TenantID: claims.Tenant, ID: claims.Object}, nil
}

func (a *DeviceAuth) post(ctx context.Context, endpoint string, form url.Values, target any) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://login.microsoftonline.com/"+a.tenant+"/oauth2/v2.0/"+endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", &Failure{Kind: FailureOAuth}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := a.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &Failure{Kind: FailureUnavailable}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(body) > (1<<20) {
		return "", &Failure{Kind: FailureInvalid}
	}
	if res.StatusCode == 200 {
		if json.Unmarshal(body, target) != nil {
			return "", &Failure{Kind: FailureInvalid}
		}
		return "", nil
	}
	var denied struct {
		Code string `json:"error"`
	}
	_ = json.Unmarshal(body, &denied)
	failure := &Failure{Kind: FailureOAuth, Status: res.StatusCode}
	switch denied.Code {
	case "authorization_declined", "access_denied", "consent_required", "unauthorized_client":
		failure.Kind = FailureDenied
	case "expired_token", "invalid_grant", "interaction_required", "login_required":
		failure.Kind = FailureReauth
	}
	if res.StatusCode == 429 || res.StatusCode >= 500 {
		failure = graphFailure(res.StatusCode, retryAfter(res.Header.Get("Retry-After"), time.Now()))
	}
	return denied.Code, failure
}
