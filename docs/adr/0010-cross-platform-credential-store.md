# Cross-platform Graph credential store behind `mailsync.SecretStore`

MailOps must run simultaneously on Windows (LIVE A01 target), Linux, containers, and macOS dev without storing Entra OAuth tokens in plaintext files and without cgo on Windows or Linux. We replace the macOS-only package globals in `internal/mailsync` with an injected `SecretStore` interface (`Check`, `Load`, `Save`, `ErrSecretNotFound`) and three concrete adapters:

- **Windows default (`dpapiSecretStore`):** Pure-Go Win32 DPAPI (`CryptProtectData`/`CryptUnprotectData` via `golang.org/x/sys/windows`) scoped to the current Windows user with `CRYPTPROTECT_UI_FORBIDDEN`, per-account entropy (`com.fumeki.graph.oauth:v1:<key>`), Win32 buffer zeroization before `LocalFree`, and atomic storage in `<data-dir>/credentials/<key>.dpapi` through `store.DB`.
- **Linux, containers, and explicit override on any OS (`sealedFileStore`):** Pure-stdlib AES-256-GCM (`"FMK1"` || 12-byte random nonce || ciphertext, AAD bound to the cache key) stored atomically in `<data-dir>/credentials/<key>.sealed`, keyed by a 32-byte key loaded from an operator-provisioned external file (`-credential-key-file` / `MAILOPS_CREDENTIAL_KEY_FILE`, auto-probing `$CREDENTIALS_DIRECTORY/mailops_credential_key` and `/run/secrets/mailops_credential_key` on Linux). `mailops keygen -out <path>` generates a private key file outside the data directory and Git repositories.
- **macOS dev default (`darwinKeychainStore`):** Keeps the existing `darwin && cgo` Apple Security.framework Keychain adapter when no explicit key file is configured.

If no supported credential store is configured or healthy (for example, Linux without a key file, `CGO_ENABLED=0` on macOS without a key file, or a profile-less Windows container without a key file), MailOps fails closed with `FailureKeychain` and a non-secret actionable Doctor detail.

## Considered Options

- **Windows Credential Manager (`CredWriteW` / `CredReadW`):** Rejected. `CRED_MAX_CREDENTIAL_BLOB_SIZE` is capped at 2,560 bytes (`5 * 512`), which Entra OAuth2 token bundles (access token + refresh token + scopes + mailbox identity) routinely exceed.
- **Linux Secret Service (`godbus/dbus` or shelling out to `secret-tool`):** Rejected as primary Linux adapter. Adds external dependency or binary fragility, fails on headless Linux, SSH sessions, systemd services, and containers, and `secret-tool` can hang on GUI unlock prompts or return ambiguous exit code 1. The `SecretStore` seam keeps a future desktop Secret Service adapter possible without changing `DeviceAuth`.
- **Raw sealing key in an environment variable (`MAILOPS_CREDENTIAL_KEY`):** Rejected. Environment variables leak through `/proc/<pid>/environ`, `docker inspect`, and diagnostic dumps.
- **Auto-generating a sealing key inside the MailOps data directory:** Rejected. Co-locating key and ciphertext inside the same directory makes the token effectively plaintext to backups and to the ADR 0009 same-UID Codex runner.

## Consequences

- External key files validated by `store.ReadSecretFile` permit symlinks strictly outside `db.Dir` and Git repositories (required for Kubernetes `Secret` `..data` volume mounts) and permit owner `0400`/`0600` or matching non-root group `0440` (`fsGroup`) while strictly rejecting world access (`0007`) and group write (`0020`).
- `DeviceAuth` becomes directly unit-testable across token refresh, corruption, and missing-cache paths through an in-memory test adapter at the `SecretStore` seam.
