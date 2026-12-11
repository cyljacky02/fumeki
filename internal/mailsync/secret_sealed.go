package mailsync

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/cyljacky02/fumeki/internal/store"
)

var sealedMagic = []byte("FMK1")

type sealedFileSecretStore struct {
	db      *store.DB
	keyFile string
}

// NewSealedFileSecretStore seals credential bundles with AES-256-GCM using a
// 32-byte key stored in an external private keyFile outside db.Dir and Git.
func NewSealedFileSecretStore(db *store.DB, keyFile string) SecretStore {
	return &sealedFileSecretStore{db: db, keyFile: keyFile}
}

func (s *sealedFileSecretStore) Backend() string { return "sealed-key-file" }

func (s *sealedFileSecretStore) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.db == nil {
		return &Failure{Kind: FailureKeychain, Detail: "data directory is not open"}
	}
	key, err := s.readKey()
	if err != nil {
		return err
	}
	clear(key)
	return nil
}

func (s *sealedFileSecretStore) Load(ctx context.Context, account string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validAccountKey(account) || s.db == nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "invalid credential cache key"}
	}
	key, err := s.readKey()
	if err != nil {
		return nil, err
	}
	defer clear(key)
	blob, err := s.db.ReadPrivateFile(filepath.Join("credentials", account+".sealed"), (1<<20)+64)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrSecretNotFound
	}
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "cannot read sealed Graph credential file"}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "cannot initialize credential cipher"}
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "cannot initialize credential AEAD"}
	}
	minLen := len(sealedMagic) + gcm.NonceSize() + gcm.Overhead()
	if len(blob) < minLen || !bytes.Equal(blob[:len(sealedMagic)], sealedMagic) {
		return nil, &Failure{Kind: FailureKeychain, Detail: "sealed Graph credential file is corrupted"}
	}
	nonce := blob[len(sealedMagic) : len(sealedMagic)+gcm.NonceSize()]
	ciphertext := blob[len(sealedMagic)+gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, credentialContext(account))
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "cannot decrypt Graph credentials with the configured key file"}
	}
	return plaintext, nil
}

func (s *sealedFileSecretStore) Save(ctx context.Context, account string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validAccountKey(account) || len(value) == 0 || len(value) > 1<<20 || s.db == nil {
		return &Failure{Kind: FailureKeychain, Detail: "invalid Graph credential payload"}
	}
	key, err := s.readKey()
	if err != nil {
		return err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return &Failure{Kind: FailureKeychain, Detail: "cannot initialize credential cipher"}
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return &Failure{Kind: FailureKeychain, Detail: "cannot initialize credential AEAD"}
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return &Failure{Kind: FailureKeychain, Detail: "cannot generate credential nonce"}
	}
	out := make([]byte, 0, len(sealedMagic)+len(nonce)+len(value)+gcm.Overhead())
	out = append(out, sealedMagic...)
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, value, credentialContext(account))
	if err := s.db.WritePrivateFile(filepath.Join("credentials", account+".sealed"), out); err != nil {
		return &Failure{Kind: FailureKeychain, Detail: "cannot write sealed Graph credential file"}
	}
	return nil
}

func (s *sealedFileSecretStore) readKey() ([]byte, error) {
	if s.db == nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "data directory is not open"}
	}
	raw, err := store.ReadSecretFile(s.keyFile, s.db.Dir, 256)
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "credential key file is unavailable or insecure (must be a private 32-byte key outside the data directory and Git)"}
	}
	defer clear(raw)
	key, err := decode32ByteKey(raw)
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "credential key file must contain 32 raw bytes, 64 hex characters, or base64 encoding 32 bytes"}
	}
	return key, nil
}

func decode32ByteKey(raw []byte) ([]byte, error) {
	// Check raw 32 bytes BEFORE trimming whitespace so a random key ending in 0x0a is preserved.
	if len(raw) == 32 {
		return append([]byte(nil), raw...), nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == 64 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := enc.DecodeString(trimmed); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	return nil, errors.New("invalid 32-byte key")
}

func credentialContext(account string) []byte {
	return []byte("com.fumeki.graph.oauth:v1:" + account)
}
