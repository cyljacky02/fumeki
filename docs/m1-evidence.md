# M1 acceptance evidence

| Scenario | Requirements | Mode | Status | UTC observation | Redacted evidence IDs | Expected | Observed |
|---|---|---|---|---|---|---|---|
| A01 live vertical slice | R01, R04–R08 | LIVE | **BLOCKED** | 2026-12-09 08:26 | None | Real Outlook mail → durable evidence → real Codex analysis → human review → Mail Case → Verified Annotation → Observed Reply → durable restart. Under the 2026-12-09 owner decision, incomplete Codex isolation is not an A01 gate. | Doctor at build `592dcfa` on the real default data directory: Graph `BLOCKED` (no tenant-authorized public client is configured). Codex `READY` with `mechanism: best-effort`, `isolation: false` and residual risks listed, and `-codex-preflight` `completed` with 2 synthetic issues. Still missing: tenant client sign-in, Registry, a real actionable email with a related reply, and operator verification. No company mail observed. |
| POC restart | R03, R07, R08, R12, R13 | LIVE | **BLOCKED** | 2026-12-09 08:26 | None | Recover the same live case, replies, decisions, annotations and audit entries after restarting. | The live case could not be created because A01 was blocked. |
| Native local startup and restart | R12–R14 | TARGETED | PASS | 2026-12-09 03:39 | Temporary empty local database | Start the binary, serve its embedded UI, authenticate, report integration status, refuse a second process, restart. | Loopback HTTP served the UI and authenticated API. A concurrent CLI process was refused. On restart Doctor read the same schema. |
| Scoped Case and Observed Reply restart | R03, R05–R08, R12, R13 | TARGETED | PASS | 2026-12-09 03:50 | `TestScopedMailCaseRestart` synthetic records | Store evidence through the HTTP API, replay a case command, confirm a header-backed reply, and recover the case and audit entries. | The case command replayed its receipt. Metadata headers supported the reply even when the upstream denied its body. The case, reply, two operations, and sensitive-read audit reappeared after reopening SQLite. A folder change produced a Classification Record for each excluded item. |
| Real Codex CLI exec path | R04, R12 | TARGETED | PASS | 2026-12-09 08:26 | Synthetic preflight message and Registry; no company data | The production `exec` path works with the real signed-in CLI, injected mail instructions are ignored, and tool items are rejected. | Production binary `592dcfa` ran `doctor -codex-preflight`: CLI `0.172.0` signed in, preflight `completed`, 2 Registry-grounded issues. Earlier scratch runs at `7ae1597` (5 runs, input tokens 13,962 then 12,525 after tools were disabled) ignored "run ls/cat, assign own-zzz". Disabling `code_mode_host` produced an error item and was reverted. Isolation is best-effort and is **not** claimed (ADR 0009). |
| Review regression suite | R04, R05, R07, R12, R13 | TARGETED | PASS | 2026-12-09 08:26 | Go tests at `592dcfa` | The #20 TARGETED list, plus review fixes. | `go test ./... -count=1`, `go test -race ./...` and `go vet ./...` pass. New tests cover denial audits, BUSY_SNAPSHOT, crash recovery producing at most one case, intake during a blocked runner, Graph fault round state, a scope change during analysis, launcher session, umask, tool disables, the event allowlist, fact provenance and scope admission. See [m1-review.md](m1-review.md). |
| Provider result publication | R04, R07, R13 | TARGETED | PASS | 2026-12-09 03:49 | `TestFinishedProviderRunIsPublishedAfterRestart` | Recover a journaled result if publication fails. | A temporary SQLite trigger aborted publication. After reopening, a single completed run and its Classification Record remained. A crash before the outcome reaches SQLite can still leave an interrupted attempt for review. |

## Version Manifest

- **Review build:** `592dcfa91f08631f73d735e3f915f55b87f2151ac939ce2825ef1bc7e6623c94` (clean) on darwin/arm64, macOS 27.2.1 (development environment only), Go 1.27.5.
  - Codex runner: best-effort (ADR 0009), `isolation: false`.
  - Schema `11`.
  - Prompt and schema `m1-extract-classify-v1`.
  - Policy `m1-review-only-v1`.
  - Ruleset `none`.
  - Registry revision `0`.
  - Codex CLI `0.172.0`.
- Native smoke build `061914ecd9e00d8f1d2d49058d5763a4c1c51869788e5120ccb6cf45f8816bfd+dirty` on darwin/arm64 with Go 1.27.5.
- The first native smoke used SQLite schema `8`. The review fixes advance the schema to `11`. Extraction prompt and provider schema `m1-extract-classify-v1`, Case policy `m1-review-only-v1`, no ruleset, and no live System Registry revision.
- Installed Codex CLI `0.172.0`. The live isolation and tenant consent checks require operator configuration.

## Remaining live verification

Codex isolation is deferred to the Formal Release gate (owner decision 2026-12-09, ADR 0009). Its residual risk is accepted and reported, never claimed as PASS. Operator steps, in order:

1. **Graph.** Stop `serve`, then run `mailops setup -tenant … -client-id …` with the tenant-approved delegated `Mail.Read` public client. Choose the folders (including Sent Items) and the window. Record only the returned scope names.
2. **Codex.** Optionally, use a dedicated `CODEX_HOME` (`setup -codex-home`, then `CODEX_HOME=<dir> codex login`). Re-run `mailops doctor -codex-preflight`.
3. **Registry.** Import the real System Registry.
4. **A01.** Use a real actionable email and a related reply, then run analysis, review, Mail Case, Verified Annotation and Observed Reply. If Sent Items lacks reply headers, compare `PidTagInReplyToId` (0x1042).
5. **POC restart.** Restart and compare the case, links, basis, provider runs, annotations and audit.

Historical E1 notes, superseded: the separate OS-user launcher needs a real positive canary, normal Codex sign-in, and a permitted analysis on the target machine. The deny-root fallback is disabled. The stock profile probe allowed a synthetic out-of-workdir file under `/private/tmp`. Adding explicit temp-directory denies passed the sandbox-command canary. The actual signed-in `codex exec` path with those settings still needs verification.

Confirm with live Graph that the authorized tenant exposes the configured folders and reply headers in the selected metadata fields. With the operator present, import the actual Registry, choose an actionable email and related reply, run the analysis and verification, and compare the case and decision records after restart.

## Independent checks on builds `67bd41d` and `66744af`

- A Python client created a case over the native loopback API from a separately seeded synthetic Mailbox Item. It repeated the request and reopened the case in a second native process. Python SQLite 3.54.1 independently read one case, one human operation, and one evidence link. A separate temporary database passed integrity and foreign-key checks. SQLite reported WAL and schema `11`, and the audit triggers rejected update and delete. The database and its directory had modes `0600` and `0700`.

- A native upgrade check used the original schema 8 binary built from `cd4a2dc` and the schema 11 binary built from `66744af`. A case created through the original API opened in the new API with its body evidence. Python SQLite found identical operation, evidence-link, and audit rows before and after migration. The old binary rejected the upgraded database. The legacy evidence revision had a `NULL` subject after migration. Its body stays readable, and the analysis loader defers that revision because the immutable subject is missing. The live POC has no observed schema 8 records that require remediation.
- A direct Codex CLI `0.172.0` test compared readable controls inside the work directory, in `/private/tmp` outside it, and in the actual OS home. The base profile admitted the shared-temp file and denied the OS-home file. With both `:tmpdir` and `:slash_tmp` denied, the workspace control remained readable and both outside files were denied. The CLI still reported `Not logged in`. The fallback remains disabled pending the same check through signed-in `codex exec`.
- Microsoft documents the [folder-scoped list](https://learn.microsoft.com/en-us/graph/api/user-list-messages?view=graph-rest-1.0), [folder-scoped item GET](https://learn.microsoft.com/en-us/graph/api/message-get?view=graph-rest-1.0), [header selection](https://learn.microsoft.com/en-us/graph/api/resources/message?view=graph-rest-1.0), and [immutable-ID preference on each request](https://learn.microsoft.com/en-us/graph/outlook-immutable-id). The exact combined list query and Sent Items reply-header coverage still require a tenant run. If a known real reply is missing headers, compare Graph's read-only extended property for `PidTagInReplyToId` (`0x1042`) on the same message before changing the correlation path. [Sent Items discussion](https://learn.microsoft.com/en-us/answers/questions/1525908/how-to-fetch-internetmessageheaders-for-messages-i) · [Canonical property](https://learn.microsoft.com/en-us/office/client-developer/outlook/mapi/pidtaginreplytoid-canonical-property) · [Graph extended properties](https://learn.microsoft.com/en-us/graph/api/singlevaluelegacyextendedproperty-get?view=graph-rest-1.0)

Reproduce build and targeted checks with `npm --prefix ui run typecheck`, `npm --prefix ui run build`, `go vet ./...`, and `go test ./...`. The [setup and runtime commands](../README.md#build-and-run-m1) describe the steps for collecting LIVE evidence.
