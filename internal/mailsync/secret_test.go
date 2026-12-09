package mailsync

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

type memorySecretStore struct {
	checkErr error
	loadErr  error
	saveErr  error
	items    map[string][]byte
	saves    int
}

func (m *memorySecretStore) Backend() string { return "memory-test" }
func (m *memorySecretStore) Check(context.Context) error {
	return m.checkErr
}
func (m *memorySecretStore) Load(_ context.Context, key string) ([]byte, error) {
	if m.loadErr != nil {
		return nil, m.loadErr
	}
	v, ok := m.items[key]
	if !ok {
		return nil, ErrSecretNotFound
	}
	return append([]byte(nil), v...), nil
}
func (m *memorySecretStore) Save(_ context.Context, key string, value []byte) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	if m.items == nil {
		m.items = make(map[string][]byte)
	}
	m.items[key] = append([]byte(nil), value...)
	m.saves++
	return nil
}

func TestSealedFileSecretStoreRoundTripAndSecurityInvariants(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Raw 32-byte key ending in 0x0a ('\n') must NOT be truncated by trimming.
	rawKey := bytes.Repeat([]byte{0x33}, 31)
	rawKey = append(rawKey, '\n')
	rawPath := filepath.Join(root, "keys", "raw.key")
	if err := store.WritePrivateNewFile(rawPath, db.Dir, rawKey); err != nil {
		t.Fatal(err)
	}
	// 2. Hex 64-char key with trailing newline.
	hexBytes := make([]byte, 32)
	if _, err := rand.Read(hexBytes); err != nil {
		t.Fatal(err)
	}
	hexPath := filepath.Join(root, "keys", "hex.key")
	if err := store.WritePrivateNewFile(hexPath, db.Dir, []byte(hex.EncodeToString(hexBytes)+"\n")); err != nil {
		t.Fatal(err)
	}
	// 3. Base64 key with CRLF.
	b64Path := filepath.Join(root, "keys", "b64.key")
	if err := store.WritePrivateNewFile(b64Path, db.Dir, []byte(base64.StdEncoding.EncodeToString(hexBytes)+"\r\n")); err != nil {
		t.Fatal(err)
	}

	largePayload := bytes.Repeat([]byte(`{"access_token":"eyJhbGciOiJSUzI1NiJ9","refresh_token":"1.ARoA"}`), 70) // > 4 KB
	for _, tc := range []struct {
		name string
		path string
		acct string
	}{
		{"raw32_trailing_lf", rawPath, "a"},
		{"hex64", hexPath, "1"},
		{"base64", b64Path, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewSealedFileSecretStore(db, tc.path)
			if err := s.Check(ctx); err != nil {
				t.Fatalf("Check: %v", err)
			}
			account := strings.Repeat(tc.acct, 64)
			if _, err := s.Load(ctx, account); !errors.Is(err, ErrSecretNotFound) {
				t.Fatalf("missing load = %v, want ErrSecretNotFound", err)
			}
			if err := s.Save(ctx, account, largePayload); err != nil {
				t.Fatalf("Save: %v", err)
			}
			// Disk file must NOT contain plaintext token substrings.
			onDisk, err := db.ReadPrivateFile(filepath.Join("credentials", account+".sealed"), 1<<20)
			if err != nil {
				t.Fatalf("read on-disk ciphertext: %v", err)
			}
			if bytes.Contains(onDisk, []byte("eyJhbGciOiJSUzI1NiJ9")) {
				t.Fatal("plaintext token leaked into sealed credential file")
			}
			got, err := s.Load(ctx, account)
			if err != nil || !bytes.Equal(got, largePayload) {
				t.Fatalf("Load mismatch: err=%v len=%d", err, len(got))
			}
			// Cross-account AAD swap must fail closed.
			otherAccount := strings.Repeat("b", 64)
			if err := db.WritePrivateFile(filepath.Join("credentials", otherAccount+".sealed"), onDisk); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Load(ctx, otherAccount); err == nil || errors.Is(err, ErrSecretNotFound) {
				t.Fatalf("cross-account ciphertext swap was not rejected: %v", err)
			}
			// Tampered byte must fail closed.
			tampered := append([]byte(nil), onDisk...)
			tampered[len(tampered)-1] ^= 0xff
			if err := db.WritePrivateFile(filepath.Join("credentials", account+".sealed"), tampered); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Load(ctx, account); err == nil || errors.Is(err, ErrSecretNotFound) {
				t.Fatalf("tampered ciphertext was not rejected: %v", err)
			}
		})
	}

	// Wrong key must fail closed (not ErrSecretNotFound).
	s1 := NewSealedFileSecretStore(db, rawPath)
	s2 := NewSealedFileSecretStore(db, hexPath)
	acct := strings.Repeat("c", 64)
	if err := s1.Save(ctx, acct, []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Load(ctx, acct); err == nil || errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("wrong key load = %v, want non-NotFound failure", err)
	}

	// Key file inside data directory must fail closed.
	insideKey := filepath.Join(db.Dir, "co-located.key")
	if err := db.WritePrivateFile("co-located.key", rawKey); err != nil {
		t.Fatal(err)
	}
	if err := NewSealedFileSecretStore(db, insideKey).Check(ctx); err == nil {
		t.Fatal("key inside data directory was accepted")
	}

	if runtime.GOOS != "windows" {
		wideKey := filepath.Join(root, "wide.key")
		if err := os.WriteFile(wideKey, rawKey, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(wideKey, 0644); err != nil {
			t.Fatal(err)
		}
		if err := NewSealedFileSecretStore(db, wideKey).Check(ctx); err == nil {
			t.Fatal("world-readable key file was accepted")
		}
	}
}

func TestDeviceAuthUsesInjectedSecretStoreAndChecksBeforeLogin(t *testing.T) {
	ctx := context.Background()
	tenant := "11111111-1111-1111-1111-111111111111"
	client := "22222222-2222-2222-2222-222222222222"

	// 1. Failing Check blocks Login before any HTTP call.
	failing := &memorySecretStore{checkErr: errors.New("key missing")}
	auth, err := NewDeviceAuth(tenant, client, failing)
	if err != nil {
		t.Fatal(err)
	}
	httpCalls := 0
	auth.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		httpCalls++
		return nil, errors.New("unexpected network call")
	})
	err = auth.Login(ctx, func(DevicePrompt) {})
	var f *Failure
	if !errors.As(err, &f) || f.Kind != FailureKeychain || httpCalls != 0 {
		t.Fatalf("Login with failing store = %v (httpCalls=%d), want FailureKeychain & 0 calls", err, httpCalls)
	}

	// 2. Missing secret maps to FailureReauth, while store failure maps to FailureKeychain.
	mem := &memorySecretStore{}
	auth, err = NewDeviceAuth(tenant, client, mem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Status(ctx); !errors.As(err, &f) || f.Kind != FailureReauth {
		t.Fatalf("empty store Status = %v, want FailureReauth", err)
	}

	// 3. Expired cached token refreshes and persists via SecretStore.Save.
	stale := credentials{
		Access:  "old-access",
		Refresh: "old-refresh",
		Expiry:  time.Now().Add(-time.Minute),
		Scopes:  []string{"openid", "profile", "offline_access", "Mail.Read"},
		Mailbox: Mailbox{TenantID: tenant, ID: "33333333-3333-3333-3333-333333333333"},
	}
	raw, _ := json.Marshal(stale)
	_ = mem.Save(ctx, auth.cacheKey, raw)
	mem.saves = 0
	auth.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"access_token":"fresh-access","refresh_token":"fresh-refresh","token_type":"Bearer","expires_in":3600,"scope":"openid profile offline_access Mail.Read"}`
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	tok, err := auth.Token(ctx)
	if err != nil || tok != "fresh-access" || mem.saves != 1 {
		t.Fatalf("refresh Token = %q, err=%v, saves=%d", tok, err, mem.saves)
	}
}
