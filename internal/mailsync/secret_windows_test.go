//go:build windows

package mailsync

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyljacky02/fumeki/internal/store"
)

func TestWindowsDPAPISecretStoreRoundTripLargePayload(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s := ResolveSecretStore(db, "")
	if s.Backend() != "windows-dpapi" {
		t.Fatalf("backend = %q, want windows-dpapi", s.Backend())
	}
	if err := s.Check(ctx); err != nil {
		t.Fatalf("DPAPI Check: %v", err)
	}
	account := strings.Repeat("d", 64)
	if _, err := s.Load(ctx, account); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("missing load = %v, want ErrSecretNotFound", err)
	}
	// Exceeds Windows Credential Manager's 2,560-byte CRED_MAX_CREDENTIAL_BLOB_SIZE limit.
	payload := bytes.Repeat([]byte(`{"access_token":"jwt-payload","refresh_token":"refresh-payload"}`), 70)
	if err := s.Save(ctx, account, payload); err != nil {
		t.Fatalf("DPAPI Save: %v", err)
	}
	onDisk, err := db.ReadPrivateFile(filepath.Join("credentials", account+".dpapi"), 1<<20)
	if err != nil {
		t.Fatalf("read dpapi file: %v", err)
	}
	if bytes.Contains(onDisk, []byte("refresh-payload")) {
		t.Fatal("plaintext leaked in DPAPI blob")
	}
	got, err := s.Load(ctx, account)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("DPAPI Load mismatch: err=%v len=%d", err, len(got))
	}
	// Cross-account entropy swap must fail closed.
	other := strings.Repeat("e", 64)
	if err := db.WritePrivateFile(filepath.Join("credentials", other+".dpapi"), onDisk); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(ctx, other); err == nil || errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("cross-account DPAPI swap succeeded: %v", err)
	}
}
