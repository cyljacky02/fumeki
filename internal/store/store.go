// Package store owns local SQLite connections, migration and write transactions.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

const kernel = `
CREATE TABLE instance (id INTEGER PRIMARY KEY CHECK(id=1), epoch INTEGER NOT NULL, state TEXT NOT NULL);
INSERT INTO instance VALUES (1,1,'active');
CREATE TABLE commit_clock (id INTEGER PRIMARY KEY CHECK(id=1), seq INTEGER NOT NULL);
INSERT INTO commit_clock VALUES (1,0);`

var ErrLocked = errors.New("another MailOps instance holds this data directory")

type DB struct {
	Read     *sql.DB
	Dir      string
	writer   *sql.DB
	lock     *os.File
	once     sync.Once
	closeErr error
	Version  int
}

func Open(ctx context.Context, dir string, migrations ...string) (*DB, error) {
	full, err := protectedDirectory(dir)
	if err != nil {
		return nil, err
	}
	lock, err := privateFile(filepath.Join(full, "instance.lock"))
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("lock data directory: %w", err)
	}
	db := &DB{Dir: full, lock: lock}
	if err := db.open(ctx, append([]string{kernel}, migrations...)); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func (db *DB) open(ctx context.Context, migrations []string) error {
	path := filepath.Join(db.Dir, "mailops.sqlite")
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			f, err := privateFile(path + suffix)
			if err != nil {
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	f, err := privateFile(path)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", Path: path}
	params := url.Values{"_pragma": {"foreign_keys(1)", "busy_timeout(5000)", "synchronous(FULL)"}}
	params.Set("_txlock", "immediate")
	uri.RawQuery = params.Encode()
	db.writer, err = sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	db.writer.SetMaxOpenConns(1)
	db.writer.SetMaxIdleConns(1)
	var journal string
	if err := db.writer.QueryRowContext(ctx, `PRAGMA journal_mode=WAL`).Scan(&journal); err != nil {
		return err
	}
	if !strings.EqualFold(journal, "wal") {
		return errors.New("SQLite WAL unavailable")
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&db.Version); err != nil {
			return err
		}
		if db.Version < 0 || db.Version > len(migrations) {
			return errors.New("database schema is unsupported by this build")
		}
		for i, migration := range migrations[db.Version:] {
			if _, err := tx.ExecContext(ctx, migration); err != nil {
				return fmt.Errorf("migration %d: %w", db.Version+i+1, err)
			}
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version=%d`, len(migrations)))
		return err
	}); err != nil {
		return err
	}
	db.Version = len(migrations)
	var state string
	if err := db.writer.QueryRowContext(ctx, `SELECT state FROM instance WHERE id=1`).Scan(&state); err != nil {
		return err
	}
	if state != "active" {
		return errors.New("database instance requires validation")
	}
	params.Del("_txlock")
	params.Set("mode", "ro")
	params.Add("_pragma", "query_only(1)")
	uri.RawQuery = params.Encode()
	db.Read, err = sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	db.Read.SetMaxOpenConns(4)
	return db.Read.PingContext(ctx)
}

func (db *DB) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := db.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func NextCommit(ctx context.Context, tx *sql.Tx) (int64, error) {
	var seq int64
	err := tx.QueryRowContext(ctx, `UPDATE commit_clock SET seq=seq+1 WHERE id=1 RETURNING seq`).Scan(&seq)
	return seq, err
}

func (db *DB) Close() error {
	db.once.Do(func() {
		if db.Read != nil {
			db.closeErr = errors.Join(db.closeErr, db.Read.Close())
		}
		if db.writer != nil {
			db.closeErr = errors.Join(db.closeErr, db.writer.Close())
		}
		db.closeErr = errors.Join(db.closeErr, db.lock.Close())
	})
	return db.closeErr
}

func outsideRepository(dir string) error {
	for p := dir; ; p = filepath.Dir(p) {
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			return errors.New("MailOps data directory must be outside a Git repository")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

func protectedDirectory(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("data directory is required")
	}
	full, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := outsideRepository(full); err != nil {
		return "", err
	}
	// Resolve the existing ancestor before creating any part of a path.
	for p := full; ; p = filepath.Dir(p) {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			tail, err := filepath.Rel(p, full)
			if err != nil {
				return "", err
			}
			full = filepath.Join(resolved, tail)
			break
		}
		if !errors.Is(err, os.ErrNotExist) || p == filepath.Dir(p) {
			return "", err
		}
	}
	if err := outsideRepository(full); err != nil {
		return "", err
	}
	if err := os.MkdirAll(full, 0700); err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() || !info.IsDir() || info.Mode().Perm() != 0700 {
		return "", errors.New("data directory must be owned by the current OS user with mode 0700")
	}
	return full, nil
}

func privateFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		_ = f.Close()
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0777 != 0600 || stat.Nlink != 1 || int(stat.Uid) != os.Geteuid() {
		_ = f.Close()
		return nil, fmt.Errorf("%s must be a private, singly-linked file", filepath.Base(path))
	}
	return f, nil
}
