# M1 acceptance evidence

| Scenario | Requirements | Mode | Status | UTC observation | Redacted evidence IDs | Expected | Observed |
|---|---|---|---|---|---|---|---|
| A01 live vertical slice | R01, R04–R08 | LIVE | **BLOCKED** | 2026-12-09 03:39 | None | Read actual delegated Outlook mail and its reply, validate a real Codex proposal, review and verify a Mail Case, then reopen it after restart. | Doctor reported no configured tenant-authorized public client and no configured distinct OS-user launcher. The installed Codex CLI reported `Not logged in`. No operator verification or company mail observations. |
| POC restart | R03, R07, R08, R12, R13 | LIVE | **BLOCKED** | 2026-12-09 03:39 | None | Recover the same live case, replies, decisions, annotations and audit entries after restarting. | The live case could not be created because A01 was blocked. |
| Native local startup and restart | R12–R14 | TARGETED | PASS | 2026-12-09 03:39 | Temporary empty local database | Start the binary, serve its embedded UI, authenticate, report integration status, refuse a second process, restart. | Loopback HTTP served the UI and authenticated API. A concurrent CLI process was refused. On restart Doctor read the same schema. |
| Scoped Case and Observed Reply restart | R03, R05–R08, R12, R13 | TARGETED | PASS | 2026-12-09 03:39 | `TestScopedMailCaseRestart` synthetic records | Use the HTTP API and SQLite to store evidence, manually create one case, retry the command, confirm the header-backed reply, and recover the case and audit entries. | The repeated command replayed its receipt. The reply first appeared as pending and then as an Observed Reply following confirmation. The case, two operations, and audit entries reappeared after reopening the database. |

## Version Manifest

- Native smoke build `061914ecd9e00d8f1d2d49058d5763a4c1c51869788e5120ccb6cf45f8816bfd+dirty` on darwin/arm64 with Go 1.27.5.
- SQLite schema `8`, extraction prompt and provider schema `m1-extract-classify-v1`, Case policy `m1-review-only-v1`, no ruleset, and no live System Registry revision.
- Installed Codex CLI `0.172.0`. The live isolation and tenant consent checks require operator configuration.

Reproduce build and targeted checks with `npm --prefix ui run typecheck`, `npm --prefix ui run build`, `go vet ./...`, and `go test ./...`. The [setup and runtime commands](../README.md#build-and-run-m1) describe the steps for collecting LIVE evidence.
