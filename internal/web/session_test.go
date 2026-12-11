package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/store"
	"github.com/cyljacky02/fumeki/internal/web"
)

func TestLocalSessionOriginAndCSRF(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), audit.Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server, err := web.New(db, web.Config{BoundAddr: "127.0.0.1:10971"})
	if err != nil {
		t.Fatal(err)
	}
	if server.PublicOrigin() != "http://127.0.0.1:10971" {
		t.Fatalf("PublicOrigin = %q", server.PublicOrigin())
	}
	requestCount := 0
	server.Route("POST /api/v1/test", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		if !access.Allowed(actor, "review", access.Resource{Scope: "mailbox"}) {
			t.Fatal("local role not issued")
		}
		requestCount++
		return web.JSON(w, http.StatusOK, struct{}{})
	})
	send := func(path, host, origin, csrf, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}
	const host = "127.0.0.1:10971"
	const origin = "http://" + host
	login := `{"key":` + strconvQuote(server.LoginKey()) + `}`
	checks := []struct {
		path, host, origin, csrf, body string
		cookie                         *http.Cookie
		status                         int
	}{
		{"/api/v1/session", "disallowed.test", origin, "", login, nil, 403},
		{"/api/v1/session", host, "http://disallowed.test", "", login, nil, 403},
		{"/api/v1/test", host, origin, "", "{}", nil, 401},
	}
	for _, check := range checks {
		if got := send(check.path, check.host, check.origin, check.csrf, check.body, check.cookie); got.Code != check.status {
			t.Fatalf("got %d want %d: %s", got.Code, check.status, got.Body)
		}
	}
	result := send("/api/v1/session", host, origin, "", login, nil)
	if result.Code != 200 {
		t.Fatalf("login %d: %s", result.Code, result.Body)
	}
	cookies := result.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("invalid session cookie: %+v", cookies)
	}
	var session struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &session); err != nil || session.CSRF == "" {
		t.Fatal("no CSRF token")
	}
	if got := send("/api/v1/test", host, origin, "", "{}", cookies[0]); got.Code != 403 {
		t.Fatalf("missing CSRF gave %d", got.Code)
	}
	if got := send("/api/v1/test", host, origin, session.CSRF, "{}", cookies[0]); got.Code != 200 {
		t.Fatalf("valid action gave %d", got.Code)
	}
	if requestCount != 1 {
		t.Fatalf("actions %d", requestCount)
	}
	records, err := audit.Recent(ctx, db)
	if err != nil || len(records) != 4 {
		t.Fatalf("denials %+v, %v", records, err)
	}
}

func TestContainerBindingPublicOriginTLSAndRateThrottle(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), audit.Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Invalid configurations must fail closed.
	for _, bad := range []web.Config{
		{BoundAddr: "0.0.0.0:10971"},                                                 // non-loopback without PublicOrigin
		{BoundAddr: "0.0.0.0:10971", PublicOrigin: "http://mailops.internal"},        // non-loopback plaintext HTTP
		{BoundAddr: "0.0.0.0:10971", PublicOrigin: "https://*.internal"},             // wildcard
		{BoundAddr: "0.0.0.0:10971", PublicOrigin: "https://mailops.internal/app"},   // path
		{BoundAddr: "0.0.0.0:10971", PublicOrigin: "https://user@mailops.internal"},  // userinfo
		{BoundAddr: "0.0.0.0:10971", PublicOrigin: "http://0.0.0.0:10971"},           // unspecified IP
		{BoundAddr: "127.0.0.1:10971", LoginKey: "too-short"},                        // weak login key
		{BoundAddr: "127.0.0.1:10971", LoginKey: "whitespace inside key 0123456789"}, // whitespace in key
	} {
		if _, err := web.New(db, bad); err == nil {
			t.Errorf("web.New(%+v) succeeded, want failure", bad)
		}
	}

	// Container published loopback port (Docker -p 127.0.0.1:18080:10971).
	dockerLocal, err := web.New(db, web.Config{BoundAddr: "0.0.0.0:10971", PublicOrigin: "http://127.0.0.1:18080"})
	if err != nil {
		t.Fatalf("docker loopback config failed: %v", err)
	}
	if dockerLocal.PublicOrigin() != "http://127.0.0.1:18080" {
		t.Fatalf("docker PublicOrigin = %q", dockerLocal.PublicOrigin())
	}

	// TLS reverse-proxied container.
	const key = "0123456789abcdef0123456789abcdef"
	proxied, err := web.New(db, web.Config{
		BoundAddr:    "0.0.0.0:10971",
		PublicOrigin: "https://MailOps.Internal:443",
		LoginKey:     key,
	})
	if err != nil {
		t.Fatalf("proxied config failed: %v", err)
	}
	if proxied.PublicOrigin() != "https://mailops.internal" {
		t.Fatalf("canonical PublicOrigin = %q, want https://mailops.internal", proxied.PublicOrigin())
	}
	// Rejects bound address Host, mismatched scheme Origin, Sec-Fetch-Site: cross-site, and ignores X-Forwarded-Host.
	badHost := httptest.NewRequest(http.MethodPost, "http://0.0.0.0:10971/api/v1/session", strings.NewReader(`{"key":"`+key+`"}`))
	badHost.Header.Set("Origin", "https://mailops.internal")
	badHost.Header.Set("X-Forwarded-Host", "mailops.internal")
	badHost.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	proxied.ServeHTTP(rec, badHost)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("spoofed X-Forwarded-Host got %d, want 403", rec.Code)
	}

	crossSite := httptest.NewRequest(http.MethodPost, "https://mailops.internal/api/v1/session", strings.NewReader(`{"key":"`+key+`"}`))
	crossSite.Header.Set("Origin", "https://mailops.internal")
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSite.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	proxied.ServeHTTP(rec, crossSite)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Sec-Fetch-Site cross-site got %d, want 403", rec.Code)
	}

	// Accepts proxy Host with :443, sets Secure cookie on BOTH login and logout.
	loginReq := httptest.NewRequest(http.MethodPost, "https://mailops.internal:443/api/v1/session", strings.NewReader(`{"key":"`+key+`"}`))
	loginReq.Header.Set("Origin", "https://mailops.internal")
	loginReq.Header.Set("Sec-Fetch-Site", "same-origin")
	loginReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	proxied.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxied login = %d: %s", rec.Code, rec.Body)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatalf("https login cookie = %+v, want Secure+HttpOnly", cookies)
	}
	var sess struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sess)
	logoutReq := httptest.NewRequest(http.MethodDelete, "https://mailops.internal/api/v1/session", nil)
	logoutReq.Header.Set("Origin", "https://mailops.internal")
	logoutReq.Header.Set("X-CSRF-Token", sess.CSRF)
	logoutReq.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	proxied.ServeHTTP(rec, logoutReq)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("proxied logout = %d", rec.Code)
	}
	logoutCookies := rec.Result().Cookies()
	if len(logoutCookies) != 1 || !logoutCookies[0].Secure || logoutCookies[0].MaxAge != -1 {
		t.Fatalf("https logout cookie = %+v, want Secure+MaxAge=-1", logoutCookies)
	}

	// Repeated invalid login keys trigger bounded 429 throttle.
	throttled := false
	for range 20 {
		req := httptest.NewRequest(http.MethodPost, "https://mailops.internal/api/v1/session", strings.NewReader(`{"key":"wrong"}`))
		req.Header.Set("Origin", "https://mailops.internal")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		proxied.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			throttled = true
			break
		}
	}
	if !throttled {
		t.Fatal("repeated failed logins were never rate-throttled")
	}
}

func strconvQuote(value string) string { data, _ := json.Marshal(value); return string(data) }

// TARGETED (ER-10): any web page can send cross-site requests to loopback.
// Unauthenticated rejections are still refused every time, but each reason is
// audited at most once per window with a count, so they cannot grow the
// append-only audit table without bound.
func TestUnauthenticatedDenialAuditsAreAggregated(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), audit.Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server, err := web.New(db, web.Config{BoundAddr: "127.0.0.1:10971"})
	if err != nil {
		t.Fatal(err)
	}
	server.Route("POST /api/v1/test", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		return web.JSON(w, http.StatusOK, struct{}{})
	})
	for i := 0; i < 500; i++ {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:10971/api/v1/test", strings.NewReader(`{}`))
		req.Header.Set("Origin", "https://evil.example")
		res := httptest.NewRecorder()
		server.ServeHTTP(res, req)
		if res.Code != http.StatusForbidden {
			t.Fatalf("request %d = %d", i, res.Code)
		}
	}
	var rows int
	if err := db.Read.QueryRow(`SELECT count(*) FROM audit_records WHERE outcome='denied'`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("denial audit rows = %d (want 1 aggregated): %v", rows, err)
	}
}
