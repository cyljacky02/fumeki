# Cross-platform portability research (Windows, Linux, containers, macOS dev)

Date: 2026-12-09
Scope: Primary-source verification of OS primitives and pure-Go (`golang.org/x/sys` v0.41.0 + stdlib) mechanisms for running MailOps simultaneously on Windows, Linux, containers, and macOS development hosts.

## 1. Windows credential storage: DPAPI vs Credential Manager

- **Windows Credential Manager (`CredWriteW` / `wincred.h`) limit:** `CRED_MAX_CREDENTIAL_BLOB_SIZE` is `5 * 512 = 2,560` bytes on modern Windows SDKs (Windows 10/11, Server 2019/2022+). Writing a larger blob fails (`ERROR_BAD_ARGUMENTS` / `RPC_X_BAD_STUB_DATA`).
  - *Implication for MailOps:* A cached Entra OAuth2 JSON payload (`access_token` JWT ~1.5–2 KB + `refresh_token` ~0.9–1.5 KB + scopes + mailbox identity) routinely exceeds 2,560 bytes. Windows Credential Manager is therefore unsafe as a single-item store for Entra token bundles.
- **Windows DPAPI (`CryptProtectData` / `CryptUnprotectData`):**
  - Exposed directly in `golang.org/x/sys/windows` (already in `go.mod`, zero cgo, zero new dependencies).
  - Signatures verified via `GOOS=windows go doc golang.org/x/sys/windows`:
    - `CryptProtectData(dataIn *DataBlob, name *uint16, optionalEntropy *DataBlob, reserved uintptr, promptStruct *CryptProtectPromptStruct, flags uint32, dataOut *DataBlob) error`
    - `CryptUnprotectData(dataIn *DataBlob, name **uint16, optionalEntropy *DataBlob, reserved uintptr, promptStruct *CryptProtectPromptStruct, flags uint32, dataOut *DataBlob) error`
    - Flag `windows.CRYPTPROTECT_UI_FORBIDDEN` prevents interactive OS prompts in headless/service runs.
  - Bound to the current Windows user's DPAPI master key (without `CRYPTPROTECT_LOCAL_MACHINE`), supports optional app-specific entropy (e.g., `"com.fumeki.graph.oauth:" + cacheKey`), and has no 2,560-byte payload limit.
  - The DPAPI-sealed ciphertext can be stored atomically in a private file inside the protected MailOps data directory (`<data-dir>/credentials/<cacheKey>.dpapi`).

## 2. Linux and container credential storage

- **Desktop Linux (Secret Service / D-Bus):**
  - `org.freedesktop.secrets` over D-Bus works only when a desktop session bus and unlocked keyring daemon (GNOME Keyring / KWallet) exist.
  - Headless Linux servers, SSH sessions, systemd services, and containers have no D-Bus session bus or desktop keyring.
- **Headless Linux & container secret handling:**
  - Standard primary-source mechanisms: Docker/Podman secrets mounted in tmpfs (`/run/secrets/<name>`), Kubernetes secret volumes, and systemd `LoadCredential` / `LoadCredentialEncrypted` (`$CREDENTIALS_DIRECTORY/<name>`).
  - Because MailOps rotates Entra refresh tokens on every refresh, a read-only secret mount cannot store the mutable token bundle itself. Instead, the operator/orchestrator provides a **32-byte sealing key via a private key file** (e.g., `MAILOPS_CREDENTIAL_KEY_FILE=/run/secrets/mailops_credential_key` or `$CREDENTIALS_DIRECTORY/mailops_credential_key`), and MailOps encrypts/authenticates the token bundle with **AES-256-GCM** (or ChaCha20-Poly1305, stdlib `crypto/aes` + `crypto/cipher`) using per-write random nonces and AAD bound to the cache key, writing only ciphertext to the private data directory (`<data-dir>/credentials/<cacheKey>.sealed`).
  - Crucially: **never** fall back silently to plaintext files, and **never** accept raw key material from process environment variables directly (env vars leak via `/proc/<pid>/environ` and `docker inspect`). If no supported credential store is configured or available, fail closed with a clear Doctor blocker (`keychain_unavailable` / credential-store reason).
  - For Linux desktop convenience without cgo, an optional Secret Service adapter or `secret-tool`? Adding D-Bus dependencies adds supply-chain surface and still fails on headless Linux and containers; we will weigh pure key-file sealed store vs optional Secret Service in the council.

## 3. Windows file locking, private directory/file hardening, and SQLite URI

- **Exclusive non-blocking lock (`LockFileEx`):**
  - Verified in `golang.org/x/sys/windows`: `LockFileEx(file Handle, flags uint32, reserved uint32, bytesLow uint32, bytesHigh uint32, overlapped *Overlapped) error` with `windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY`.
  - When another process holds the lock, returns `windows.ERROR_LOCK_VIOLATION` (or `windows.ERROR_IO_PENDING` if overlapped, which we do not use on synchronous handles).
  - Automatically released by the Windows kernel if the process exits or crashes.
- **Windows private directory & file hardening (ACL/DACL + reparse + hardlink checks):**
  - POSIX mode bits (`0700`/`0600`) are ignored on Windows.
  - Verified in `golang.org/x/sys/windows`:
    - `windows.GetCurrentProcessToken().GetTokenUser()` yields the current user SID (`sid.String()`).
    - `windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")` (or owner-only `D:P(A;OICI;FA;;;` + sid + `)` + `SY`) creates a protected DACL blocking inherited permissions (`P` = `SE_DACL_PROTECTED`).
    - `windows.SetNamedSecurityInfo` applies `DACL_SECURITY_INFORMATION | PROTECTED_DACL_SECURITY_INFORMATION` on creation.
    - `windows.GetSecurityInfo` (on the open handle!) + `sd.Owner()` + `sd.DACL()` verifies owner matches current user SID (or Builtin Administrators when elevated) and no non-owner/non-SYSTEM/non-Admin principals have access.
    - `windows.CreateFile` with `windows.FILE_FLAG_OPEN_REPARSE_POINT` prevents symlink/junction traversal, and `windows.GetFileInformationByHandle` verifies:
      - `FileAttributes & windows.FILE_ATTRIBUTE_REPARSE_POINT == 0`
      - `FileAttributes & windows.FILE_ATTRIBUTE_DIRECTORY == 0` (for regular files)
      - `NumberOfLinks == 1` (singly-linked file, matching Unix `Nlink == 1`).
- **SQLite URI on Windows (`modernc.org/sqlite`):**
  - SQLite RFC 3986 file URIs require forward slashes and `file:///C:/...` for Windows drive-letter paths (not `url.URL{Scheme: "file", Path: "C:\\..."}`).
  - Using `filepath.ToSlash(path)` and prefixing `/` when `!strings.HasPrefix(slashed, "/")` with `url.URL{Scheme: "file", Path: uriPath}` produces valid `file:///C:/...` URIs on Windows and `file:///...` on Unix, while properly percent-encoding spaces, `?`, and `#`.
- **Network/container volume locking:**
  - `flock(2)` on Linux works on local ext4/xfs/overlayfs/tmpfs volumes (standard Docker named volumes and local bind mounts) and since Linux 2.6.12 is emulated over NFSv3/v4, though CIFS/NFS without lockd can fail or silently not lock across hosts. MailOps requires a local/single-host volume and checks `PRAGMA journal_mode=WAL` (which itself fails or requires local shared-memory semantics).

## 4. Windows process supervision and Codex CLI execution

- **Windows Job Objects (`golang.org/x/sys/windows`):**
  - Verified symbols: `CreateJobObject`, `SetInformationJobObject` (`JobObjectExtendedLimitInformation` with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`), `OpenProcess(PROCESS_SET_QUOTA|PROCESS_TERMINATE, ...)`, `AssignProcessToJobObject`, `TerminateJobObject`.
  - Unlike Unix `Setsid` + `Kill(-pgid)`, a Windows Job Object tracks **all** descendants (even ones that detach from the console or create new process groups), unless `JOB_OBJECT_LIMIT_BREAKAWAY_OK` is set (we do NOT set breakaway!). Closing or terminating the Job Object kills the entire process tree.
  - Calling `cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}` prevents operator Ctrl+C console events from killing Codex directly and hides console flashes.
  - Note: on Windows 8+ / Windows Server 2012+ (and all Windows 10/11), nested Job Objects are natively supported, so `AssignProcessToJobObject` succeeds even if MailOps itself runs inside an IDE, CI runner, or Windows container Job Object!
  - Important safety note: do **not** use `unsafe` struct layout hacks to read unexported fields of `os.Process`; use `windows.OpenProcess` on `uint32(cmd.Process.Pid)`.
- **Codex CLI on Windows & Linux:**
  - OpenAI distributes native binaries (`codex.exe` on Windows, native ELF on Linux, native Mach-O on macOS) as well as npm `@openai/codex` (`codex.cmd` shim on Windows, Node wrapper script on Unix).
  - On Windows, `codex.exe` / Win32 APIs and Node require a minimal scrubbed environment: `SystemRoot` (WinSock/DLL loading breaks without it!), `ComSpec` (only if `.cmd` shim is invoked, or restrict to native binary / explicit handling), `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, `TEMP`, `TMP`, `PATH` (minimal system dirs + executable's own dir), and optional `CODEX_HOME`.
  - On Linux/macOS, native binary runs with minimal `PATH` (`<dir of codex>:/usr/local/bin:/usr/bin:/bin` or `/usr/bin:/bin` plus codex dir if needed for helper shims), `LANG=C`, `HOME`, `TMPDIR`, optional `CODEX_HOME`.
