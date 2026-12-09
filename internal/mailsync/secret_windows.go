//go:build windows

package mailsync

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/cyljacky02/fumeki/internal/store"
)

type dpapiSecretStore struct {
	db *store.DB
}

func platformDefaultSecretStore(db *store.DB) SecretStore {
	return &dpapiSecretStore{db: db}
}

func (s *dpapiSecretStore) Backend() string { return "windows-dpapi" }

func (s *dpapiSecretStore) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.db == nil {
		return &Failure{Kind: FailureKeychain, Detail: "data directory is not open"}
	}
	probe := []byte("fumeki-dpapi-probe")
	sealed, err := dpapiProtect(probe, []byte("com.fumeki.graph.oauth:probe"))
	if err != nil {
		return &Failure{Kind: FailureKeychain, Detail: "Windows DPAPI unavailable in this user session; sign in with a loaded user profile or configure MAILOPS_CREDENTIAL_KEY_FILE"}
	}
	plain, err := dpapiUnprotect(sealed, []byte("com.fumeki.graph.oauth:probe"))
	if err != nil || !bytes.Equal(plain, probe) {
		return &Failure{Kind: FailureKeychain, Detail: "Windows DPAPI self-check failed; configure MAILOPS_CREDENTIAL_KEY_FILE"}
	}
	return nil
}

func (s *dpapiSecretStore) Load(ctx context.Context, account string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validAccountKey(account) || s.db == nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "invalid credential cache key"}
	}
	blob, err := s.db.ReadPrivateFile(filepath.Join("credentials", account+".dpapi"), (1<<20)+4096)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrSecretNotFound
	}
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "cannot read DPAPI Graph credential file"}
	}
	plain, err := dpapiUnprotect(blob, credentialContext(account))
	if err != nil {
		return nil, &Failure{Kind: FailureKeychain, Detail: "cannot decrypt DPAPI Graph credentials for the current Windows user"}
	}
	return plain, nil
}

func (s *dpapiSecretStore) Save(ctx context.Context, account string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validAccountKey(account) || len(value) == 0 || len(value) > 1<<20 || s.db == nil {
		return &Failure{Kind: FailureKeychain, Detail: "invalid Graph credential payload"}
	}
	sealed, err := dpapiProtect(value, credentialContext(account))
	if err != nil {
		return &Failure{Kind: FailureKeychain, Detail: "Windows DPAPI encryption failed"}
	}
	if err := s.db.WritePrivateFile(filepath.Join("credentials", account+".dpapi"), sealed); err != nil {
		return &Failure{Kind: FailureKeychain, Detail: "cannot write DPAPI Graph credential file"}
	}
	return nil
}

func dpapiProtect(plain, entropy []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("empty plaintext")
	}
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	var ent windows.DataBlob
	var entPtr *windows.DataBlob
	if len(entropy) > 0 {
		ent = windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
		entPtr = &ent
	}
	descr, err := windows.UTF16PtrFromString("com.fumeki.graph.oauth")
	if err != nil {
		return nil, err
	}
	var out windows.DataBlob
	err = windows.CryptProtectData(&in, descr, entPtr, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	runtime.KeepAlive(plain)
	runtime.KeepAlive(entropy)
	if err != nil {
		return nil, err
	}
	defer func() {
		if out.Data != nil {
			clear(unsafe.Slice(out.Data, out.Size))
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
		}
	}()
	if out.Size == 0 || out.Size > (1<<20)+4096 {
		return nil, errors.New("unexpected DPAPI output size")
	}
	copied := append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
	return copied, nil
}

func dpapiUnprotect(sealed, entropy []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return nil, errors.New("empty ciphertext")
	}
	in := windows.DataBlob{Size: uint32(len(sealed)), Data: &sealed[0]}
	var ent windows.DataBlob
	var entPtr *windows.DataBlob
	if len(entropy) > 0 {
		ent = windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
		entPtr = &ent
	}
	var out windows.DataBlob
	err := windows.CryptUnprotectData(&in, nil, entPtr, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	runtime.KeepAlive(sealed)
	runtime.KeepAlive(entropy)
	if err != nil {
		return nil, err
	}
	defer func() {
		if out.Data != nil {
			clear(unsafe.Slice(out.Data, out.Size))
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
		}
	}()
	if out.Size == 0 || out.Size > 1<<20 {
		return nil, errors.New("unexpected DPAPI plaintext size")
	}
	copied := append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
	return copied, nil
}
