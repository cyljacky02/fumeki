package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	} else if !errors.Is(err, store.ErrLocked) {
		t.Fatalf("second instance error = %v, want ErrLocked", err)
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
	if restored.Path() != filepath.Join(restored.Dir, "mailops.sqlite") {
		t.Fatalf("db.Path() = %q", restored.Path())
	}
	var value string
	if err := restored.Read.QueryRowContext(ctx, `SELECT value FROM test_fact WHERE id=1`).Scan(&value); err != nil || value != "known" {
		t.Fatalf("restored fact = %q, %v", value, err)
	}
}

func TestSQLiteURICrossPlatform(t *testing.T) {
	params := url.Values{"mode": {"ro"}}
	unixURI := store.SQLiteURI("/var/lib/mailops/my data/mailops.sqlite", params)
	if unixURI != "file:///var/lib/mailops/my%20data/mailops.sqlite?mode=ro" {
		t.Fatalf("unix URI = %q", unixURI)
	}
	winURI := store.SQLiteURI(`C:\Users\Alice\My Data\mailops.sqlite`, params)
	if winURI != "file:///C:/Users/Alice/My%20Data/mailops.sqlite?mode=ro" {
		t.Fatalf("windows URI = %q", winURI)
	}
}

func TestPrivateFilesInsideDataDirectory(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.ReadPrivateFile("config.json", 16<<10); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing config = %v, want os.ErrNotExist", err)
	}
	payload := []byte(`{"tenant":"organizations"}`)
	if err := db.WritePrivateFile("config.json", payload); err != nil {
		t.Fatal(err)
	}
	got, err := db.ReadPrivateFile("config.json", 16<<10)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read config = %q, %v", got, err)
	}
	// Nested private subdirectory (used by credential blobs).
	if err := db.WritePrivateFile(filepath.Join("credentials", "acct.sealed"), []byte("ciphertext")); err != nil {
		t.Fatal(err)
	}
	got, err = db.ReadPrivateFile(filepath.Join("credentials", "acct.sealed"), 1024)
	if err != nil || string(got) != "ciphertext" {
		t.Fatalf("nested read = %q, %v", got, err)
	}
	// Size limit enforced.
	if _, err := db.ReadPrivateFile("config.json", 4); err == nil {
		t.Fatal("oversized private file was read")
	}
	// Path traversal and absolute paths refused.
	for _, bad := range []string{"", "..", "../outside", "/etc/passwd", filepath.Join("credentials", "..", "..", "outside")} {
		if err := db.WritePrivateFile(bad, []byte("x")); err == nil {
			t.Errorf("WritePrivateFile(%q) succeeded", bad)
		}
		if _, err := db.ReadPrivateFile(bad, 64); err == nil {
			t.Errorf("ReadPrivateFile(%q) succeeded", bad)
		}
	}
	// Hardlink refused (Nlink != 1).
	link := filepath.Join(db.Dir, "linked.json")
	if err := os.Link(filepath.Join(db.Dir, "config.json"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReadPrivateFile("linked.json", 1024); err == nil {
		t.Fatal("hardlinked file was accepted")
	}
	if runtime.GOOS != "windows" {
		// Symlink refused inside data dir.
		outside := filepath.Join(t.TempDir(), "outside.json")
		if err := os.WriteFile(outside, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(db.Dir, "sym.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ReadPrivateFile("sym.json", 1024); err == nil {
			t.Fatal("symlink inside data dir was accepted")
		}
		// Overly permissive file refused.
		wide := filepath.Join(db.Dir, "wide.json")
		if err := os.WriteFile(wide, []byte("{}"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ReadPrivateFile("wide.json", 1024); err == nil {
			t.Fatal("0644 file inside data dir was accepted")
		}
	}
}

func TestOpenRefusesOverlyPermissiveExistingDirWithoutChmod(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode test; Windows DACL tested in platform_windows_test.go")
	}
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if db, err := store.Open(context.Background(), dir); err == nil {
		db.Close()
		t.Fatal("opened 0755 directory")
	} else if !strings.Contains(err.Error(), "0700") {
		t.Fatalf("unexpected error = %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0755 {
		t.Fatalf("Open mutated existing directory mode to %04o", info.Mode().Perm())
	}
}

func TestExternalSecretFileValidationAndKeygenHelper(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	keyPath := filepath.Join(root, "secrets", "cred.key")
	keyBytes := bytes.Repeat([]byte{0x42}, 32)
	if err := store.WritePrivateNewFile(keyPath, db.Dir, keyBytes); err != nil {
		t.Fatal(err)
	}
	// Must fail if file already exists.
	if err := store.WritePrivateNewFile(keyPath, db.Dir, keyBytes); err == nil {
		t.Fatal("WritePrivateNewFile overwrote an existing file")
	}
	// Must refuse writing inside db.Dir.
	if err := store.WritePrivateNewFile(filepath.Join(db.Dir, "bad.key"), db.Dir, keyBytes); err == nil {
		t.Fatal("WritePrivateNewFile allowed key inside data dir")
	}
	// Must refuse reading a key stored inside db.Dir.
	if err := db.WritePrivateFile("inside.key", keyBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadSecretFile(filepath.Join(db.Dir, "inside.key"), db.Dir, 128); err == nil {
		t.Fatal("ReadSecretFile allowed key inside data dir")
	}
	got, err := store.ReadSecretFile(keyPath, db.Dir, 128)
	if err != nil || !bytes.Equal(got, keyBytes) {
		t.Fatalf("ReadSecretFile = %x, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		// Kubernetes-style ..data symlink outside data dir and Git repo must work.
		k8sDir := filepath.Join(root, "k8s")
		realDir := filepath.Join(k8sDir, "..2026_12_09")
		if err := os.MkdirAll(realDir, 0700); err != nil {
			t.Fatal(err)
		}
		realKey := filepath.Join(realDir, "credential_key")
		if err := os.WriteFile(realKey, keyBytes, 0400); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("..2026_12_09", filepath.Join(k8sDir, "..data")); err != nil {
			t.Fatal(err)
		}
		linkKey := filepath.Join(k8sDir, "credential_key")
		if err := os.Symlink(filepath.Join("..data", "credential_key"), linkKey); err != nil {
			t.Fatal(err)
		}
		got, err := store.ReadSecretFile(linkKey, db.Dir, 128)
		if err != nil || !bytes.Equal(got, keyBytes) {
			t.Fatalf("Kubernetes symlink ReadSecretFile = %x, %v", got, err)
		}
		// World-readable 0444 secret must fail closed.
		wideKey := filepath.Join(root, "wide.key")
		if err := os.WriteFile(wideKey, keyBytes, 0444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(wideKey, 0444); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ReadSecretFile(wideKey, db.Dir, 128); err == nil {
			t.Fatal("ReadSecretFile accepted 0444 world-readable key")
		}
	}
}
