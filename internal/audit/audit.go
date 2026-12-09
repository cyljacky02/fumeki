// Package audit records sensitive reads and authorization denials.
package audit

import (
	"context"
	"database/sql"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

const Schema = `
CREATE TABLE audit_records (
 id INTEGER PRIMARY KEY, recorded_at TEXT NOT NULL, actor TEXT NOT NULL,
 action TEXT NOT NULL, scope TEXT NOT NULL, resource TEXT NOT NULL, outcome TEXT NOT NULL
);
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit_records BEGIN SELECT RAISE(ABORT,'immutable audit record'); END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit_records BEGIN SELECT RAISE(ABORT,'immutable audit record'); END;`

type Record struct {
	ID         int64  `json:"id"`
	RecordedAt string `json:"recordedAt"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	Scope      string `json:"scope"`
	Resource   string `json:"resource"`
	Outcome    string `json:"outcome"`
}

func Append(ctx context.Context, db *store.DB, r Record) error {
	return db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO audit_records(recorded_at,actor,action,scope,resource,outcome) VALUES(?,?,?,?,?,?)`, time.Now().UTC().Format(time.RFC3339Nano), r.Actor, r.Action, r.Scope, r.Resource, r.Outcome)
		return err
	})
}

func Recent(ctx context.Context, db *store.DB) ([]Record, error) {
	rows, err := db.Read.QueryContext(ctx, `SELECT id,recorded_at,actor,action,scope,resource,outcome FROM audit_records ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []Record{}
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.ID, &r.RecordedAt, &r.Actor, &r.Action, &r.Scope, &r.Resource, &r.Outcome); err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, rows.Err()
}
