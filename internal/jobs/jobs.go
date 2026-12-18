// Package jobs implements durable SQLite worker queues with leases,
// priorities, capped retry and operator requeue.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

const Schema = `
CREATE TABLE jobs (
 id INTEGER PRIMARY KEY, kind TEXT NOT NULL, job_key TEXT NOT NULL, payload TEXT NOT NULL,
 priority INTEGER NOT NULL, state TEXT NOT NULL DEFAULT 'queued', attempts INTEGER NOT NULL DEFAULT 0,
 available_at INTEGER NOT NULL DEFAULT 0, lease_until INTEGER, reason TEXT NOT NULL DEFAULT '',
 retry_generation INTEGER NOT NULL DEFAULT 0,
 UNIQUE(kind,job_key)
);
CREATE INDEX jobs_ready ON jobs(kind,state,available_at,priority,id);`

type Job struct {
	ID              int64           `json:"id"`
	Kind            string          `json:"kind"`
	Key             string          `json:"-"`
	Payload         json.RawMessage `json:"-"`
	Attempts        int             `json:"attempts"`
	RetryGeneration int             `json:"-"`
	State           string          `json:"state"`
	Reason          string          `json:"reason"`
}

type retryable struct {
	err   error
	after time.Duration
}

func (r *retryable) Error() string               { return r.err.Error() }
func (r *retryable) Unwrap() error               { return r.err }
func Retry(err error, after time.Duration) error { return &retryable{err, after} }

type deferred struct {
	err   error
	after time.Duration
}

func (d *deferred) Error() string { return d.err.Error() }
func (d *deferred) Unwrap() error { return d.err }

// Defer reschedules a job after a wait its owner bounds itself (for example
// per-folder backoff inside a mail round) without spending the job's own
// retry attempts.
func Defer(err error, after time.Duration) error { return &deferred{err, after} }

func Enqueue(ctx context.Context, tx *sql.Tx, kind, key string, payload any, priority int) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO jobs(kind,job_key,payload,priority) VALUES(?,?,?,?) ON CONFLICT(kind,job_key) DO NOTHING`, kind, key, string(body), priority)
	return err
}

// Submit enqueues a job, or reports the existing job with the same key and
// whether this call inserted it.
func Submit(ctx context.Context, tx *sql.Tx, kind, key string, payload any, priority int) (Job, bool, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return Job{}, false, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO jobs(kind,job_key,payload,priority) VALUES(?,?,?,?) ON CONFLICT(kind,job_key) DO NOTHING`, kind, key, string(body), priority)
	if err != nil {
		return Job{}, false, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return Job{}, false, err
	}
	j := Job{Kind: kind, Key: key}
	err = tx.QueryRowContext(ctx, `SELECT id,attempts,state,reason FROM jobs WHERE kind=? AND job_key=?`, kind, key).Scan(&j.ID, &j.Attempts, &j.State, &j.Reason)
	return j, inserted == 1, err
}

func Recover(ctx context.Context, db *store.DB) error {
	return db.Write(ctx, func(tx *sql.Tx) error {
		// The instance lock precludes other live workers at startup.
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state='queued',lease_until=NULL WHERE state='running'`)
		return err
	})
}

func List(ctx context.Context, db *store.DB) ([]Job, error) {
	rows, err := db.Read.QueryContext(ctx, `SELECT id,kind,attempts,state,reason FROM jobs WHERE state<>'succeeded' ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Job{}
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.Kind, &j.Attempts, &j.State, &j.Reason); err != nil {
			return nil, err
		}
		result = append(result, j)
	}
	return result, rows.Err()
}

func Requeue(ctx context.Context, db *store.DB, id int64) error {
	return db.Write(ctx, func(tx *sql.Tx) error { return RequeueTx(ctx, tx, id) })
}

// RequeueTx requeues a retry_wait or needs_attention job inside the
// caller's transaction, so the owner of the work can reopen it atomically.
func RequeueTx(ctx context.Context, tx *sql.Tx, id int64) error {
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET state='queued',available_at=0,attempts=0,reason='',retry_generation=retry_generation+1 WHERE id=? AND state IN ('retry_wait','needs_attention')`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if n == 0 && err == nil {
		return sql.ErrNoRows
	}
	return err
}

// GetTx reads one job.
func GetTx(ctx context.Context, tx *sql.Tx, id int64) (Job, error) {
	j := Job{ID: id}
	var payload string
	err := tx.QueryRowContext(ctx, `SELECT kind,job_key,payload,attempts,state,reason FROM jobs WHERE id=?`, id).Scan(&j.Kind, &j.Key, &payload, &j.Attempts, &j.State, &j.Reason)
	j.Payload = json.RawMessage(payload)
	return j, err
}

// StateOf reports the state and reason of the job with this kind and key
// (sql.ErrNoRows when there is none).
func StateOf(ctx context.Context, db *store.DB, kind, key string) (state, reason string, err error) {
	err = db.Read.QueryRowContext(ctx, `SELECT state,reason FROM jobs WHERE kind=? AND job_key=?`, kind, key).Scan(&state, &reason)
	return state, reason, err
}

type options struct {
	now     func() time.Time
	timeout time.Duration
	poll    time.Duration
}

type Option func(*options)

// WithClock injects the clock (the TARGETED clock seam).
func WithClock(now func() time.Time) Option { return func(o *options) { o.now = now } }

// WithTimeout bounds one job run; the lease is renewed while it runs.
func WithTimeout(d time.Duration) Option { return func(o *options) { o.timeout = d } }

const (
	leaseDuration = 2 * time.Minute
	maxAttempts   = 5
	maxRetryAfter = time.Hour
	maxBackoff    = 15 * time.Minute
)

// Work runs one independently scheduled job at a time for a kind. Each kind
// has its own worker, so a slow or failing kind (Codex analysis) never
// blocks another (mail sync, evidence, reconciliation).
func Work(ctx context.Context, db *store.DB, kind string, handle func(context.Context, Job) error, opts ...Option) error {
	o := options{now: time.Now, timeout: 10 * time.Minute, poll: 500 * time.Millisecond}
	for _, opt := range opts {
		opt(&o)
	}
	ticker := time.NewTicker(o.poll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		claimed, err := claim(ctx, db, kind, o.now())
		if errors.Is(err, sql.ErrNoRows) {
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
			continue
		}
		if err != nil {
			return err
		}
		workCtx, cancel := context.WithTimeout(ctx, o.timeout)
		renewed := make(chan struct{})
		go func() {
			defer close(renewed)
			renew := time.NewTicker(leaseDuration / 4)
			defer renew.Stop()
			for {
				select {
				case <-workCtx.Done():
					return
				case <-renew.C:
					_ = db.Write(workCtx, func(tx *sql.Tx) error {
						_, err := tx.ExecContext(workCtx, `UPDATE jobs SET lease_until=? WHERE id=? AND state='running'`, o.now().Add(leaseDuration).UnixMilli(), claimed.ID)
						return err
					})
				}
			}
		}()
		err = handle(workCtx, claimed)
		if err == nil {
			err = workCtx.Err()
		}
		cancel()
		<-renewed
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := complete(ctx, db, claimed, err, o.now()); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func claim(ctx context.Context, db *store.DB, kind string, now time.Time) (Job, error) {
	var j Job
	var data string
	err := db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE jobs SET state='running',attempts=attempts+1,lease_until=?
  WHERE id=(SELECT id FROM jobs WHERE kind=? AND ((state IN ('queued','retry_wait') AND available_at<=?) OR (state='running' AND lease_until<=?)) ORDER BY priority DESC,id LIMIT 1)
  RETURNING id,kind,job_key,payload,attempts,retry_generation`, now.Add(leaseDuration).UnixMilli(), kind, now.UnixMilli(), now.UnixMilli()).Scan(&j.ID, &j.Kind, &j.Key, &data, &j.Attempts, &j.RetryGeneration)
	})
	j.Payload = json.RawMessage(data)
	return j, err
}

// RetryDelay honours an upstream Retry-After (capped at one hour); without
// one it applies capped exponential backoff with jitter.
func RetryDelay(after time.Duration, attempts int) time.Duration {
	if after > 0 {
		return min(after, maxRetryAfter)
	}
	base := min(time.Second<<min(attempts, 20), maxBackoff)
	return base/2 + rand.N(base/2+1)
}

func complete(ctx context.Context, db *store.DB, j Job, workErr error, now time.Time) error {
	var after int64
	state, reason := "succeeded", ""
	var wait *deferred
	if errors.As(workErr, &wait) {
		return db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET state='retry_wait',reason=?,available_at=?,lease_until=NULL,attempts=max(attempts-1,0) WHERE id=?`,
				wait.Error(), now.Add(min(max(wait.after, time.Second), maxRetryAfter)).UnixMilli(), j.ID)
			return err
		})
	}
	if workErr != nil {
		state = "needs_attention"
		reason = workErr.Error()
		var retry *retryable
		if errors.As(workErr, &retry) && j.Attempts < maxAttempts {
			state = "retry_wait"
			after = now.Add(RetryDelay(retry.after, j.Attempts)).UnixMilli()
		}
	}
	return db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state=?,reason=?,available_at=?,lease_until=NULL WHERE id=?`, state, reason, after, j.ID)
		return err
	})
}

// KindBacklog counts unfinished jobs for one queue.
type KindBacklog struct {
	Kind           string `json:"kind"`
	Queued         int    `json:"queued"`
	Running        int    `json:"running"`
	RetryWait      int    `json:"retry_wait"`
	NeedsAttention int    `json:"needs_attention"`
}

// Backlog reports the Processing Backlog by job kind.
func Backlog(ctx context.Context, db *store.DB) ([]KindBacklog, error) {
	rows, err := db.Read.QueryContext(ctx, `SELECT kind,
		sum(state='queued'),sum(state='running'),sum(state='retry_wait'),sum(state='needs_attention')
		FROM jobs WHERE state<>'succeeded' GROUP BY kind ORDER BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KindBacklog{}
	for rows.Next() {
		var b KindBacklog
		if err := rows.Scan(&b.Kind, &b.Queued, &b.Running, &b.RetryWait, &b.NeedsAttention); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
