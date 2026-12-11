# Windows Classic Outlook COM read-only `MailSource` adapter alongside Graph

Live testing on 2026-12-11 showed that tenant Admin Consent blocks self-service `Mail.Read` on Microsoft Graph Command Line Tools, while a read-only Classic Outlook COM spike succeeded on the Windows test host with no Object Model Guard prompts (`Body`, `Sender`, MAPI `Message-ID`, and `PR_TRANSPORT_MESSAGE_HEADERS` readable across both Inbox and Sent Items).

To unblock the Windows M1 local workflow without spoofing third-party OAuth client IDs or weakening ADR 0005/0006 invariants, we extract a narrow 4-method `MailSource` interface inside `internal/mailsync` (`mailbox`, `folders`, `messages`, `messageBody`) with two concrete adapters:

- **Graph (`*mailsync.Graph`, ADR 0005):** Unchanged default for Linux, containers, macOS dev, and Windows once an IT-approved delegated `Mail.Read` client ID is configured (`-source graph`).
- **Windows Classic Outlook COM (`*mailsync.OutlookCOM`):** Pure-Go (`CGO_ENABLED=0`, zero new Go dependencies) Windows-only read-only adapter (`-source outlook-com`) that invokes Windows built-in `powershell.exe` with a compile-time constant `-EncodedCommand` script and passes structured JSON queries exclusively over stdin (zero command-line injection, UTF-8 I/O, bounded timeout).

## Invariants

- **Strict read-only:** The embedded COM script never calls `.Save()`, never mutates `.UnRead` or flags, never moves/deletes items, and never creates or sends mail.
- **Store pinning:** `setup -source outlook-com` binds one selected Outlook `StoreID` (recorded in private `config.json`); `Mailbox{TenantID: "outlook-com", ID: sha256(lowercase(StoreID))}` prevents cross-mixing a Classic Outlook data directory with a Graph data directory or another Outlook store/PST.
- **Reply correlation:** Reads `PR_INTERNET_MESSAGE_ID` (`0x1035001F`), `PR_IN_REPLY_TO_ID` (`0x1042001F`), `PR_INTERNET_REFERENCES` (`0x1039001F`), and parses only `Message-ID`, `In-Reply-To`, and `References` from `PR_TRANSPORT_MESSAGE_HEADERS` (`0x007D001F`) in Go (handling RFC 5322 folded headers and Sent Items where direct MAPI reply tags may be absent while transport headers are present).
- **Locale-independent date filtering:** Avoids `Items.Restrict` date-string parsing (which breaks on non-US Windows locales) by comparing `.ToUniversalTime()` timestamps in `.NET DateTime` against UTC RFC3339 window bounds.
- **Explicit sync-gap reporting:** When Classic Outlook is closed or unavailable, `Doctor` and intake fail closed with a precise non-secret blocker rather than silently reporting zero new mail.

## Considered Options

- **PowerShell Microsoft Graph SDK adapter (Candidate B):** Rejected after live test confirmed tenant Admin Consent blocks `Microsoft Graph Command Line Tools` for `Mail.Read`.
- **Pure-Go `github.com/go-ole/go-ole` COM bindings:** Rejected for M1. Adds an external third-party dependency, requires careful STA thread-locking and `VARIANT`/`SAFEARRAY` lifecycle management for MAPI binary properties (`PR_CHANGE_KEY`), and risks 32-bit/64-bit in-proc quirks, whereas built-in `powershell.exe` with a constant `-EncodedCommand` + JSON stdin/stdout keeps zero new dependencies and isolates COM faults in a bounded child process.
- **Power Automate cloud flow (Candidate E):** Rejected for M1. Requires cloud queue/gateway infrastructure, DLP review, and custom backfill/reconciliation for historical mail and Sent Items.

## Consequences

- Classic Outlook COM `EntryID` is store-scoped and may change if an email is moved across folders (unlike Graph `ImmutableId`); `evidence` continues to correlate logical emails via `InternetMessageID`.
- Live verification using `-source outlook-com` is recorded honestly as **Local Classic Outlook POC**; Spec #2 Live Graph acceptance remains `BLOCKED` until an IT-approved Graph `Mail.Read` client is available.
