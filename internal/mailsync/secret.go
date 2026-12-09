package mailsync

import (
	"context"
	"errors"
	"strings"

	"github.com/cyljacky02/fumeki/internal/store"
)

// ErrSecretNotFound signals that the credential store is healthy and available
// but holds no cached credential bundle for the requested account key.
var ErrSecretNotFound = errors.New("stored Graph credentials not found")

// SecretStore seals, retrieves, and checks availability of Graph OAuth
// credential bundles using OS-level or cryptographic secret protection.
// Implementations must never store plaintext tokens on disk.
type SecretStore interface {
	Backend() string
	Check(ctx context.Context) error
	Load(ctx context.Context, key string) ([]byte, error)
	Save(ctx context.Context, key string, value []byte) error
}

// ResolveSecretStore selects the credential store for this host.
// An explicit keyFile always selects the AES-256-GCM sealed key-file store
// (failing closed if invalid) without falling through to OS defaults.
func ResolveSecretStore(db *store.DB, keyFile string) SecretStore {
	if strings.TrimSpace(keyFile) != "" {
		return NewSealedFileSecretStore(db, strings.TrimSpace(keyFile))
	}
	return platformDefaultSecretStore(db)
}

type unavailableSecretStore struct {
	detail string
}

func (u unavailableSecretStore) Backend() string { return "unavailable" }
func (u unavailableSecretStore) Check(context.Context) error {
	return &Failure{Kind: FailureKeychain, Detail: u.detail}
}
func (u unavailableSecretStore) Load(context.Context, string) ([]byte, error) {
	return nil, &Failure{Kind: FailureKeychain, Detail: u.detail}
}
func (u unavailableSecretStore) Save(context.Context, string, []byte) error {
	return &Failure{Kind: FailureKeychain, Detail: u.detail}
}

func validAccountKey(key string) bool {
	if len(key) < 16 || len(key) > 128 {
		return false
	}
	for _, c := range key {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func secretStoreFailure(err error, fallbackDetail string) error {
	if err == nil {
		return nil
	}
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	return &Failure{Kind: FailureKeychain, Detail: fallbackDetail}
}
