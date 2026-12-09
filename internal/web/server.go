// Package web serves the local operator and the versioned same-origin API.
package web

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/store"
)

const sessionCookie = "mailops_session"

type session struct {
	CSRF  string `json:"csrf"`
	until time.Time
}

type Server struct {
	db       *store.DB
	host     string
	key      string
	mux      *http.ServeMux
	mu       sync.Mutex
	sessions map[string]session
	denials  map[string]denialWindow
}

// denialWindow aggregates unauthenticated denial audits per reason.
type denialWindow struct {
	start      time.Time
	suppressed int
}

const denialAuditWindow = time.Minute

type Handler func(http.ResponseWriter, *http.Request, access.Actor) error

type clientError struct {
	status  int
	message string
}

func (e *clientError) Error() string           { return e.message }
func Problem(status int, message string) error { return &clientError{status, message} }

func New(db *store.DB, host string) (*Server, error) {
	ip, _, err := net.SplitHostPort(host)
	if err != nil || ip != "127.0.0.1" {
		return nil, errors.New("MailOps requires an IPv4 loopback listener")
	}
	s := &Server{db: db, host: host, key: rand.Text(), mux: http.NewServeMux(), sessions: make(map[string]session)}
	s.mux.HandleFunc("POST /api/v1/session", s.login)
	s.Route("GET /api/v1/session", func(w http.ResponseWriter, r *http.Request, _ access.Actor) error {
		session, _, _ := s.authenticate(r)
		return JSON(w, http.StatusOK, session)
	})
	s.Route("DELETE /api/v1/session", func(w http.ResponseWriter, r *http.Request, _ access.Actor) error {
		_, id, _ := s.authenticate(r)
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/api/v1", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	return s, nil
}

func (s *Server) LoginKey() string { return s.key }

func (s *Server) Route(pattern string, handle Handler) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		current, _, ok := s.authenticate(r)
		if !ok {
			s.deny(w, r, http.StatusUnauthorized, "local sign-in required")
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(current.CSRF)) != 1 {
			s.deny(w, r, http.StatusForbidden, "valid session token required")
			return
		}
		if err := handle(w, r, access.Operator()); err != nil {
			writeError(w, err)
		}
	})
}

func (s *Server) Assets(handler http.Handler) { s.mux.Handle("GET /", handler) }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self'; style-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	if r.Host != s.host {
		s.deny(w, r, http.StatusForbidden, "unexpected Host")
		return
	}
	origin := r.Header.Get("Origin")
	safeMethod := r.Method == http.MethodGet || r.Method == http.MethodHead
	if (!safeMethod || origin != "") && origin != "http://"+s.host {
		s.deny(w, r, http.StatusForbidden, "unexpected Origin")
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) authenticate(r *http.Request) (session, string, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return session{}, "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.sessions[cookie.Value]
	if ok && time.Now().After(found.until) {
		delete(s.sessions, cookie.Value)
		ok = false
	}
	return found, cookie.Value, ok
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Key string `json:"key"`
	}
	if err := Decode(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	if subtle.ConstantTimeCompare([]byte(request.Key), []byte(s.key)) != 1 {
		s.deny(w, r, http.StatusUnauthorized, "invalid local sign-in key")
		return
	}
	id := rand.Text()
	current := session{CSRF: rand.Text(), until: time.Now().Add(12 * time.Hour)}
	s.mu.Lock()
	for key, value := range s.sessions {
		if time.Now().After(value.until) {
			delete(s.sessions, key)
		}
	}
	if len(s.sessions) >= 32 {
		var oldestKey string
		var oldestTime time.Time
		for key, value := range s.sessions {
			if oldestTime.IsZero() || value.until.Before(oldestTime) {
				oldestKey, oldestTime = key, value.until
			}
		}
		delete(s.sessions, oldestKey)
	}
	s.sessions[id] = current
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/api/v1", MaxAge: 12 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	_ = JSON(w, http.StatusOK, current)
}

func (s *Server) deny(w http.ResponseWriter, r *http.Request, status int, message string) {
	actor, action := "unauthenticated", "http:"+message
	if _, _, ok := s.authenticate(r); ok {
		actor = access.Operator().ID
	} else if suppressed, record := s.admitDenialAudit(message, time.Now()); !record {
		writeError(w, Problem(status, message))
		return
	} else if suppressed > 0 {
		action = fmt.Sprintf("%s (+%d earlier denials not recorded individually)", action, suppressed)
	}
	// Use a constant resource descriptor because an unauthenticated URL can contain arbitrary data.
	if err := audit.Append(r.Context(), s.db, audit.Record{Actor: actor, Scope: "local", Action: action, Resource: "local-api", Outcome: "denied"}); err != nil {
		writeError(w, err)
		return
	}
	writeError(w, Problem(status, message))
}

// admitDenialAudit records the first unauthenticated denial per reason in each
// window, carrying the count suppressed during the previous window.
func (s *Server) admitDenialAudit(message string, now time.Time) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.denials == nil {
		s.denials = make(map[string]denialWindow)
	}
	current, seen := s.denials[message]
	if seen && now.Sub(current.start) < denialAuditWindow {
		current.suppressed++
		s.denials[message] = current
		return 0, false
	}
	s.denials[message] = denialWindow{start: now}
	return current.suppressed, true
}

func Decode(w http.ResponseWriter, r *http.Request, out any) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return Problem(http.StatusUnsupportedMediaType, "expected application/json")
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return Problem(http.StatusBadRequest, "invalid JSON request")
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Problem(http.StatusBadRequest, "expected exactly one JSON value")
	}
	return nil
}

func JSON(w http.ResponseWriter, status int, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	var client *clientError
	status, message := http.StatusInternalServerError, "internal operation failed"
	switch {
	case errors.As(err, &client):
		status, message = client.status, client.message
	case errors.Is(err, access.ErrDenied):
		status, message = http.StatusForbidden, "access denied"
	case errors.Is(err, sql.ErrNoRows):
		status, message = http.StatusNotFound, "record not found"
	}
	_ = JSON(w, status, map[string]string{"error": strings.TrimSpace(message)})
}
