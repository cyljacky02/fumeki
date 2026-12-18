package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

func TestDoctorWorksWithExplicitDataDirWhenHomeIsUnset(t *testing.T) {
	// Containers running as an arbitrary UID frequently have HOME unset.
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("MAILOPS_DATA_DIR", "")
	dir := filepath.Join(t.TempDir(), "data")
	var out bytes.Buffer
	if err := run(context.Background(), []string{"doctor", "-data-dir", dir}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("doctor with unset HOME failed: %v\n%s", err, out.String())
	}
	var diag map[string]any
	if err := json.Unmarshal(out.Bytes(), &diag); err != nil {
		t.Fatalf("invalid doctor JSON: %v\n%s", err, out.String())
	}
	if diag["database"] != filepath.Join(dir, "mailops.sqlite") && !strings.HasSuffix(diag["database"].(string), string(filepath.Separator)+"mailops.sqlite") {
		t.Fatalf("database path = %v", diag["database"])
	}
	graph, _ := diag["graph"].(map[string]any)
	if graph["credential_store"] == nil || graph["credential_store"] == "" {
		t.Fatalf("doctor omitted credential_store: %+v", graph)
	}

	// Pre-setup doctor must surface an invalid credential key file fail-closed.
	out.Reset()
	if err := run(context.Background(), []string{"doctor", "-data-dir", dir, "-credential-key-file", filepath.Join(t.TempDir(), "missing.key")}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("doctor with missing key file errored: %v", err)
	}
	if !strings.Contains(out.String(), "keychain_unavailable") || !strings.Contains(out.String(), `"credential_store": "sealed-key-file"`) {
		t.Fatalf("doctor did not report pre-setup credential key blocker:\n%s", out.String())
	}
}

func TestKeygenCreatesPrivateKeyOutsideDataDir(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	keyPath := filepath.Join(root, "secrets", "cred.key")
	var out bytes.Buffer
	if err := run(context.Background(), []string{"keygen", "-data-dir", dataDir, "-out", keyPath}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("keygen failed: %v", err)
	}
	raw, err := store.ReadSecretFile(keyPath, dataDir, 256)
	if err != nil {
		t.Fatalf("ReadSecretFile: %v", err)
	}
	if len(strings.TrimSpace(string(raw))) != 64 {
		t.Fatalf("generated key length = %d, want 64 hex chars", len(strings.TrimSpace(string(raw))))
	}
	// Must refuse generating inside dataDir.
	if err := run(context.Background(), []string{"keygen", "-data-dir", dataDir, "-out", filepath.Join(dataDir, "bad.key")}, strings.NewReader(""), &out); err == nil {
		t.Fatal("keygen allowed writing inside data directory")
	}
}

func TestServeNonLoopbackRequiresLoginKeyFileOrExplicitPrintFlag(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	var out bytes.Buffer
	err := run(context.Background(), []string{"serve", "-data-dir", dataDir, "-listen", "0.0.0.0:0", "-public-origin", "http://127.0.0.1:10971"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "login-key-file") {
		t.Fatalf("non-loopback serve without login-key-file = %v, want fail-closed error", err)
	}

	// With a private login key file, serve starts and does NOT print the secret to stdout.
	const secret = "super-secret-container-login-key-123456"
	keyFile := filepath.Join(root, "login.key")
	if err := store.WritePrivateNewFile(keyFile, dataDir, []byte(secret+"\n")); err != nil {
		t.Fatal(err)
	}
	// Stop serve once it has announced it is listening (a barrier, not a
	// fixed deadline that a slow -race runner can hit during migrations).
	// The overall timeout only bounds a hung test.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out.Reset()
	started := &bannerWriter{Buffer: &out, marker: "listening on", onMatch: cancel}
	if err := run(ctx, []string{"serve", "-data-dir", dataDir, "-listen", "0.0.0.0:0", "-public-origin", "https://mailops.internal", "-login-key-file", keyFile}, strings.NewReader(""), started); err != nil {
		t.Fatalf("serve with login key file failed: %v", err)
	}
	if !started.matched {
		t.Fatal("serve stopped before it started listening")
	}
	if strings.Contains(out.String(), secret) {
		t.Fatalf("login key leaked to stdout: %q", out.String())
	}
	if !strings.Contains(out.String(), "https://mailops.internal") {
		t.Fatalf("expected canonical public origin in stdout, got %q", out.String())
	}
	// Verify config.json round-trips via private file seam.
	if _, err := os.Stat(filepath.Join(dataDir, "mailops.sqlite")); err != nil {
		t.Fatalf("sqlite missing after serve: %v", err)
	}
}

func TestDoctorReportsOutlookCOMSourceWhenConfigured(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	db, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeConfig(db, Config{Source: "outlook-com", OutlookStoreID: "00000000STORE01"}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"doctor", "-data-dir", dir}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("doctor with outlook-com config failed: %v", err)
	}
	if !strings.Contains(out.String(), `"source": "outlook-com"`) || !strings.Contains(out.String(), `"credential_store": "outlook-classic-session"`) {
		t.Fatalf("doctor JSON missing outlook-com metadata:\n%s", out.String())
	}
}

// bannerWriter records output and calls onMatch once marker appears.
type bannerWriter struct {
	*bytes.Buffer
	marker  string
	onMatch func()
	matched bool
}

func (w *bannerWriter) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if !w.matched && strings.Contains(w.Buffer.String(), w.marker) {
		w.matched = true
		w.onMatch()
	}
	return n, err
}
