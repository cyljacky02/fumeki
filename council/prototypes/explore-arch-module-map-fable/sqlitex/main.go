package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func open(path, extra string) *sql.DB {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(2000)"+extra)
	must(err)
	return db
}

func main() {
	dir, _ := os.MkdirTemp("", "mx")
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "m.db")
	ctx := context.Background()

	// ---- schema: tables "owned" by different modules
	root := open(path, "&_pragma=foreign_keys(1)")
	_, err := root.Exec(`
CREATE TABLE mailbox_item(id TEXT PRIMARY KEY, rev INT NOT NULL);            -- mailsync(+evidence)
CREATE TABLE checkpoint(folder TEXT PRIMARY KEY, cursor TEXT NOT NULL);       -- mailsync
CREATE TABLE job(id INTEGER PRIMARY KEY, kind TEXT, key TEXT UNIQUE, state TEXT DEFAULT 'queued'); -- jobs
CREATE TABLE config_pointer(kind TEXT PRIMARY KEY, version INT NOT NULL);     -- config/registry
CREATE TABLE case_event(id INTEGER PRIMARY KEY, case_id TEXT, idem TEXT UNIQUE, ruleset_version INT, body TEXT); -- ledger
CREATE TABLE audit(id INTEGER PRIMARY KEY, actor TEXT, action TEXT, at TEXT DEFAULT CURRENT_TIMESTAMP);
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT,'audit is append-only'); END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit BEGIN SELECT RAISE(ABORT,'audit is append-only'); END;
CREATE TABLE parent(id INTEGER PRIMARY KEY);
CREATE TABLE child(id INTEGER PRIMARY KEY, p INT REFERENCES parent(id));
INSERT INTO config_pointer VALUES('ruleset',1);
INSERT INTO checkpoint VALUES('inbox','c0');
`)
	must(err)

	// ---- A1: each module owns its own handle + plain (deferred) BeginTx
	fmt.Println("A1 per-module handles, deferred tx (read-then-write) vs concurrent writer:")
	modX, modY := open(path, ""), open(path, "")
	tx, err := modX.BeginTx(ctx, nil)
	must(err)
	var v int
	must(tx.QueryRow(`SELECT version FROM config_pointer WHERE kind='ruleset'`).Scan(&v)) // stale check read
	_, err = modY.Exec(`UPDATE config_pointer SET version=2 WHERE kind='ruleset'`)         // other module commits
	must(err)
	_, err = tx.Exec(`INSERT INTO case_event(case_id,idem,ruleset_version,body) VALUES('c1','k1',?,'x')`, v)
	fmt.Printf("   module X write after module Y commit -> err=%v (busy_timeout=2000ms did not help)\n", err)
	tx.Rollback()

	// ---- A1b: same flow through one shared write helper using BEGIN IMMEDIATE on a single writer conn
	fmt.Println("A1b shared writer helper (BEGIN IMMEDIATE, 1 conn): stale check inside tx")
	w := open(path, "&_pragma=foreign_keys(1)&_txlock=immediate")
	w.SetMaxOpenConns(1)
	withTx := func(fn func(*sql.Tx) error) error {
		tx, err := w.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	errStale := errors.New("stale: ruleset version changed")
	commitProposal := func(basisVersion int, idem string) error {
		return withTx(func(tx *sql.Tx) error {
			var cur int
			if err := tx.QueryRow(`SELECT version FROM config_pointer WHERE kind='ruleset'`).Scan(&cur); err != nil {
				return err
			}
			if cur != basisVersion {
				return errStale
			}
			_, err := tx.Exec(`INSERT INTO case_event(case_id,idem,ruleset_version,body) VALUES('c1',?,?,'x')`, idem, cur)
			return err
		})
	}
	fmt.Printf("   proposal computed on v1 after switch to v2 -> %v\n", commitProposal(1, "k2"))
	fmt.Printf("   proposal computed on v2 -> %v\n", commitProposal(2, "k3"))
	fmt.Printf("   replay same idempotency key -> %v\n", commitProposal(2, "k3"))

	// ---- A2: foreign_keys is per connection; a pool silently loses it
	fmt.Println("A2 foreign_keys per connection:")
	p := open(path, "") // no DSN pragma
	p.SetMaxOpenConns(2)
	c1, _ := p.Conn(ctx)
	c2, _ := p.Conn(ctx)
	c1.ExecContext(ctx, `PRAGMA foreign_keys=ON`)
	_, e1 := c1.ExecContext(ctx, `INSERT INTO child(p) VALUES(999)`)
	_, e2 := c2.ExecContext(ctx, `INSERT INTO child(p) VALUES(999)`)
	fmt.Printf("   conn1 (pragma set)  orphan insert -> %v\n   conn2 (same pool)   orphan insert -> %v\n", e1, e2)
	c1.Close()
	c2.Close()

	// ---- A3: atomic sync page spanning mailsync tables + jobs table, with injected abort
	fmt.Println("A3 atomic page (records + jobs + checkpoint) owned by mailsync, jobs participates via tx:")
	enqueueTx := func(tx *sql.Tx, kind, key string) error { // jobs module's only write entry for callers
		_, err := tx.Exec(`INSERT INTO job(kind,key) VALUES(?,?) ON CONFLICT(key) DO NOTHING`, kind, key)
		return err
	}
	commitPage := func(ids []string, next string, abortBeforeCheckpoint bool) error {
		return withTx(func(tx *sql.Tx) error {
			for _, id := range ids {
				if _, err := tx.Exec(`INSERT INTO mailbox_item(id,rev) VALUES(?,1) ON CONFLICT(id) DO NOTHING`, id); err != nil {
					return err
				}
				if err := enqueueTx(tx, "content_fetch", "fetch:"+id); err != nil {
					return err
				}
			}
			if abortBeforeCheckpoint {
				return errors.New("injected abort")
			}
			_, err := tx.Exec(`UPDATE checkpoint SET cursor=? WHERE folder='inbox'`, next)
			return err
		})
	}
	count := func() string {
		var a, b int
		var c string
		root.QueryRow(`SELECT count(*) FROM mailbox_item`).Scan(&a)
		root.QueryRow(`SELECT count(*) FROM job`).Scan(&b)
		root.QueryRow(`SELECT cursor FROM checkpoint`).Scan(&c)
		return fmt.Sprintf("items=%d jobs=%d cursor=%s", a, b, c)
	}
	fmt.Printf("   abort   -> %v ; %s\n", commitPage([]string{"m1", "m2"}, "c1", true), count())
	fmt.Printf("   commit  -> %v ; %s\n", commitPage([]string{"m1", "m2"}, "c1", false), count())
	fmt.Printf("   replay  -> %v ; %s\n", commitPage([]string{"m1", "m2"}, "c1", false), count())

	// ---- A5: append-only audit enforced by schema
	fmt.Println("A5 append-only audit trigger:")
	root.Exec(`INSERT INTO audit(actor,action) VALUES('op','deny:read_body')`)
	_, eu := root.Exec(`UPDATE audit SET action='x'`)
	_, ed := root.Exec(`DELETE FROM audit`)
	fmt.Printf("   update -> %v\n   delete -> %v\n", eu, ed)

	// ---- A6: SQLite-level exclusive lock as "single instance" vs. a second handle in the same process
	fmt.Println("A6 locking_mode=EXCLUSIVE as instance lock:")
	for _, d := range []*sql.DB{root, modX, modY, w, p} {
		d.Close()
	}
	ex := open(path, "&_pragma=locking_mode(EXCLUSIVE)")
	ex.SetMaxOpenConns(1)
	_, err = ex.Exec(`INSERT INTO audit(actor,action) VALUES('op','start')`)
	fmt.Printf("   owner write -> %v\n", err)
	other := open(path, "")
	var n int
	err = other.QueryRow(`SELECT count(*) FROM audit`).Scan(&n)
	fmt.Printf("   second handle (same process, e.g. a read-model pool) read -> %v\n", err)
}
