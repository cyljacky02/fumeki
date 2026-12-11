//go:build linux

package mailsync

import (
	"os"
	"path/filepath"

	"github.com/cyljacky02/fumeki/internal/store"
)

func platformDefaultSecretStore(db *store.DB) SecretStore {
	var candidates []string
	if credDir := os.Getenv("CREDENTIALS_DIRECTORY"); credDir != "" {
		candidates = append(candidates, filepath.Join(credDir, "mailops_credential_key"))
	}
	candidates = append(candidates, "/run/secrets/mailops_credential_key")
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return NewSealedFileSecretStore(db, candidate)
		}
	}
	return unavailableSecretStore{
		detail: "configure MAILOPS_CREDENTIAL_KEY_FILE (run mailops keygen -out <path>), systemd LoadCredential mailops_credential_key, or /run/secrets/mailops_credential_key",
	}
}
