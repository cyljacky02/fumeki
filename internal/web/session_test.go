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
	server, err := web.New(db, "127.0.0.1:10971")
	if err != nil {
		t.Fatal(err)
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
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("invalid session cookie: %v", cookies)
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
	server, err := web.New(db, "127.0.0.1:10971")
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
