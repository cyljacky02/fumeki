//go:build darwin && !cgo

package mailsync

import "github.com/cyljacky02/fumeki/internal/store"

func platformDefaultSecretStore(*store.DB) SecretStore {
	return unavailableSecretStore{
		detail: "macOS Keychain requires CGO_ENABLED=1, or configure MAILOPS_CREDENTIAL_KEY_FILE",
	}
}
