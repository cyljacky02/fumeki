// Package store owns local SQLite connections, migration, single-instance locking,
// and OS-hardened private file storage.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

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
	lock     io.Closer
	once     sync.Once
	closeErr error
	Version  int
}

func Open(ctx context.Context, dir string, migrations ...string) (*DB, error) {
	full, err := protectedDirectory(dir)
	if err != nil {
		return nil, err
	}
	lock, err := acquireInstanceLock(filepath.Join(full, "instance.lock"))
	if err != nil {
		return nil, err
	}
	db := &DB{Dir: full, lock: lock}
	if err := db.open(ctx, append([]string{kernel}, migrations...)); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// Path returns the canonical path to the local SQLite database file.
func (db *DB) Path() string {
	return filepath.Join(db.Dir, "mailops.sqlite")
}

// SQLiteURI builds a cross-platform RFC 3986 file:/// URI accepted by modernc.org/sqlite.
func SQLiteURI(path string, params url.Values) string {
	slashed := filepath.ToSlash(path)
	if isWindowsDrivePath(slashed) {
		slashed = strings.ReplaceAll(slashed, `\`, "/")
	}
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	escaped := (&url.URL{Path: slashed}).EscapedPath()
	uri := "file://" + escaped
	if len(params) > 0 {
		uri += "?" + params.Encode()
	}
	return uri
}

func isWindowsDrivePath(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	return (p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')
}

func (db *DB) open(ctx context.Context, migrations []string) error {
	path := db.Path()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			f, err := openPrivateFile(path + suffix)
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
	f, err := openPrivateFile(path)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	params := url.Values{"_pragma": {"foreign_keys(1)", "busy_timeout(5000)", "synchronous(FULL)"}}
	params.Set("_txlock", "immediate")
	db.writer, err = sql.Open("sqlite", SQLiteURI(path, params))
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
	db.Read, err = sql.Open("sqlite", SQLiteURI(path, params))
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
		if db.lock != nil {
			db.closeErr = errors.Join(db.closeErr, db.lock.Close())
		}
	})
	return db.closeErr
}

// ReadPrivateFile validates and reads a private regular file inside db.Dir.
// Returns os.ErrNotExist when absent.
func (db *DB) ReadPrivateFile(rel string, maxBytes int64) ([]byte, error) {
	target, err := db.privateTarget(rel)
	if err != nil {
		return nil, err
	}
	return readPrivateFile(target, maxBytes)
}

// WritePrivateFile atomically writes a private file inside db.Dir, ensuring
// any parent subdirectory within db.Dir is also hardened.
func (db *DB) WritePrivateFile(rel string, data []byte) error {
	target, err := db.privateTarget(rel)
	if err != nil {
		return err
	}
	parent := filepath.Dir(target)
	if parent != db.Dir {
		if err := ensurePrivateSubdirTree(db.Dir, parent); err != nil {
			return err
		}
	}
	return writePrivateFileAtomic(parent, filepath.Base(target), data)
}

func (db *DB) privateTarget(rel string) (string, error) {
	if db == nil || db.Dir == "" {
		return "", errors.New("database is not open")
	}
	if rel == "" || filepath.IsAbs(rel) || isWindowsDrivePath(rel) || strings.HasPrefix(rel, `\`) || strings.HasPrefix(rel, "/") {
		return "", errors.New("private file path must be relative to the data directory")
	}
	cleaned := filepath.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", errors.New("private file path escapes the data directory")
	}
	target := filepath.Join(db.Dir, cleaned)
	check, err := filepath.Rel(db.Dir, target)
	if err != nil || check == "." || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", errors.New("private file path escapes the data directory")
	}
	return target, nil
}

func ensurePrivateSubdirTree(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return errors.New("subdirectory escapes data directory")
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if err := ensurePrivateDir(cur); err != nil {
			return err
		}
	}
	return nil
}

// ReadSecretFile validates and reads an external operator-provisioned secret
// file (for example MAILOPS_CREDENTIAL_KEY_FILE or MAILOPS_LOGIN_KEY_FILE).
// Both the configured path and its symlink target must stay outside
// forbiddenDir (typically db.Dir) and outside any Git repository.
func ReadSecretFile(path, forbiddenDir string, maxBytes int64) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("secret file path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := checkOutsideForbiddenAndGit(abs, forbiddenDir); err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	if err := checkOutsideForbiddenAndGit(resolved, forbiddenDir); err != nil {
		return nil, err
	}
	return readExternalSecretFile(resolved, maxBytes)
}

// WritePrivateNewFile creates a brand-new private file at path (outside
// forbiddenDir and outside any Git repository). Fails if the file already exists.
func WritePrivateNewFile(path, forbiddenDir string, data []byte) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("output path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := checkOutsideForbiddenAndGit(abs, forbiddenDir); err != nil {
		return err
	}
	resolved, err := resolveWithAncestors(abs)
	if err != nil {
		return err
	}
	if err := checkOutsideForbiddenAndGit(resolved, forbiddenDir); err != nil {
		return err
	}
	return writeNewPrivateFile(resolved, data)
}

func checkOutsideForbiddenAndGit(path, forbiddenDir string) error {
	if filepath.Base(path) == ".git" {
		return errors.New("MailOps data and secret files must be outside a Git repository")
	}
	if err := outsideRepository(filepath.Dir(path)); err != nil {
		return err
	}
	if forbiddenDir == "" {
		return nil
	}
	base, err := filepath.Abs(forbiddenDir)
	if err != nil {
		return err
	}
	if resolved, err := resolveWithAncestors(base); err == nil {
		base = resolved
	}
	if isWithinDir(path, base) {
		return errors.New("secret file must be outside the MailOps data directory")
	}
	return nil
}

func isWithinDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func outsideRepository(dir string) error {
	for p := dir; ; p = filepath.Dir(p) {
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			return errors.New("MailOps data and secret files must be outside a Git repository")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if p == filepath.Dir(p) {
			return nil
		}
	}
}

func resolveWithAncestors(full string) (string, error) {
	resolved, _, err := resolveWithAncestorsAndExisting(full)
	return resolved, err
}

func resolveWithAncestorsAndExisting(full string) (string, string, error) {
	for p := full; ; p = filepath.Dir(p) {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			tail, err := filepath.Rel(p, full)
			if err != nil {
				return "", "", err
			}
			return filepath.Join(resolved, tail), resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) || p == filepath.Dir(p) {
			return "", "", err
		}
	}
}

func protectedDirectory(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("data directory is required")
	}
	if isUNCPath(dir) {
		return "", errors.New("MailOps data directory must be on a local filesystem (UNC network paths are unsupported)")
	}
	full, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if isUNCPath(full) {
		return "", errors.New("MailOps data directory must be on a local filesystem (UNC network paths are unsupported)")
	}
	if err := outsideRepository(full); err != nil {
		return "", err
	}
	full, ancestor, err := resolveWithAncestorsAndExisting(full)
	if err != nil {
		return "", err
	}
	if err := outsideRepository(full); err != nil {
		return "", err
	}
	if err := verifyLocalFilesystem(ancestor); err != nil {
		return "", err
	}
	if err := ensurePrivateDir(full); err != nil {
		return "", err
	}
	if err := verifyLocalFilesystem(full); err != nil {
		return "", err
	}
	return full, nil
}

func isUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

// ResetPrivateSubdir clears any leftover files from a named subdirectory
// inside db.Dir and recreates it with OS-enforced private permissions (0700 on
// Unix; protected NTFS DACLs + Owner=CurrentUser on Windows, ADR 0012).
func (db *DB) ResetPrivateSubdir(name string) (string, error) {
	full, err := db.privateSubdirPath(name)
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(full); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", errors.New("private subdirectory must be a directory, not a symlink or file")
		}
		if err := os.RemoveAll(full); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := ensurePrivateDir(full); err != nil {
		return "", err
	}
	return full, nil
}

// NewPrivateTempDir creates a unique private scratch directory inside a named
// private subdirectory of db.Dir, hardened by ensurePrivateDir.
func (db *DB) NewPrivateTempDir(parentSubdir, prefix string) (string, error) {
	parent, err := db.privateSubdirPath(parentSubdir)
	if err != nil {
		return "", err
	}
	if err := ensurePrivateDir(parent); err != nil {
		return "", err
	}
	if prefix == "" || strings.ContainsAny(prefix, `/\:`) || strings.Contains(prefix, "..") {
		return "", errors.New("invalid scratch directory prefix")
	}
	var suffix [12]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("scratch directory entropy unavailable: %w", err)
	}
	child := filepath.Join(parent, prefix+hex.EncodeToString(suffix[:]))
	if !isWithinDir(child, parent) {
		return "", errors.New("scratch directory escapes parent")
	}
	if err := ensurePrivateDir(child); err != nil {
		return "", err
	}
	return child, nil
}

func (db *DB) privateSubdirPath(name string) (string, error) {
	if db == nil || db.Dir == "" {
		return "", errors.New("store data directory unavailable")
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
		return "", errors.New("invalid private subdirectory name")
	}
	full := filepath.Join(db.Dir, name)
	if !isWithinDir(full, db.Dir) || full == db.Dir {
		return "", errors.New("private subdirectory escapes data directory")
	}
	return full, nil
}

func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errors.New("invalid read limit")
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("file exceeds maximum allowed size")
	}
	return data, nil
}
