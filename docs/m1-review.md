# M1 engineering review (#20, PR #21)

This review compares `main...HEAD` at reviewed head `9e42f7b` and records the fixes on this branch. An independent GPT-family explorer reviewed claims about the runner, OAuth and provenance against sudo and Codex 0.172.0 source and Microsoft Learn ([report](#independent-explorer)). Evidence labels follow spec #2 §5: **TARGETED** means controlled tests or synthetic input, and **LIVE** means real Graph, real mail and operator verification. No LIVE scenario has run, so A01 and the POC restart remain **BLOCKED** (see [m1-evidence.md](m1-evidence.md)).

> **2026-12-09 owner decision.** Mandatory platform-specific Codex isolation (E1) is deferred to the Formal Release gate ([decisions.md](agents/decisions.md), [ADR 0009](adr/0009-best-effort-codex-isolation-until-formal-release.md)). E1-related findings are marked **DEFERRED — Formal Release Gate**. The `sudo` launcher, canary and protected-path code were removed. Platform-independent controls stay: tool features disabled, event allowlist, scrubbed environment, empty private working directory, own session and group kill, and synthetic preflight. Residual isolation risk is accepted and reported, never marked PASS.

Status values:

- **Fixed:** a confirmed defect, fixed with a regression test on this branch.
- **Confirmed defect:** reproduced and still open.
- **Potential risk:** inferred, not reproduced.
- **Operational blocker:** needs operator, tenant or live action.
- **Deferred:** outside M1, or P2–P3 work left for later.
- **DEFERRED — Formal Release Gate:** E1 isolation work, deferred by the 2026-12-09 owner decision.
- **Verified pass:** checked and correct.

## Table A — Engineering Risks

| ID | Severity | Finding | Evidence | Status | Recommended Action |
|---|---|---|---|---|---|
| ER-02a | – | **Separate-OS-user runner isolation (E1).** Before the 2026-12-09 decision, a `sudo` launcher, UID checks, a fail-closed canary trampoline and launcher signalling ran on every probe and analysis. | `runner.go` at `7ae1597`; `TestProbeReportsReadableCanaryAndMissingDedicatedSignIn` (removed) | **DEFERRED — Formal Release Gate** | Removed in favour of best-effort execution (ADR 0009). Choose and verify isolation for the actual host at Formal Release. |
| ER-02b | P1 | **`sudo` 1.9.17p2 enables `use_pty` by default**, which would have broken the launcher process-group proof. | `sudo -V`; `TestLauncherStartsInItsOwnSession` (red/green, `6197272`) | **DEFERRED — Formal Release Gate** | The launcher was removed. The CLI still starts in its own session (`TestRunnerStartsInItsOwnSession`) so that the group kill and terminal-signal isolation hold. |
| ER-02c | P2 | **umask could block a cross-user runner.** | `TestRunnerStagedFilesIgnoreUmask` (removed) | **DEFERRED — Formal Release Gate** | Moot with a same-user runner: the per-run directory is private (`0700`). |
| ER-02d | P1 | **The canary missed the operator home and per-user `TMPDIR`.** | `ls -ld ~`, `dscl`; `TestProtectedPathsIncludeAppHomeAndPrivateTemp` (removed) | **DEFERRED — Formal Release Gate** | Codex now runs as the MailOps user and can read that user's files. This is listed as a residual risk in Doctor. |
| ER-02e | P1 | **Codex exec exposed tool surfaces outside the read-only sandbox:** apps/connectors, plugins, browser and computer use, hooks, image generation (a separate backend), and agent spawning. These were rejected only after the run. | Real CLI 0.172.0 with synthetic input: input tokens fell from 13,962 to 12,525 across both fixes, and the results stayed valid. The explorer's captured request showed `spawn_agent` and Code Mode `exec`. Test: `TestExecuteDisablesToolSurfacesOutsideTheSandbox`. | Fixed (`6197272`, `7ae1597`) | Code Mode stays on: disabling `code_mode_host` makes the real CLI emit an error item on every run. Its nested exec runs inside the read-only sandbox (residual risk, ADR 0009). |
| ER-02g | P1 | **The post-run guard was a denylist.** It accepted `collab_tool_call`, `todo_list` and unknown item types. | Explorer ran the exact parser on Codex-shaped events. Test: `TestFinalMessageAdmitsOnlyAgentMessagesAndReasoning`. | Fixed (`7ae1597`) | Only reasoning and `agent_message` items are admitted. |
| ER-02h | P2 | **The canary checks named paths** (hard links, TOCTOU, Keychain not exercised). | Explorer fixtures | **DEFERRED — Formal Release Gate** | — |
| ER-02i | P2 | **Doctor READY did not prove a usable `exec`.** | Explorer: `login status` makes no inference call | Fixed (`7ae1597`) | `mailops doctor -codex-preflight`. Production binary on a temporary data directory: READY, preflight `completed`, 2 issues (TARGETED, synthetic). |
| ER-02j | P2 | **sudo I/O logging could record prompts.** | sudo source (explorer) | **DEFERRED — Formal Release Gate** | No `sudo` path remains. |
| ER-02f | – | **The operator's Codex sign-in could not serve MailOps under E1.** | Doctor at `7ae1597`: `separate OS user launcher requires…` | Superseded (2026-12-09) | MailOps now uses the signed-in CLI, optionally with a dedicated `CODEX_HOME`. The Codex blocker for A01 is cleared (see m1-evidence). |
| ER-02k | P1 | **Residual isolation risk of the best-effort runner.** Codex runs as the MailOps OS user, and its read-only sandbox can read that user's files, including the data directory. Model tools inside the sandbox remain. | ADR 0009; Doctor `residual_risks`; explorer sandbox read test | Accepted residual (owner 2026-12-09), **DEFERRED — Formal Release Gate** | Never report it as PASS. Re-decide at Formal Release on the actual host. |
| ER-03a | – | **Graph transport.** Only GET to `graph.microsoft.com/v1.0/me/{mailFolders,messages}` is allowed. Immutable-ID `Prefer` is set on every request. Redirects are refused. `nextLink` is checked for host and path. 429 `Retry-After` reaches the job; 401 maps to reauth and 403 to denied. | `graph.go`; `TestTARGETEDReadOnlyEgress`; `TestTARGETEDGraphFaultsLeaveDurableRoundState` (new: durable round state, a single Graph call) | Verified pass (TARGETED) | — |
| ER-03b | P2 | **The list query is untested against a tenant.** It is an OR-of-ranges `$filter` with 9-digit fractional timestamps and no `$orderby`. | `messages.go` | Potential risk | Capture the exact list URL result during A01. Truncate to seconds if Graph rejects it. |
| ER-03c | P2 | **Token scope admission rejected any extra consented scope.** Microsoft documents that a `Mail.Read` request can return previously consented Graph scopes ([MSAL consent lifetime](https://learn.microsoft.com/en-us/entra/msal/javascript/browser/resources-and-scopes#consent-lifetime), found by the explorer), so a typical tenant client could fail with a generic `permission_denied`. | `oauth.go` `admitScopes`; `TestTokenScopeAdmission` | Fixed (`717229d`, `7ae1597` for `*.Read.Selected`) | Extra `*.Read`/`*.ReadBasic` scopes are admitted. Write or non-Graph scopes are blocked as `write_scope_granted`. |
| ER-03d | P3 | **No forced token refresh on 401** (CAE or revocation). | `oauth.go`, `graph.go` | Deferred | Drop the cached access token and refresh once on 401. |
| ER-04 | P2 | **Migrations.** All migrations run in one `BEGIN IMMEDIATE` transaction. A failure rolls back and stops startup, and a newer schema is refused. 8→11 was verified natively (m1-evidence). There is no pre-migration backup, versions are positional, and there is no failed-migration test. | `store.go`; m1-evidence "Independent checks" | Deferred (backup and restore are M6) | Before migrating, write a `VACUUM INTO` copy (mode 0600). Pin the migration order with a test. |
| ER-05 | P1 | **Replies are correlated only from literal `In-Reply-To`/`References` headers.** Sent Items copies may lack `internetMessageHeaders`, and the UI cannot distinguish "no reply" from "headers absent". | `evidence/identity.go`, `queries.go`, `cases.tsx` | Operational blocker | A01: check a known real reply. If its headers are missing, compare the read-only `PidTagInReplyToId` (0x1042) before changing correlation. |
| ER-06a | P2 | **Escaped Codex tool children** (`setsid` / `detach_from_tty`) survive the group kill. | Risk-review stub experiment | Residual risk (Doctor), deferred | Revisit with the host-specific isolation design. |
| ER-06b | – | **Timeout and cancellation kill the CLI's process group.** Output is capped at 1 MiB and WaitDelay is set. | `TestTimeoutKillsExecutableProcessGroup`; `TestRunnerStartsInItsOwnSession` | Verified pass (TARGETED) | — |
| ER-06c | P3 | **Shutdown during an analysis journals "canceled".** The job then needs a manual retry. | `service.go`, `jobs.go` | Deferred | — |
| ER-07a | – | **Crash between provider result and commit.** The result is journaled and then published. After a restart, `Recover` publishes it with no new provider call. Exactly one case results, a different-key replay is idempotent, and a different command conflicts. | `TestFinishedProviderRunIsPublishedAfterRestart`; new `TestTARGETEDCrashAfterProviderRunCreatesAtMostOneCase` | Verified pass (TARGETED) | — |
| ER-07b | P3 | **A crash during the Codex process** leaves an interrupted attempt with no completed run. It needs an explicit requeue. | `service.go` | Potential risk (accepted) | Shown as "provider attempt pending or interrupted". |
| ER-07c | P2 | **The scope lock was held across the Codex call.** A scope change stalled intake pages for up to the 2-minute deadline. | New `TestTARGETEDScopeChangeDuringAnalysisDoesNotStallIntake`: red (2.8 s stall) before the fix, green after | Fixed (`7cefc79`) | `Request.Admit` re-checks scope immediately before the provider call. |
| ER-08 | P3 | **Legacy schema 8 revisions with a NULL subject** deferred analysis with a generic "body not ready" reason. | m1-evidence native upgrade; `TestAnalyzeKeepsThePreciseEvidenceNotReadyReason` | Fixed (`408f49f`): the deferral now names the legacy revision | A refetch or supersede path is still deferred. No live schema 8 data exists. |
| ER-09 | P3 | **Deny-root permission-profile fallback.** | Ledger: the macOS profile admitted a `/private/tmp` canary | **DEFERRED — Formal Release Gate** | Not implemented and not planned before Formal Release (ADR 0009). |
| ER-10 | P3 | **Every rejected unauthenticated request appended an immutable audit row.** | 500 cross-site POSTs produced 500 rows; `TestUnauthenticatedDenialAuditsAreAggregated` produces 1 | Fixed (`408f49f`) | Denials are aggregated per reason per minute with a suppressed count, and every request is still refused. |
| ER-11 | P3 | **`POST /mail/{id}/analyze` returned 202 `queued` when nothing was queued.** | `TestTARGETEDRepeatedAnalysisRequestIsHonest` | Fixed (`408f49f`, `51dac84`) | A `needs_attention` job is requeued with a new basis. An already analyzed revision returns 409. |
| ER-12 | P3 | **A crash left `fumeki-codex-*` per-run directories.** | `TestSweepRemovesOnlyStaleRunDirectories` | Fixed (`408f49f`) | — |

## Table B — Standards

Sources: AGENTS.md, GLOSSARY.md, ADR 0001–0008, decisions.md E1–E5, and #20 Implementation and Testing Decisions.

| ID | Standard | File / Line | Finding | Severity | Recommended Fix |
|---|---|---|---|---|---|
| SB-01 | #20: "a denied action returns 403-equivalent, changes no state and leaves a persisted denial audit" | `internal/app/targeted_access_test.go` | No module-level denial test existed. | P1 | **Fixed** (`7cefc79`): reduced actors at Commit, Import, Detail and Fetch. The test asserts unchanged counts and a durable denial audit, and asserts a sensitive-read audit on a body open. |
| SB-02 | #20 TARGETED list: BUSY_SNAPSHOT, at most one case after a crash, intake continues, 429 surfaced to MailSync | `internal/store/busy_test.go`, `internal/decision/crash_cases_test.go`, `internal/app/targeted_runner_test.go`, `internal/app/targeted_graph_faults_test.go` | These tests were missing. | P1 | **Fixed** (`7cefc79`). |
| SB-03 | ADR 0006: "A page transaction holds only MailSync rows, enqueued jobs and the next checkpoint" | `app/app.go:44` ← `mailsync/intake.go`; `evidence/identity.go` | The intake page transaction writes `evidence_observed_reply_headers`, which Evidence owns. | P2 | Carry the headers in the evidence job payload. |
| SB-04 | #20: "Every exported module entry point takes an Actor"; denials audited in their own transaction | `app/app.go` case dependencies; `registry.LatestTx`; `decision.GetBasisTx`/`GetProposalTx` | The app hard-codes `access.Operator()`. Denials inside a transaction are not audited. Latent, because only the operator reaches Commit. | P2 | Thread the actor through `cases.Dependencies`. |
| SB-05 | Same | `jobs.List/Requeue`, `audit.Recent`, `DeviceAuth.Login` | Kernel entry points take no Actor, and `DeviceAuth.Login` is unused. | P2 | Record a kernel exemption in an ADR, or add the checks. Delete the unused login. |
| SB-06 | ADR 0001: "automation eligibility, a pure function producing Auto/Review/Deferred" | `decision/policy.go` `eligibility` | The disposition was set inline. | P2 | **Fixed** (`dfc994f`): one pure `eligibility(kind)`, with a table test. M1 never returns Auto. |
| SB-07 | AGENTS.md: use GLOSSARY vocabulary (Mailbox Item vs mailbox) | `decision/model.go` `MailboxID`; `app.go` exclusions | `mailbox_id` holds a Mailbox Item ID. Exclusions store an item ID in `logical_email_id`. | P2 | Rename to `mailbox_item_id`. Leave `logical_email_id` NULL for exclusions. |
| SB-08 | #20: no long transaction or lock around AI calls | `mailsync/items.go` `WithCandidate` | The scope lock was held across Codex (see ER-07c). | P2 | **Fixed** (`7cefc79`). |
| SB-09 | #20: tests use the application seam; the decision table covers "× aspect" | `decision/crash_cases_test.go`, `cases/admissibility_test.go`, `cases/stories_test.go` | Tests drove unexported helpers, and the decision table covered only the title aspect. | P2 | **Fixed** (`592dcfa`, `51dac84`): the crash test drives production `Analyze` with a stub CLI. `TestAdmissibilityEveryAspect` and `TestTARGETEDCommitAuthorityAndStalenessPerAspect` cover all six aspects. |
| SB-10 | #20: "versioned migrations; a failed migration stops startup safely" | `app/app.go`, `store.go` | Versions are positional, and there is no failed-migration or 8→11 test (8→11 was checked natively by hand). | P3 | Use an explicit migration registry, plus a failing-migration test. |
| SB-11 | ADR 0008: modules own their transaction boundaries | `app/routes.go`, `app.go` | The app opens transactions to call `GetBasisTx` and `jobs.Enqueue`. | P3 | Add module-owned entry points. |
| SB-12 | ADR 0008: store is the kernel | `decision/service.go` `newBasis` | Raw SQL reads `commit_clock`. | P3 | Add `store.CurrentCommit`. |
| SB-13 | ADR 0001 / E4: per-aspect `source` | `cases/mutation.go` `setFact` | Facts were always `source=human`, which erased AI provenance. | P1 | **Fixed** (`ebf1f9a`): unchanged proposal values are `ai`+confirmed, and any confirmed fact keeps authority. |
| SB-14 | ADR 0001: per-aspect staleness | `cases/admissibility.go` | Staleness is checked only for aspects that the command lists. The UI sends none for reply decisions. | P3 | Require expected versions for changed aspects. |
| SB-15 | ADR 0001 time capture | `cases/persist.go` vs `mailsync`, `decision` | Cases use RFC3339Nano, which is not fixed-width, while other modules use a fixed 9-digit form. Text sort order can differ. | P3 | Use one time helper. |
| SB-16 | ADR 0006: per-folder checkpoints | `mailsync/schema.go` | Progress is keyed by (round, folder). | P3 | Add a per-folder checkpoint table before M2. |

Heuristic smells (judgement calls, not violations):

- **Duplicated Code:** candidate and exclusion reasons (`items.go`); ID, time and `validID` helpers.
- **Shotgun Surgery:** proposal ID `basis/slot` formatting; sentinel-error mapping in both `routes.go` and `app.go`.
- **Feature Envy:** `app.caseProposal`.
- **Speculative Generality:** unused `mailsync.Intake`, `evidence.CurrentRevision` and `decision.Service.Proposal`; never-set `Request.LedgerSeq`; job priority across kinds.
- **Primitive Obsession:** access action and scope strings.

Verified compliant (TARGETED):

- **Transactions:** `BEGIN IMMEDIATE` through a single writer and a read-only pool. `TestTARGETEDConcurrentWritersAndStaleReadersNeverBusy` passes; a deferred upgrade on a second connection reproduces 517.
- **Store kernel:** pragmas and the OS lock.
- **Audit:** the audit and all decision, registry and scope tables are append-only.
- **Network and AI calls:** no transaction is held across Graph or Codex.
- **Intake atomicity:** page, jobs and checkpoint commit in one transaction (failpoint test).
- **Egress guard.**
- **Basis first:** the Decision Basis is persisted before the provider call.
- **Idempotency keys:** never taken from AI output.
- **Command replay and conflict.**
- **Human authority:** non-human sources are rejected in M1.
- **Schema capture checklist:** present.
- **UI vocabulary:** "Observed Replies" and "No observed reply…".

## Table C — Spec Compliance (#20 stories)

No story has LIVE evidence. "PASS (TARGETED)" means code plus a test or native smoke check that demonstrates the story without a live element.

| Requirement | Implementation | Evidence | Mode | Status | Gap |
|---|---|---|---|---|---|
| #1 Single native executable (R13) | `cmd/mailops`, `web/assets.go` | Native build and Doctor at `7cefc79`; serve smoke | TARGETED | PASS | — |
| #2 Setup wizard (R01) | `main.go` `setup` | None | — | BLOCKED | Needs a tenant client and a runner account |
| #3 Doctor report (R13) | `app.Doctor`, `decision.Probe`, `doctor -codex-preflight` | Doctor JSON: OS, build, DB, schema, Graph, Codex READY/BLOCKED with `mechanism: best-effort`, `isolation: false`, residual risks | TARGETED | PASS | Granted scopes only after a live sign-in. The runner-isolation result is reported as a residual risk, not a check. |
| #4 Refuse second instance (R13) | `store.go` flock | `TestSingleInstanceAndDurableCommits`; native second process | TARGETED | PASS | — |
| #5 Protected data location (R12) | `store.go`; Keychain | Native: repo directory refused; modes 0700/0600 | TARGETED | PASS | Keychain write unverified LIVE |
| #6 Precise blocker (R01) | `graph.go`, `intake.go`, `runner.go`, `oauth.go` | Graph-fault and runner tests; new `write_scope_granted` | TARGETED | PARTIAL | The folder name is not in the round reason |
| #7 Authenticated session (R12) | `web/server.go` | `TestLocalSessionOriginAndCSRF` | TARGETED | PASS | Sessions are in memory |
| #8 Loopback, Host/Origin, CSRF (R13) | `web/server.go` | Same, plus native curl | TARGETED | PASS | — |
| #9 Explicit roles and scope (R12) | `access.go` | Doctor shows roles and grants | TARGETED | PARTIAL | `Operator()` is hard-coded, with no stored grant |
| #10 Audit denials and sensitive reads (R12) | `access.go`, `evidence/service.go` | `TestTARGETEDDeniedActorChangesNothingAndIsAudited` | TARGETED | PASS | — |
| #11 Delegated login and own token cache (R01) | `oauth.go`, `keychain_darwin.go` | `TestTokenScopeAdmission` (scope rule only) | — | BLOCKED | Never run live |
| #12 Mail.Read only (R01) | `oauth.go` | `TestTokenScopeAdmission` | TARGETED | PARTIAL | LIVE consent unverified |
| #13 Block non-read egress (R01) | `graph.go` | `TestTARGETEDReadOnlyEgress` | TARGETED | PASS | — |
| #14 Choose folders and days (R01) | `mailsync/service.go` | Vertical and page-atomicity tests | TARGETED | PASS | Live folder list unseen |
| #15 Mailbox Item key (R03) | `mailsync/schema.go` | Page-atomicity test (case-sensitive IDs) | TARGETED | PASS | — |
| #16 One item, two memberships (R03) | `items.go` | Page-atomicity test | TARGETED | PASS | — |
| #17 Append-only intake and scope history (R02) | Triggers | Page-atomicity test; native trigger check | TARGETED | PASS | — |
| #18 Metadata first, body for candidates (R03) | `messages.go`, `items.go` | Page-atomicity test (`bodyCalls==0`) | TARGETED | PASS | — |
| #19 Sanitized HTML (R03) | `sanitize.go`, CSP | Page-atomicity and vertical tests | TARGETED | PASS | — |
| #20 Unfetchable mail shown pending (R03) | `evidence/service.go` | `TestTARGETEDUnfetchableMailShownPendingWithReason` (403, 404 and unparseable bodies stay listed with the reason and survive a restart) | TARGETED | PASS | — |
| #21 Logical Email dedup (R03) | `identity.go` | Page-atomicity test | TARGETED | PARTIAL | Missing Message-ID path untested |
| #22 Outlook link and event times (R03) | `items.go` | Page-atomicity test | TARGETED | PARTIAL | webLink untested |
| #23 Exclusion Classification Records (R04) | `items.go`, `decision.Exclude` | Vertical test | TARGETED | PASS | — |
| #24 Decision Basis before the call (R04) | `decision/service.go` | `TestAnalyzePersistsBasis…`; crash test | TARGETED | PASS | — |
| #25 Registry-grounded Codex issues (R04/R06) | `policy.go`, `runner.go` | Production binary `doctor -codex-preflight`: READY and `completed` with 2 Registry-grounded issues (synthetic mail); real CLI runs with an injected instruction | TARGETED | BLOCKED (LIVE) | Real mail and Registry (A01). Isolation is not an A01 gate (ADR 0009). |
| #26 Invalid proposal → Review/Deferred (R04) | `policy.go` | `TestExecutableOutputIsGatedBeforeProposal` | TARGETED | PASS | — |
| #27 Mail instructions treated as data (R03/R04) | Prompt framing, tool features disabled, event allowlist, ID/owner/evidence validation | `TestFinalMessageAdmitsOnlyAgentMessagesAndReasoning`; `TestExecutableOutputIsGatedBeforeProposal`; real CLI ignored an injected "run ls/cat, assign own-zzz" instruction in four runs | TARGETED | PASS | Not observed on real mail |
| #28 Intake continues and backlog visible (R04/R13) | One worker per kind; `CheckCandidate` | `TestTARGETEDBlockedCodexDefersAnalysisAndIntakeContinues`; scope-stall test | TARGETED | PASS | — |
| #29 Codex call provenance (R04) | Attempts and runs tables | `TestFinishedProviderRun…`; crash test | TARGETED | PARTIAL | CLI version and raw output not asserted after a real run |
| #30 Crash never duplicates a case (R13) | Journal then publish; proposal applications | `TestTARGETEDCrashAfterProviderRunCreatesAtMostOneCase` | TARGETED | PASS | A crash during the Codex process needs a requeue (ER-07b) |
| #31 No automatic case actions (R07) | `mutation.go` | Native `source:"ai"` → 409 | TARGETED | PASS | — |
| #32 Review queue side by side (R07) | `ui/src/review.tsx` | Orca browser over a canned Graph upstream with the real Codex CLI: two proposals rendered next to the email evidence | TARGETED | PASS | Real mail (A01) |
| #33 Create from proposal and edit (R06) | `mutation.go`, `case-form.tsx` | `TestProposalFactProvenance`; browser run (accept unchanged, change owner); history test | TARGETED | PASS | — |
| #34 Manual case from any email (R05) | `mutation.go` | Vertical test | TARGETED | PASS | — |
| #35 One email → two cases (R05) | `(basis, issue_index)` | `TestProposalFactProvenance` | TARGETED | PASS | — |
| #36 Link email to an existing case (R05) | `KindLinkEmail` | `TestTARGETEDLinkEmailToExistingCase` | TARGETED | PASS | — |
| #37 Fact source and confirmed shown (R07) | `setFact`, `cases.tsx` | `TestProposalFactProvenance` | TARGETED | PASS | Fixed in `ebf1f9a` |
| #38 Confirmed fact not overwritten by AI (R07) | `admissibility.go` | `TestAdmissibility`; provenance test | TARGETED | PASS | — |
| #39 Stale proposal shown with difference (R07) | `mutation.go` `StaleError` | `TestTARGETEDStaleProposalBasisDifferences` (evidence, Registry, scope, per-aspect) | TARGETED | PASS | — |
| #40 Human Correction distinct (R07) | `case_human_corrections`; `case-form.tsx` explicit choice | `TestTARGETEDHumanCorrectionIsDistinctFromBusinessChange`; browser: a changed owner requires choosing correction or business change (`52e2902`) | TARGETED | PASS | — |
| #41 Explicit Verified Annotation (R07) | `case_verified_annotations` | `TestTARGETEDVerifiedAnnotationIsExplicitAndUnique`; browser run | TARGETED | PASS | — |
| #42 Lifecycle starts pending; human-only changes (R06) | `mutation.go` | Provenance test (pending confirmation) | TARGETED | PASS | — |
| #43 Who, when, learned, what, why (R12) | `persist.go` | `TestTARGETEDOperationHistoryFields` | TARGETED | PASS | — |
| #44 No double-apply (R13) | `commit.go` | Vertical and crash tests | TARGETED | PASS | — |
| #45 Observed Reply with time and sender (R08) | `evidence/queries.go`, `cases/query.go` | Vertical test (header-backed reply) | TARGETED | BLOCKED (LIVE) | Sent Items header coverage (ER-05) |
| #46 Suggest reply link, confirm or reject (R05) | `mutation.go`, `cases.tsx` | `TestTARGETEDReplyLinkConfirmAndRejectAcrossTwoCases`; `TestTARGETEDOneReplyConfirmedOnOneCaseRejectedOnAnother`; browser confirm | TARGETED | PASS | Real Sent Items headers (ER-05) |
| #47 "No observed reply" wording (R08) | `cases.tsx` | Code inspection | — | PASS | Cannot say "headers unavailable" (ER-05) |
| #48 Restart durability (R13) | Store and ledgers | Vertical, crash and denial-restart tests | TARGETED | BLOCKED (LIVE) | POC restart is LIVE-only |
| #49 Version Manifest (R12/R13) | `app.Doctor` | Doctor at `7cefc79` | TARGETED | PARTIAL | Not attached per record until A01 runs |
| #50 A01 evidence record (§5) | `docs/m1-evidence.md` | A01 BLOCKED | LIVE | BLOCKED | Runner account, tenant client, Registry, operator |
| #51 Registry import fields (R06) | `registry.go` | `registry_test.go` | TARGETED | PASS | — |
| #52 Registry revisions append-only (R06) | Triggers | `registry_test.go`; native check | TARGETED | PASS | — |

TARGETED test checklist from #20 (status after this review):

| Test | Status |
|---|---|
| Decision table | PASS: every aspect × source × confirmed × origin × freshness |
| Crash recovery | PASS |
| Intake failpoint | PASS |
| BUSY_SNAPSHOT | PASS |
| Egress | PASS |
| Graph faults | PASS |
| Runner stub | PASS, plus the session and scrubbed-environment tests |
| Untrusted instruction | PASS: event allowlist regression plus real-CLI synthetic injection |
| Access | PASS |
| Single instance | PASS |
| Restart | PARTIAL: counts, not full identity |
| Isolation canary | **DEFERRED — Formal Release Gate** (ADR 0009). Doctor reports the residual risk instead. |

**Deferred by owner decision (2026-12-09):** the E1 isolation canary, the separate-OS-user runner, the deny-root fallback, and "Codex isolation canary: doctor reports BLOCKED when the planted file is readable" (#20 Testing Decisions) are **DEFERRED — Formal Release Gate**.

**Omissions:** delegated-login TARGETED test (the token endpoint is not injectable).

**Incorrect behaviour found and fixed:** fact provenance (SB-13), scope-lock stall (ER-07c), extra-scope sign-in block (ER-03c), launcher session (ER-02b).

**Open:** none from the TARGETED review. LIVE items remain (A01, POC restart, ER-03b, ER-05).

## Independent explorer

A GPT-family explorer reviewed `841a333`. Its report is in `/tmp/explore-mailops/report.md` (OS temp folder, not in Git). Verdicts:

1. **Setsid and sudo `use_pty`: supported.** sudo 1.9.17p2 source skips the pty when `/dev/tty` cannot be opened. `Setsid` makes `/dev/tty` return `ENXIO`, and non-pty sudo keeps the process group. Escaped Codex helpers remain (ER-06a).
2. **Tool coverage: refuted as a general guarantee.** Image generation and agent spawning remained, and the event parser accepted tool items. Fixed in `7ae1597` (ER-02e, ER-02g).
3. **Extra consented scopes: supported,** with a false `write_scope_granted` diagnostic for `Files.Read.Selected`. Fixed.
4. **Canary: named-path checks supported; a universal READY guarantee refuted** (hard links, TOCTOU, Keychain not exercised) (ER-02h).
5. **AI provenance on confirmed facts: supported.**

**Scope creep:** a small `GET /api/v1/audit`; the mailbox-binding guard and reply matching from metadata headers (defensive); dead code (see smells). No Out-of-Scope feature was built.
