// Package jobs implements the durable M1 worker queue.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	return db.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE jobs SET state='queued',available_at=0,attempts=0,reason='',retry_generation=retry_generation+1 WHERE id=? AND state IN ('retry_wait','needs_attention')`, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if n == 0 && err == nil {
			return sql.ErrNoRows
		}
		return err
	})
}

// Work runs one independently scheduled job at a time for a kind.
func Work(ctx context.Context, db *store.DB, kind string, handle func(context.Context, Job) error) error {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		claimed, err := claim(ctx, db, kind)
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
		workCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		err = handle(workCtx, claimed)
		if err == nil {
			err = workCtx.Err()
		}
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := complete(ctx, db, claimed, err); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func claim(ctx context.Context, db *store.DB, kind string) (Job, error) {
	var j Job
	var data string
	now := time.Now()
	err := db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `UPDATE jobs SET state='running',attempts=attempts+1,lease_until=?
  WHERE id=(SELECT id FROM jobs WHERE kind=? AND ((state IN ('queued','retry_wait') AND available_at<=?) OR (state='running' AND lease_until<=?)) ORDER BY priority DESC,id LIMIT 1)
  RETURNING id,kind,job_key,payload,attempts,retry_generation`, now.Add(11*time.Minute).UnixMilli(), kind, now.UnixMilli(), now.UnixMilli()).Scan(&j.ID, &j.Kind, &j.Key, &data, &j.Attempts, &j.RetryGeneration)
	})
	j.Payload = json.RawMessage(data)
	return j, err
}

func complete(ctx context.Context, db *store.DB, j Job, workErr error) error {
	var after int64
	state, reason := "succeeded", ""
	if workErr != nil {
		state = "needs_attention"
		reason = workErr.Error()
		var retry *retryable
		if errors.As(workErr, &retry) && j.Attempts < 5 {
			state = "retry_wait"
			delay := min(max(retry.after, time.Second<<j.Attempts), 24*time.Hour)
			after = time.Now().Add(delay).UnixMilli()
		}
	}
	return db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET state=?,reason=?,available_at=?,lease_until=NULL WHERE id=?`, state, reason, after, j.ID)
		return err
	})
}
