package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"modernc.org/sqlite"

	"github.com/cyljacky02/fumeki/internal/store"
)

const sqliteBusySnapshot = 517 // SQLITE_BUSY | (2<<8)

func busyError(err error) bool {
	if err == nil {
		return false
	}
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code()&0xff == 5 {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "database is locked") || strings.Contains(text, "busy") || strings.Contains(text, "(517)")
}

// TARGETED (SB-02a): read-then-write transactions through the single
// immediate writer, interleaved with long-lived snapshot readers, never fail
// with SQLITE_BUSY or SQLITE_BUSY_SNAPSHOT and lose no increments.
func TestTARGETEDConcurrentWritersAndStaleReadersNeverBusy(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), `CREATE TABLE counter (id INTEGER PRIMARY KEY CHECK(id=1), value INTEGER NOT NULL); INSERT INTO counter VALUES (1,0);`)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const writers, readers = 64, 8
	var group sync.WaitGroup
	errs := make(chan error, writers+readers)
	stop := make(chan struct{})
	for range readers {
		group.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				// A read transaction holds its WAL snapshot across writer commits.
				tx, err := db.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
				if err != nil {
					errs <- fmt.Errorf("reader begin: %w", err)
					return
				}
				var first, second int
				err = tx.QueryRowContext(ctx, `SELECT value FROM counter`).Scan(&first)
				if err == nil {
					err = tx.QueryRowContext(ctx, `SELECT value FROM counter`).Scan(&second)
				}
				_ = tx.Rollback()
				if err != nil {
					errs <- fmt.Errorf("reader: %w", err)
					return
				}
				if first != second {
					errs <- fmt.Errorf("reader snapshot moved from %d to %d", first, second)
					return
				}
			}
		})
	}
	var writerGroup sync.WaitGroup
	for range writers {
		writerGroup.Go(func() {
			errs <- db.Write(ctx, func(tx *sql.Tx) error {
				var v int
				if err := tx.QueryRowContext(ctx, `SELECT value FROM counter WHERE id=1`).Scan(&v); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `UPDATE counter SET value=? WHERE id=1`, v+1)
				return err
			})
		})
	}
	writerGroup.Wait()
	close(stop)
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			if busyError(err) {
				t.Fatalf("single-writer design hit SQLITE_BUSY: %v", err)
			}
			t.Fatal(err)
		}
	}
	var final int
	if err := db.Read.QueryRowContext(ctx, `SELECT value FROM counter`).Scan(&final); err != nil || final != writers {
		t.Fatalf("final counter = %d, %v; want %d", final, err, writers)
	}
}

// TARGETED (SB-02a, hazard control): a DEFERRED transaction on a second
// connection whose read snapshot predates a writer commit fails its upgrade
// with SQLITE_BUSY_SNAPSHOT, which busy_timeout does not retry. This is the
// failure the immediate single writer avoids.
func TestTARGETEDDeferredUpgradeHitsBusySnapshot(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"), `CREATE TABLE counter (id INTEGER PRIMARY KEY CHECK(id=1), value INTEGER NOT NULL); INSERT INTO counter VALUES (1,0);`)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	uri := url.URL{Scheme: "file", Path: filepath.Join(db.Dir, "mailops.sqlite"), RawQuery: url.Values{"_pragma": {"busy_timeout(5000)"}, "_txlock": {"deferred"}}.Encode()}
	raw, err := sql.Open("sqlite", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	stale, err := raw.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Rollback()
	var v int
	if err := stale.QueryRowContext(ctx, `SELECT value FROM counter`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE counter SET value=value+1`)
		return err
	}); err != nil {
		t.Fatalf("immediate writer blocked by a reader snapshot: %v", err)
	}
	_, err = stale.ExecContext(ctx, `UPDATE counter SET value=?`, v+1)
	var se *sqlite.Error
	if !errors.As(err, &se) || se.Code() != sqliteBusySnapshot {
		t.Fatalf("stale deferred upgrade error = %v, want SQLITE_BUSY_SNAPSHOT (517)", err)
	}
}
