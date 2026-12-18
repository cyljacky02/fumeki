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

## Addendum (M2, 2026-12-11): identity across moves, stable paging, cache state, attachment bytes

Issue #22 (review items P1–P3) needs four Classic Outlook COM rules. The Windows host spike that should confirm them has **not run yet**, so every rule below is TARGETED only (verified against `mailsynctest.FakeOutlook`, an independent Go implementation of the JSON contract), never LIVE.

- **Move-detection rule (stories 19, 25), revised after the M2 review (P06).** The earlier shortcut that rebound an item with no active membership without asking the source is removed. Exchange changes the EntryID on any move, so "old ID gone" cannot tell a move into a selected folder from a move elsewhere plus a copy here. A rebind now requires all of the following:
  - exactly one identity match (canonical Message-ID, sender and sent time);
  - the source confirms the old EntryID no longer exists;
  - the observed `CreationTime` equals the stored source creation time. A move preserves it and a copy gets a new one.

  Any other case keeps a distinct Mailbox Item, so items are never conflated. The rebind is also re-checked at commit: the row must still hold the verified old ID. The `CreationTime` behaviour is TARGETED only and is on the Windows spike checklist.
  - On rebind, the row keeps its ID, Evidence, Logical Email and Case Email Links. Only `immutable_id` changes, and `mail_source_id_history` (append-only) records the old and new IDs with the rule `message_id_move_detection_old_id_absent`.
  - A distinct copy gets its own Mailbox Item. Evidence still deduplicates the copies into one Logical Email.
  - Graph keeps Immutable ID semantics and skips this rule (`stableIDs()`).
  - The spike candidates `PR_SEARCH_KEY` and a store immutable entry ID are not used. Reopen this rule if the spike shows one of them survives a move, or that `CreationTime` does not behave as assumed.
- **Stable paging (P1).** The offset pagination is replaced by option (a) from issue #22: a `(LastModificationTime, EntryID)` watermark cursor.
  - The `sync` operation returns items strictly after the watermark, in ascending order. An item that is modified or inserted mid-round moves past the watermark and is never skipped. Repeats are harmless because ingestion is idempotent.
  - A poll round resumes from the committed watermark minus the overlap setting (default 10 minutes). The cursor also carries a floor, so an idle round never moves the checkpoint backwards.
  - Backfill uses the same scan, bounded by its date range.
- **Independent reconciliation (A02).** The `ids` operation enumerates the folder through `Folder.GetTable()` with only the columns `EntryID`, `MessageClass`, `ReceivedTime` and `SentOn`. It filters on the folder's own event field: `SentOn` for Sent Items, `ReceivedTime` for all other folders. It never uses the modification-time scan. If more than 40,000 IDs fall in one window, the operation fails and reports a `reconcile_unresolved` Sync Gap instead of truncating.
- **Cache state (P2).**
  - Every round reads `Namespace.ExchangeConnectionMode` and `Namespace.Offline`.
  - The modes `100/200/300/400` (offline or disconnected), `500` (headers only) and `Offline=true` open an open-ended `outlook_cache_unsynced` Sync Gap per folder. The round still reads the cache.
  - After reconnecting, items synchronised while Outlook was offline can carry modification times behind the committed watermark. So the first successful connected poll does not close the gap itself. Instead it enqueues a reconciliation, and the gap closes only when that independent reconciliation covers it with zero unresolved differences.
- **Attachment bytes (P3).**
  - Only file attachments (`Type=1`) are read, and `Attachment.Size` is checked against the 8 MiB cap before any read.
  - Attachments of at most 4,000 bytes are read in memory from `PR_ATTACH_DATA_BIN` (`0x37010102`) through `PropertyAccessor`.
  - Larger attachments use `Attachment.SaveAsFile`, because independent sources report that `PropertyAccessor` cannot read binary properties above about 4 KB (add-in-express "PropertyAccessor limitations"; Stack Overflow #40164807). For each request, MailOps creates a private directory under `<data dir>/attachment-scratch`. The script checks the saved file's length against the cap, reads the file and deletes it in a `finally` block. MailOps then removes the per-request directory and sweeps the scratch directory at startup.
  - The mail item itself is never modified.
- **Removals during polls.** A watermark scan cannot see deletions. So the final page of each folder in a COM poll also runs the `Table` ID enumeration, and active local memberships that are missing from the source are marked removed. Reconciliation still enumerates independently and, unlike polls, also fetches missing items.
- **Fail closed on unreadable state.** An unreadable `ExchangeConnectionMode` (`-1`) is treated as unsynced.
- **Page size.** A `sync` page returns up to 100 items. Each page re-reads every item modified after the watermark, so the first Sync Baseline of a very large folder is roughly quadratic in its size. This is a LIVE performance check.

- **Sent Items and event time (Q70, P05).** Each scope version records the store's default Sent Items folder (`Store.GetDefaultFolder(5)`). The `sync` and `ids` operations filter on `SentOn` for that folder and on `ReceivedTime` for every other folder.

Pending LIVE (Local Classic Outlook) checks are listed in `docs/m2-evidence.md`.
