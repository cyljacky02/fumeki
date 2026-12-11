package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/jobs"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/registry"
	"github.com/cyljacky02/fumeki/internal/web"
)

func (a *App) Routes(server *web.Server) {
	query(server, "GET /api/v1/doctor", func(r *http.Request, actor access.Actor) (Diagnosis, error) {
		return a.Doctor(r.Context(), actor)
	})
	query(server, "GET /api/v1/graph/folders", func(r *http.Request, actor access.Actor) ([]mailsync.Folder, error) {
		return a.Mail.Folders(r.Context(), actor)
	})
	query(server, "GET /api/v1/scope", func(r *http.Request, actor access.Actor) (mailsync.Scope, error) {
		return a.Mail.Scope(r.Context(), actor)
	})
	server.Route("POST /api/v1/scope", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		var input mailsync.ScopeInput
		if err := web.Decode(w, r, &input); err != nil {
			return err
		}
		scope, err := a.Mail.SetScope(r.Context(), actor, input)
		return respond(w, http.StatusCreated, scope, err)
	})
	query(server, "GET /api/v1/intake", func(r *http.Request, actor access.Actor) ([]mailsync.Round, error) {
		return a.Mail.Rounds(r.Context(), actor, 30)
	})
	server.Route("POST /api/v1/intake", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		round, err := a.QueueIntake(r.Context(), actor)
		return respond(w, http.StatusAccepted, round, err)
	})
	query(server, "GET /api/v1/mail", func(r *http.Request, actor access.Actor) ([]mailsync.Item, error) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit < 1 || limit > 500 {
			limit = 150
		}
		return a.Mail.List(r.Context(), actor, limit)
	})
	query(server, "GET /api/v1/mail/{id}", func(r *http.Request, actor access.Actor) (evidence.Detail, error) {
		return a.Evidence.Detail(r.Context(), actor, r.PathValue("id"))
	})
	query(server, "GET /api/v1/mail/{id}/revisions/{revision}", func(r *http.Request, actor access.Actor) (*evidence.Revision, error) {
		return a.Evidence.Revision(r.Context(), actor, r.PathValue("id"), r.PathValue("revision"))
	})
	server.Route("POST /api/v1/mail/{id}/body", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		result, err := a.Evidence.Fetch(r.Context(), actor, r.PathValue("id"))
		return respond(w, http.StatusOK, result, err)
	})
	server.Route("POST /api/v1/mail/{id}/analyze", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		return accepted(w, a.QueueAnalysis(r.Context(), actor, r.PathValue("id")))
	})
	query(server, "GET /api/v1/registry", func(r *http.Request, actor access.Actor) (registry.Revision, error) {
		result, err := registry.Latest(r.Context(), a.DB, actor)
		if errors.Is(err, sql.ErrNoRows) {
			return registry.Revision{Systems: []registry.System{}}, nil
		}
		return result, err
	})
	query(server, "GET /api/v1/registry/{revision}", func(r *http.Request, actor access.Actor) (registry.Revision, error) {
		id, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
		if err != nil || id < 1 {
			return registry.Revision{}, web.Problem(http.StatusBadRequest, "invalid Registry revision")
		}
		return registry.Get(r.Context(), a.DB, actor, id)
	})
	server.Route("POST /api/v1/registry", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		var body json.RawMessage
		if err := web.Decode(w, r, &body); err != nil {
			return err
		}
		result, err := registry.Import(r.Context(), a.DB, actor, bytes.NewReader(body))
		return respond(w, http.StatusCreated, result, err)
	})
	server.Route("GET /api/v1/proposals", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		result, err := a.Decision.List(r.Context(), actor, r.URL.Query().Get("mail_id"))
		return respond(w, http.StatusOK, result, err)
	})
	query(server, "GET /api/v1/proposals/{basis}", func(r *http.Request, actor access.Actor) (decision.Basis, error) {
		ctx, basisID := r.Context(), r.PathValue("basis")
		if err := access.Check(ctx, a.DB, actor, "read", access.Resource{ID: basisID, Scope: "mailbox"}, true); err != nil {
			return decision.Basis{}, err
		}
		tx, err := a.DB.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return decision.Basis{}, err
		}
		defer tx.Rollback()
		basis, err := decision.GetBasisTx(ctx, tx, actor, basisID)
		if err != nil {
			return decision.Basis{}, err
		}
		return basis, tx.Commit()
	})
	query(server, "GET /api/v1/cases", func(r *http.Request, actor access.Actor) ([]cases.Case, error) {
		return a.Cases.List(r.Context(), actor)
	})
	query(server, "GET /api/v1/cases/{id}", func(r *http.Request, actor access.Actor) (cases.Detail, error) {
		return a.Cases.Detail(r.Context(), actor, r.PathValue("id"))
	})
	server.Route("POST /api/v1/cases/commit", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		var command cases.Command
		if err := web.Decode(w, r, &command); err != nil {
			return err
		}
		result, err := a.Cases.Commit(r.Context(), actor, command)
		var stale *cases.StaleError
		if errors.As(err, &stale) {
			return web.JSON(w, http.StatusConflict, map[string]any{"error": stale.Error(), "differences": stale.Differences})
		}
		return respond(w, http.StatusOK, result, err)
	})
	query(server, "GET /api/v1/jobs", func(r *http.Request, actor access.Actor) ([]jobs.Job, error) {
		if err := a.checkLocal(r.Context(), actor, "read", "jobs"); err != nil {
			return nil, err
		}
		return jobs.List(r.Context(), a.DB)
	})
	server.Route("POST /api/v1/jobs/{id}/retry", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		if err := a.checkLocal(r.Context(), actor, "manage", "jobs"); err != nil {
			return err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			return web.Problem(http.StatusBadRequest, "invalid job ID")
		}
		return accepted(w, jobs.Requeue(r.Context(), a.DB, id))
	})
	query(server, "GET /api/v1/health/sync", func(r *http.Request, actor access.Actor) (Health, error) {
		return a.Health(r.Context(), actor)
	})
	query(server, "GET /api/v1/mail/sync-config", func(r *http.Request, actor access.Actor) (mailsync.Settings, error) {
		return a.Mail.Settings(r.Context(), actor)
	})
	server.Route("PUT /api/v1/mail/sync-config", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		var input mailsync.Settings
		if err := web.Decode(w, r, &input); err != nil {
			return err
		}
		result, err := a.Mail.UpdateSettings(r.Context(), actor, input)
		return respond(w, http.StatusOK, result, err)
	})
	for _, kind := range []string{mailsync.RoundBackfill, mailsync.RoundReconcile} {
		server.Route("POST /api/v1/mail/"+kind, func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
			var input struct {
				Start time.Time `json:"start"`
				End   time.Time `json:"end"`
			}
			if err := web.Decode(w, r, &input); err != nil {
				return err
			}
			round, err := a.QueueRound(r.Context(), actor, kind, input.Start, input.End)
			return respond(w, http.StatusAccepted, round, err)
		})
	}
	query(server, "GET /api/v1/mail/gaps", func(r *http.Request, actor access.Actor) ([]mailsync.Gap, error) {
		return a.Mail.Gaps(r.Context(), actor)
	})
	query(server, "GET /api/v1/mail/coverage", func(r *http.Request, actor access.Actor) (mailsync.Coverage, error) {
		q := r.URL.Query()
		start, err1 := time.Parse(time.RFC3339, q.Get("start"))
		end, err2 := time.Parse(time.RFC3339, q.Get("end"))
		knownAt := a.Mail.Now()
		if raw := q.Get("known_at"); raw != "" {
			var err error
			if knownAt, err = time.Parse(time.RFC3339, raw); err != nil {
				return mailsync.Coverage{}, web.Problem(http.StatusBadRequest, "known_at must be RFC 3339")
			}
		}
		if err1 != nil || err2 != nil {
			return mailsync.Coverage{}, web.Problem(http.StatusBadRequest, "start and end must be RFC 3339")
		}
		return a.Mail.SyncCoverage(r.Context(), actor, mailsync.Mailbox{}, mailsync.Range{Start: start, End: end}, knownAt)
	})
	server.Route("GET /api/v1/mail/items/{id}/attachments/{attachment}", func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		content, err := a.Evidence.ReadAttachment(r.Context(), actor, r.PathValue("id"), r.PathValue("attachment"))
		if err != nil {
			return respond(w, http.StatusOK, nil, err)
		}
		// Download only: never rendered, sniffed or executed in the browser.
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": safeFilename(content.Name)}))
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Content-Length", strconv.Itoa(len(content.Data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(content.Data)
		return nil
	})
	query(server, "GET /api/v1/audit", func(r *http.Request, actor access.Actor) ([]audit.Record, error) {
		if err := a.checkLocal(r.Context(), actor, "manage", "audit"); err != nil {
			return nil, err
		}
		return audit.Recent(r.Context(), a.DB)
	})
}

// safeFilename keeps a download name printable and path-free.
func safeFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "attachment.bin"
	}
	return name
}

func (a *App) checkLocal(ctx context.Context, actor access.Actor, action access.Action, id string) error {
	return access.Check(ctx, a.DB, actor, action, access.Resource{Scope: "local", ID: id}, false)
}

func query[T any](server *web.Server, pattern string, run func(*http.Request, access.Actor) (T, error)) {
	server.Route(pattern, func(w http.ResponseWriter, r *http.Request, actor access.Actor) error {
		result, err := run(r, actor)
		return respond(w, http.StatusOK, result, err)
	})
}

func accepted(w http.ResponseWriter, err error) error {
	return respond(w, http.StatusAccepted, map[string]string{"status": "queued"}, err)
}

func respond(w http.ResponseWriter, status int, value any, err error) error {
	if err == nil {
		return web.JSON(w, status, value)
	}
	var failure *mailsync.Failure
	switch {
	case errors.As(err, &failure) && failure.Kind == mailsync.FailureTooLarge:
		return web.Problem(http.StatusRequestEntityTooLarge, failure.Error())
	case errors.Is(err, evidence.ErrAttachmentNotFound):
		return web.Problem(http.StatusNotFound, "attachment not found")
	case errors.Is(err, mailsync.ErrInvalidRange), errors.Is(err, mailsync.ErrInvalidSettings):
		return web.Problem(http.StatusBadRequest, err.Error())
	case errors.Is(err, mailsync.ErrFoldersBlocked), errors.Is(err, mailsync.ErrSourceChanged), errors.Is(err, mailsync.ErrIntakeBusy):
		return web.Problem(http.StatusConflict, err.Error())
	case errors.As(err, &failure):
		code := http.StatusServiceUnavailable
		if failure.Status == http.StatusTooManyRequests {
			code = http.StatusTooManyRequests
			if failure.RetryAfter > 0 {
				w.Header().Set("Retry-After", strconv.FormatInt(int64(failure.RetryAfter.Seconds()), 10))
			}
		}
		return web.Problem(code, failure.Error())
	case errors.Is(err, cases.ErrInvalid), errors.Is(err, mailsync.ErrInvalidScope):
		return web.Problem(http.StatusBadRequest, err.Error())
	case errors.Is(err, registry.ErrInvalidImport):
		return web.Problem(http.StatusBadRequest, "invalid System Registry import: check system names, owner names and stable IDs")
	case errors.Is(err, cases.ErrNotFound), errors.Is(err, mailsync.ErrNotFound):
		return web.Problem(http.StatusNotFound, "record not found")
	case errors.Is(err, cases.ErrConflict), errors.Is(err, cases.ErrAuthority), errors.Is(err, cases.ErrIdempotency), errors.Is(err, mailsync.ErrNoScope), errors.Is(err, evidence.ErrStale), errors.Is(err, ErrOutOfScope), errors.Is(err, mailsync.ErrOutOfScope), errors.Is(err, mailsync.ErrMailboxChanged), errors.Is(err, mailsync.ErrStaleItem), errors.Is(err, ErrRegistryRequired), errors.Is(err, ErrAlreadyAnalyzed):
		return web.Problem(http.StatusConflict, err.Error())
	case errors.Is(err, cases.ErrUnavailable):
		return web.Problem(http.StatusServiceUnavailable, err.Error())
	default:
		return err
	}
}
