# fumeki — MailOps

A standalone, local, Live-first MailOps product. It reads the operator's existing Outlook mailbox through delegated read-only Graph access. Mail is turned into independent Mail Cases, which are assigned to owners. Replies and SLA are tracked. The system learns from human-verified annotations through a governed decision engine (EDE).

## Where things live

| What | Where |
|---|---|
| Implementation specification (approved v1.0) | Issue [#2](https://github.com/cyljacky02/fumeki/issues/2) (pinned) |
| Wayfinder map and decision tickets | Issue [#1](https://github.com/cyljacky02/fumeki/issues/1) → #3–#18 (label `wayfinder:*`) |
| Architecture council (2026-12-09) | Issue [#19](https://github.com/cyljacky02/fumeki/issues/19); panel reports on branch `arch-council` |
| Domain vocabulary | [GLOSSARY.md](GLOSSARY.md) |
| Architecture decisions | [docs/adr/](docs/adr/) (0001–0012) |
| Owner decisions | [docs/agents/decisions.md](docs/agents/decisions.md) |
| Research notes | [research/](research/) |

## Supported targets

MailOps builds and runs from one codebase across **Windows**, **Linux**, and **containers**, while keeping **macOS** supported for development (owner decision 2026-12-09, ADRs 0010–0012). LIVE A01 acceptance targets Windows.

- **Go 1.25+** (pure Go `CGO_ENABLED=0` on Windows and Linux; `CGO_ENABLED=1` optional on macOS for Apple Keychain).
- **Node 22.12+** for rebuilding the embedded UI under `internal/web/assets`.

### Rebuild the embedded UI (when `ui/` changes)

```sh
npm --prefix ui ci
npm --prefix ui run typecheck
npm --prefix ui run build
```

### Windows (LIVE A01 target)

No cgo or C compiler is required. SQLite is pure Go (`modernc.org/sqlite`), single-instance locking uses Win32 `LockFileEx`, directory/file privacy uses protected NTFS DACLs (`{CurrentUser, SYSTEM, Administrators}`), Graph credentials use user-scoped **Windows DPAPI** (`CryptProtectData`), and Codex runs inside a **Windows Job Object**.

```powershell
$env:CGO_ENABLED = "0"
go build -o mailops.exe ./cmd/mailops
.\mailops.exe doctor
.\mailops.exe serve
```

- **Default data directory:** `%LOCALAPPDATA%\MailOps` (local NTFS volume only; UNC/network shares and FAT32/exFAT are rejected). Override with `-data-dir` or `MAILOPS_DATA_DIR`.
- **Mail source on Windows:**
  - **Delegated Graph (default):** `.\mailops.exe setup -tenant <tenant-id> -client-id <public-client-id>` once an IT-approved delegated `Mail.Read` public client is available.
  - **Classic Outlook desktop COM (Local POC alternative, ADR 0013):** With Classic Outlook for Windows open and signed in, run `.\mailops.exe setup -source outlook-com` to pin your Outlook store and choose observed folders (strictly read-only; no Entra client ID required; New Outlook for Windows does not support COM).
- **Codex CLI on Windows:** Install the native `codex.exe` binary and sign in (`codex login`). MailOps rejects `.cmd`/`.bat` shims (`-codex-path` must point to the native `codex.exe`).
- **Profile-less services / Windows containers:** If DPAPI is unavailable, provision an external 32-byte key file via `mailops.exe keygen -out <path>` and pass `-credential-key-file` or `MAILOPS_CREDENTIAL_KEY_FILE`.

### Linux (desktop and headless / systemd)

No cgo is required. Graph credentials are sealed with **AES-256-GCM** using a 32-byte key stored in an external private file outside `-data-dir` and outside Git repositories (ADR 0010).

```sh
CGO_ENABLED=0 go build -o mailops ./cmd/mailops
./mailops keygen -out ~/.config/mailops-credential.key
export MAILOPS_CREDENTIAL_KEY_FILE=~/.config/mailops-credential.key
./mailops doctor
./mailops serve
```

- **Default data directory:** `$XDG_CONFIG_HOME/MailOps` (`~/.config/MailOps`), local filesystem only (NFS/CIFS/SMB are rejected). Override with `-data-dir` or `MAILOPS_DATA_DIR`.
- **Systemd:** Provision `LoadCredentialEncrypted=mailops_credential_key:...` (and optionally `mailops_login_key`); MailOps auto-probes `$CREDENTIALS_DIRECTORY/mailops_credential_key` and `$CREDENTIALS_DIRECTORY/mailops_login_key`.

### Containers (Docker / Podman / Kubernetes)

The included [Dockerfile](Dockerfile) builds a non-root (`UID 10001:10001`) image with `tini` as PID 1, `MAILOPS_DATA_DIR=/var/lib/mailops/data`, and `MAILOPS_LISTEN_ADDR=0.0.0.0:10971`. Non-loopback listeners require an explicit canonical `-public-origin` / `MAILOPS_PUBLIC_ORIGIN` (`https://` required for any non-loopback host) and `-login-key-file` / `/run/secrets/mailops_login_key` (so sign-in keys never leak into container logs; pass `-print-login-key` only for local interactive runs).

```sh
docker build -t mailops:local .

# 1. Local published loopback port (host browser opens http://127.0.0.1:10971)
docker run -d --name mailops \
  -p 127.0.0.1:10971:10971 \
  -e MAILOPS_PUBLIC_ORIGIN=http://127.0.0.1:10971 \
  -v mailops-data:/var/lib/mailops \
  -v /path/to/secrets:/run/secrets:ro \
  mailops:local serve

# 2. Behind a TLS reverse proxy (preserve Host header; Secure cookies enabled automatically)
docker run -d --name mailops \
  -p 127.0.0.1:10971:10971 \
  -e MAILOPS_PUBLIC_ORIGIN=https://mailops.internal \
  -v mailops-data:/var/lib/mailops \
  -v /path/to/secrets:/run/secrets:ro \
  mailops:local serve
```

- Mount `mailops_credential_key` and `mailops_login_key` at `/run/secrets/` with mode `0400` (owned by UID `10001`) or `0440` (group `10001`, e.g., Kubernetes `fsGroup: 10001`); world-readable `0444` secret mounts fail closed.
- Use a local block/named volume (not NFS/SMB) so SQLite WAL and `flock` single-instance locking hold.

### macOS (development only)

```sh
CGO_ENABLED=1 go build -o /tmp/mailops ./cmd/mailops
/tmp/mailops doctor
/tmp/mailops serve
```

- **Default data directory:** `~/Library/Application Support/MailOps`.
- Uses macOS Keychain when built with `CGO_ENABLED=1`, or AES-256-GCM sealed file whenever `MAILOPS_CREDENTIAL_KEY_FILE` is set (also works with `CGO_ENABLED=0`).

## Connect Graph and Codex

Stop `serve` before running `setup`. Use your tenant-approved Entra public client with delegated `Mail.Read` and device-code sign-in. Sign in as the intended mailbox owner. Setup asks which folders and recent window to observe and can import a JSON System Registry. The Registry page documents the JSON format and supports importing a new revision.

```sh
mailops setup -tenant <tenant-id> -client-id <public-client-id>
```

For Codex, install the Codex CLI and sign in normally (`codex login`). MailOps runs the CLI as your OS user. `setup` accepts `-codex-path` (the default is `codex.exe` on Windows or `codex` on `PATH`) and an optional `-codex-home` for a dedicated Codex home. A dedicated home keeps your personal Codex configuration, skills and history out of the analysis; sign in there with `CODEX_HOME=<dir> codex login`. Obtain applicable authorization for the real mail you select for Codex.

Codex isolation is **best-effort** until the Formal Release gate (owner decision 2026-12-09, [ADR 0009](docs/adr/0009-best-effort-codex-isolation-until-formal-release.md)). Each analysis gets an empty private working directory, a scrubbed OS-appropriate environment, `codex exec --sandbox read-only --ephemeral --ignore-user-config --ignore-rules`, and the mail over stdin. Doctor reports `isolation: false` and lists platform-accurate residual risks, the main one being that Codex can read files your OS user can read, including the MailOps data directory. Codex also reads system or managed configuration such as `/etc/codex/config.toml`; make sure none adds MCP servers or tools.

Before analyzing real mail, run `mailops doctor -codex-preflight`. It sends one synthetic message through the signed-in `codex exec` path, output schema and parser, and reads no mail. Analysis disables Codex apps, plugins, browser and computer use, hooks, image generation, agent spawning and image viewing. Any item other than reasoning and the final answer, including a tool call, defers the result.

From Setup & Doctor, run bounded intake and wait for it to finish. In Mail Inbox, select an actionable candidate and request analysis. In Review, confirm or correct each proposed issue, explicitly mark a Verified Annotation, and create the Mail Case. Open the case and confirm a matching reply if it addresses that issue. Restart MailOps, sign in again, and reopen the case to verify the saved evidence and history.

The implementation and acceptance status are tracked in issue [#20](https://github.com/cyljacky02/fumeki/issues/20) and [the M1 evidence record](docs/m1-evidence.md).
