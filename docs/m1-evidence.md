# M1 acceptance evidence

| Scenario | Requirements | Mode | Status | UTC observation | Redacted evidence IDs | Expected | Observed |
|---|---|---|---|---|---|---|---|
| A01 live vertical slice | R01, R04–R08 | LIVE | **BLOCKED** | 2026-12-09 03:39 | None | Read actual delegated Outlook mail and its reply, validate a real Codex proposal, review and verify a Mail Case, then reopen it after restart. | Doctor reported no configured tenant-authorized public client and no configured distinct OS-user launcher. The installed Codex CLI reported `Not logged in`. No operator verification or company mail observations. |
| POC restart | R03, R07, R08, R12, R13 | LIVE | **BLOCKED** | 2026-12-09 03:39 | None | Recover the same live case, replies, decisions, annotations and audit entries after restarting. | The live case could not be created because A01 was blocked. |
| Native local startup and restart | R12–R14 | TARGETED | PASS | 2026-12-09 03:39 | Temporary empty local database | Start the binary, serve its embedded UI, authenticate, report integration status, refuse a second process, restart. | Loopback HTTP served the UI and authenticated API. A concurrent CLI process was refused. On restart Doctor read the same schema. |
| Scoped Case and Observed Reply restart | R03, R05–R08, R12, R13 | TARGETED | PASS | 2026-12-09 03:50 | `TestScopedMailCaseRestart` synthetic records | Store evidence through the HTTP API, replay a case command, confirm a header-backed reply, and recover the case and audit entries. | The case command replayed its receipt. Metadata headers supported the reply even when the upstream denied its body. The case, reply, two operations, and sensitive-read audit reappeared after reopening SQLite. A folder change produced a Classification Record for each excluded item. |
| Provider result publication | R04, R07, R13 | TARGETED | PASS | 2026-12-09 03:49 | `TestFinishedProviderRunIsPublishedAfterRestart` | Recover a journaled result if publication fails. | A temporary SQLite trigger aborted publication. After reopening, a single completed run and its Classification Record remained. A crash before the outcome reaches SQLite can still leave an interrupted attempt for review. |

## Version Manifest

- Native smoke build `061914ecd9e00d8f1d2d49058d5763a4c1c51869788e5120ccb6cf45f8816bfd+dirty` on darwin/arm64 with Go 1.27.5.
- The first native smoke used SQLite schema `8`. The review fixes advance the schema to `11`. Extraction prompt and provider schema `m1-extract-classify-v1`, Case policy `m1-review-only-v1`, no ruleset, and no live System Registry revision.
- Installed Codex CLI `0.172.0`. The live isolation and tenant consent checks require operator configuration.

## Remaining live verification

The separate OS-user launcher needs a real positive canary, normal Codex sign-in, and a permitted analysis on the target machine. The deny-root fallback is disabled. The stock profile probe allowed a synthetic out-of-workdir file under `/private/tmp`. Adding explicit temp-directory denies passed the sandbox-command canary. The actual signed-in `codex exec` path with those settings still needs verification.

Confirm with live Graph that the authorized tenant exposes the configured folders and reply headers in the selected metadata fields. With the operator present, import the actual Registry, choose an actionable email and related reply, run the analysis and verification, and compare the case and decision records after restart.

Reproduce build and targeted checks with `npm --prefix ui run typecheck`, `npm --prefix ui run build`, `go vet ./...`, and `go test ./...`. The [setup and runtime commands](../README.md#build-and-run-m1) describe the steps for collecting LIVE evidence.
