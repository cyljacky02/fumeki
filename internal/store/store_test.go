package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/cyljacky02/fumeki/internal/store"
)

func TestSingleInstanceAndDurableCommits(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "data")
	migrations := []string{`CREATE TABLE test_fact (id INTEGER PRIMARY KEY, value TEXT NOT NULL)`}
	db, err := store.Open(ctx, dir, migrations...)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if other, err := store.Open(ctx, dir, migrations...); err == nil {
		other.Close()
		t.Fatal("second instance acquired the data directory")
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO test_fact VALUES (1,'known')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, dir, migrations...)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var value string
	if err := restored.Read.QueryRowContext(ctx, `SELECT value FROM test_fact WHERE id=1`).Scan(&value); err != nil || value != "known" {
		t.Fatalf("restored fact = %q, %v", value, err)
	}
}
