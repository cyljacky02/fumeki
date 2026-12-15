# M2 acceptance evidence (issue #22)

Status as of 2026-12-11, branch `cyljacky02/m2-reliable-mail-per-folder-delta-checkpoints-du`. CI results are listed against the commit they ran on; see the CI row.

- **TARGETED** results come from injected seams: the Graph `http.RoundTripper`, the Classic Outlook COM JSON executor, a real temporary SQLite database, `codexstub` and the clock. They are never counted as LIVE.
- **LIVE (Local Classic Outlook)** and **LIVE (Graph Delta)** are reported separately, as ADR 0013 and the owner decision of 2026-12-11 require.

## Summary

| Scenario | Mode | Status | Evidence |
|---|---|---|---|
| A02 Sync Baseline, recurring delta / watermark poll, Backfill, ID-set reconciliation | TARGETED | PASS (local macOS, `go test -race ./...`) | `TestTARGETEDCOMRecurringSyncMoveAndReconcile`, `TestTARGETEDCOMBackfillAgeingCacheAndUnavailability`, `TestTARGETEDGraphDeltaAtomicityMoveAndReconcile` |
| A03 replay, dedup, atomic checkpoints, edge cases | TARGETED | PASS (local) | see the A03 table (P04b resolved via option 2: Graph `bodyPreview` hash & COM `Size`) |
| A05 failures, backoff, rebaseline, independent processing | TARGETED | PASS (local) | see A05 table |
| Cross-platform CI (Windows, Linux `-race`, macOS `-race`, container smoke, UI) | TARGETED | PASS | PR #23 run [48822337975](https://github.com/cyljacky02/fumeki/actions/runs/48822337975) at `5a8df32` (all P01–P09 and final-review fixes): all 5 jobs passed. On the Windows runner the real COM script test runs under `powershell.exe` 5.1. |
| A02/A03/A05 on real mailbox mail | LIVE (Local Classic Outlook) | **PENDING**: operator Windows host | spike and checklist below |
| A02/A03/A05 on real mailbox mail | LIVE (Graph Delta) | **BLOCKED** | tenant Admin Consent for `Mail.Read` (2026-12-11) |

## A02: baseline, recurring sync, Backfill, reconciliation (TARGETED)

| Check | Test | Observed |
|---|---|---|
| Baseline round per folder, then recurring polls on the 5-minute interval driven by the injected clock | `TestTARGETEDCOMRecurringSyncMoveAndReconcile`, `TestTARGETEDSchedulerCadenceAndSettings` | first tick → `baseline`; ticks inside the interval start nothing; reconciliation follows the baseline and then runs on its own cadence |
| Graph follows the committed `deltaLink`; `@removed` recorded | `TestTARGETEDGraphDeltaAtomicityMoveAndReconcile` | poll requests carry `$deltatoken`; 2 removals, 1 addition |
| Independent reconciliation reaches 100% match on a stable set | both COM and Graph tests | `matched=3` (COM) and `matched=6` (Graph), with `missing=0` and `unresolved=0` |
| Reconciliation catches an injected miss | COM `HiddenFromScan`, Graph `HiddenFromDelta` | `missing=1`; the item is ingested by a targeted fetch |
| An inaccessible item becomes an explicit gap | Graph item returning 403 | `unresolved=1`; open `reconcile_unresolved` gap; `SyncCoverage=partial`; Health shows `data_may_be_incomplete` |
| Backfill ingests an out-of-window date range as an explicit boundary extension | `TestTARGETEDCOMBackfillAgeingCacheAndUnavailability` | backfilled item is a candidate with evidence; the event time is preserved; an invalid range returns 400 |

## A03: replay, dedup, atomicity (TARGETED)

| Check | Test | Observed |
|---|---|---|
| A page aborted by a SQLite trigger failpoint leaves no partial items, jobs or checkpoint | `TestTARGETEDGraphDeltaAtomicityMoveAndReconcile` | only the first committed page exists; the checkpoint cursor and last-complete time stay empty |
| Restart mid-round resumes from the committed `nextLink`; replay creates no duplicates | same | no new initial delta request; 6 items and 6 evidence jobs after replay |
| Read/unread (`changeKey` bump) does not enqueue evidence or analysis | COM and Graph tests, `TestTARGETEDBusinessDigestIgnoresMetadataOnlyChanges` | evidence-job count unchanged |
| A move between selected folders keeps the Mailbox Item, Logical Email, Evidence and Mail Case (Graph) | Graph test | same row; membership `archive`, removed from `inbox`; no exclusion record |
| **COM move**: a linked email moves and its EntryID changes | COM test | 1 Mailbox Item; ID rebound; case link resolves to the same item; membership shows the move |
| **COM paging**: an item is modified and one inserted between pages | COM test (fake executor) and `TestTARGETEDRealCOMScriptAgainstMockObjectModel` (the real PowerShell script) | 120 of 120 items plus the mid-round arrival; the modified item is repeated, not skipped |
| `@removed` or disappearance marks the membership removed; evidence kept; case unchanged | Graph and COM tests | `removed_folder_ids` set; revision present; case lifecycle and operations unchanged |
| Copy dedup on Message-ID + sender + sent time with byte-different but text-identical HTML; missing Message-ID stays `pending_identity`; contradiction becomes `collision_review` | `TestTARGETEDAttachmentsIdentityAndLateReplies`, `TestTARGETEDPageAtomicityEvidenceAndScope` | as expected; a re-fetched revision keeps its Logical Email |
| A late reply via Backfill refreshes suggestions without overwriting a confirmed link | `TestTARGETEDAttachmentsIdentityAndLateReplies` | confirmed Observed Reply unchanged; new pending suggestion |
| Content-fetch failure leaves evidence pending, then recovers | `TestTARGETEDUnfetchableMailShownPendingWithReason` (M1) | unchanged |
| **Writer ownership**: Backfill concurrent with a poll | `TestTARGETEDBackfillConcurrentWithPollOwnsNoCheckpoint` | checkpoint, cursor and generation unchanged by the Backfill; the poll advances them; no duplicates |
| **Window ageing** | COM Backfill test | `window_state=outside_window`, `removed_at` empty, no gap |
| Attachment metadata without bytes; on-demand read authorized, size-limited and audited | Evidence test, `TestTARGETEDEgressGuardDeltaAndAttachments` | listing uses `$select=id,name,contentType,size,isInline`; the guard rejects listings that could return `contentBytes`; download 200 with `attachment` and `sandbox` headers; 9 MiB → 413 with no byte request; 3 `sensitive-read` audit records |

## A05: failures and independent processing (TARGETED)

| Check | Test | Observed |
|---|---|---|
| `429 Retry-After` honoured | `TestTARGETEDGraphFaultsLeaveDurableRoundState` (M1, still passing) | `retry_at` and job `available_at` ≥ Retry-After |
| `503` without a header: per-folder capped backoff with jitter (first step in [15 s, 30 s]), then recovery | `TestTARGETEDGraphFaultsRebaselineOfflineAndCoverage`, `TestTARGETEDFolderLocalRetryDoesNotStallHealthyFolder`, `TestTARGETEDTransientFolderExhaustionRecoversAutomatically` | first wait in (0, 31 s]; completes after the clock advances; after 5 transient failures the folder is degraded, not blocked, and the next scheduled poll recovers it |
| `401` → `reauth_required`; automatic polls pause; checkpoint kept | same | tick reports `paused`; cursor and generation unchanged; a manual sync resumes from the deltaLink |
| `403` blocks only the denied folder | same | other folder synced; `permission_denied` gap; scheduled polls skip the folder; the gap resolves after a manual sync succeeds |
| `410` → generation +1, gap, rebaseline and reconciliation | same | `rebaseline_410` gaps resolved by the follow-up reconciliation |
| Offline catch-up | same | 2 h offline with a valid cursor: no gap; with an expired cursor: `offline_unverifiable`, then resolved |
| `SyncCoverage` covered, partial and unknown, as of a cutoff | same and `TestTARGETEDEvaluateCoverage` | unknown before the baseline; partial while a gap is open; covered after resolution |
| COM cache disconnected → `outlook_cache_unsynced`; reconnect closes it through an independent reconciliation | COM Backfill test | gap resolved by a `cache_reconnected` reconciliation round |
| COM unavailable → `retry_wait`, then automatic resume | same | round `retry_wait`, then `complete` |
| Codex hangs while mail sync, evidence and reconciliation continue; Health separates them | `TestTARGETEDCodexHangDoesNotStallMailSync`; M1 `TestTARGETEDBlockedCodexDefersAnalysisAndIntakeContinues` | polls and reconciliation completed; sync healthy; backlog shows analysis `running` |

## UI (TARGETED, browser)

The real embedded UI was served over seeded TARGETED data and driven in the Orca browser.

- The System Health page shows Sync Freshness & Completeness, the Processing Backlog and the Observation Boundary, including the E2 "never observable" statement.
- The "Data may be incomplete" banner appears on Mail Inbox.
- Mail detail lists attachments. Downloading `invoice.pdf` saved the file and the status changed to *Fetched*.

## Pending LIVE (Local Classic Outlook) checklist: operator Windows host, read-only

Before the run, start `mailops serve` with `-source outlook-com` on a new build. The four spike items from #22 are the first four rows.

| # | Check | Pass criterion |
|---|---|---|
| 1 | Move one test-irrelevant email between two selected folders; separately copy one into a selected folder | move: one Mailbox Item showing the new folder and "Removed from" the old one; copy: a distinct item. Record whether EntryID and `CreationTime` change on move and on copy (P06 rule) |
| 2 | Mark an email read during a poll | no new evidence job; nothing skipped |
| 3 | Switch Outlook to Work Offline and back | `outlook_cache_unsynced` gap opens, then resolves after reconnect and reconciliation; record `ExchangeConnectionMode` values |
| 4 | Download one small (<4 KB) and one larger (~1 MB) attachment | bytes match; the small one uses `PropertyAccessor`, the larger one `SaveAsFile` into `attachment-scratch`, which is empty afterwards |
| 5 | Leave MailOps running ≥ 30 min; send yourself a mail | new mail appears automatically within one poll interval |
| 6 | Reconcile now | `matched` = folder count in the window, `missing=0`, `unresolved=0` |
| 7 | Backfill an older week | older mail appears; the checkpoint is unchanged in Health |
| 8 | Close Outlook for one poll, then reopen it | round `retry_wait`, then `complete` without restarting MailOps |
| 9 | Restart MailOps | checkpoints and gaps persist; the next poll is incremental |
| 10 | Time the first Sync Baseline of the largest selected folder | completes without 45-second COM timeouts; record item count and duration |
| 11 | Select Sent Items | System Health and `GET /scope` show `event_fields` = `sent` for Sent Items (`Store.GetDefaultFolder(5)` resolves) |

## Independent review follow-up (P01–P09, 2026-12-11)

| ID | Disposition | Fix | TARGETED regression test |
|---|---|---|---|
| P01 SyncCoverage overclaim | Confirmed | A reconciliation resolves a gap only for the span it observed. An unobserved head is carried forward as a new append-only gap. The Health API and UI separate open gaps from historical ones (historical = entirely before the rolling window and outside Backfill ranges). | `TestTARGETEDPartialGapCoverageIsNotCertified` |
| P02 stale concurrent commits | Confirmed | Commit-time version check on removals; observation-time guard on upserts and membership resurrection; rebind re-checked at commit. | `TestTARGETEDReconcileDoesNotCommitStaleObservations` (barriers) |
| P03 false-success retry | Confirmed | `POST /jobs/{id}/retry` reopens a blocked mail round atomically, refusing superseded scopes and concurrent polls. A blocked round is never reported as success. Retries are audited. | `TestTARGETEDFolderRetriesExhaustedThenOperatorRetry`, `TestTARGETEDAbandonedRoundIsReplacedNotStalled`, `TestTARGETEDOperatorRetryRefusesUnsafeReopen` |
| P04 evidence provenance | (a) Confirmed and fixed; (b) Resolved (owner decision 2026-12-15, option 2) | (a) The body read is verified against the observation's business digest. (b) Added cheap body-change proxies to `businessDigest` (Graph `bodyPreview` SHA-256 hash, never storing raw preview; COM `MailItem.Size`), preserving read/unread stability. | `TestTARGETEDEvidenceNeverCommitsAgainstStaleObservation`, `TestTARGETEDBodyOnlyEditCreatesNewRevision` |
| P05 folder event time | Confirmed | Immutable per-scope, per-folder event field (sent for the source's Sent Items, received otherwise), used everywhere. | `TestTARGETEDFolderSpecificObservationBoundary`, real-script test |
| P06 COM conflation | Confirmed | A rebind requires the old EntryID to be absent plus a matching `CreationTime`. **Unverified assumption:** Microsoft documents only that "a message store sets this property for each message that it creates", and Exchange implements a move as copy plus delete, so a move may also reset `CreationTime`. If it does, the rule fails safe: the moved item becomes a distinct Mailbox Item (never conflated), and the story 25 fallback applies. The original's mail detail reports `observed_as` (the copy in the same Logical Email), and case-proposal admissibility resolves through it. The admissibility mapping is reviewed but not tested end to end, which needs a Codex proposal. LIVE spike item 1 decides the assumption. | `TestTARGETEDCOMCopyIsNotConflatedWithMovedOriginal`, `TestTARGETEDCOMMoveWithoutProofResolvesCaseLinkThroughLogicalEmail`, existing move test |
| P07 folder stall | Confirmed | Per-folder retry state with capped, jittered backoff that resets after a successful page and does not spend the job's retry budget (`jobs.Defer`). The round waits only when all unfinished folders are backing off. Transient exhaustion marks the folder `degraded` (still polled), not `blocked`. Only permanent faults block a folder. | `TestTARGETEDFolderLocalRetryDoesNotStallHealthyFolder`, `TestTARGETEDTransientFolderExhaustionRecoversAutomatically` |
| P08 reconcile dedup | Confirmed | Dedup matches range, rolling window, folders and trigger. | `TestTARGETEDReconcileDedupRespectsRange` |
| P09 401 recovery | Confirmed | One controlled refresh-token grant plus one retry; resume on the first tick after re-authentication (a restart). | `TestTARGETEDGraph401TriggersOneControlledRefresh`, `TestTARGETEDReauthResumesFromCheckpointAfterRestart` |
| CI `TestServeNonLoopback…` | Pre-existing timing fragility, made more likely by M2 | Under CPU contention it fails 18/120 on the branch and 4/120 on pre-M2 `main`. The test now stops `serve` after its listening banner; the security assertions are unchanged. | 0/120 under the same contention |

### Final independent review of the fixes (two reviewers)

- Both reviewers confirmed every named P01–P09 test fails when its fix is reverted.
- They found, and the follow-up commits fix:
  - a historical gap remainder suppressed new gaps of the same kind;
  - folder and job retry budgets were coupled;
  - transient folder exhaustion blocked the folder for scheduled polls;
  - operator retry refused `retry_wait` rounds and could reopen an older poll after a newer one;
  - rebind staleness was checked after the write;
  - the removal timestamp preceded the observation;
  - a store without Sent Items could not be scoped;
  - historical gaps ignored Backfill ranges and were hidden from the UI.

### Acceptance review follow-up (2026-12-15, two-axis code review + Orca browser validation)

- **Spec bugs fixed:**
  - `openGapTx` no longer clamps explicit historical `start` timestamps to `now - scope.Days` (preventing inverted `start > end` historical reconciliation gaps and preventing long-offline `410` / cache-unsynced gaps from overclaiming `SyncCoverage`), and `folderFailure` now attributes failed rounds to `[r.WindowStart, r.WindowEnd]` (`TestTARGETEDHistoricalGapIsNeverInvertedOrOverclaimed`).
  - `replyCandidates` now correlates in both directions so a late-arriving original email pulled via Backfill surfaces as a pending correlation candidate on an existing Mail Case created from its reply (`TestTARGETEDLateArrivingOriginalCorrelatesWithExistingReplyCase`).
  - P04b resolved per owner decision (option 2): Graph `bodyPreview` hash and COM `MailItem.Size` trigger new immutable Evidence revisions on body-only edits without retriggering on read/unread (`TestTARGETEDBodyOnlyEditCreatesNewRevision`).
- **Standards (ADR) fixes:**
  - `cmd/mailops` delegates scope presence check to `mailsync.HasScope` (ADR 0006 & ADR 0008).
  - Classic Outlook COM `attachment-scratch` directory creation/reset and per-request temp subdirectories now delegate to `store.DB.ResetPrivateSubdir` / `NewPrivateTempDir` (ADR 0012, OS-enforced `0700` / Windows NTFS DACLs), retaining any init error fail-closed and reporting it in `Doctor`.
- **Browser UI polish:**
  - `Setup & Doctor` renders object arrays (`sync.folders`, `sync.backlog`) cleanly instead of raw JSON blobs, and `Settings.UpdatedAt` omits zero time (`omitzero`) in JSON (`TestTARGETEDLargeAttachmentPreLabeledAndDoctorOmitsZeroTime`).
  - Attachments exceeding `MaxAttachmentBytes` are pre-labeled `too_large` before download while keeping the server-side `413` + sensitive-read audit check (`TestTARGETEDLargeAttachmentPreLabeledAndDoctorOmitsZeroTime`).

## Decisions and known limits (this branch)

- **Body-only edits (P04b, resolved 2026-12-15 — option 2).** `businessDigest` includes a SHA-256 hash of Graph `bodyPreview` (raw preview is never stored) and Classic Outlook `MailItem.Size`. Edits strictly beyond the 255-character Graph preview or same-byte-length COM edits remain a documented residual trade-off against bulk daily body re-downloads. See `docs/agents/decisions.md`.
- **Graph Sent Items boundary.** Graph delta filters only on `receivedDateTime`. A Sent Items item is stored no earlier than it was sent (received ≥ sent), so the delta baseline is a superset, and the boundary is decided on sent time when the item is persisted. Bodies outside the boundary are never fetched.
- **Items with no event time in their folder** (for example a draft with no received time in Inbox) are not captured, because they cannot be shown to be inside the boundary.
- **Abandoned rounds.** A round whose job reaches `needs_attention` is settled as `blocked`, and the scheduler starts a replacement. The operator retry reopens a blocked round only when it is safe.
- **Re-authentication.** `setup -reauth` needs the instance lock, so it happens across a restart. Automatic polling pauses on a source-wide block only for a block recorded by the running process.
- **Scheduled reconciliation cadence.** The cadence counts only scheduled full reconciliations.
- **Script check on Windows PowerShell 5.1.** `TestTARGETEDRealCOMScriptAgainstMockObjectModel` runs the real script against `testdata/mockcom.ps1`. CI uses `powershell.exe` 5.1 on Windows and `pwsh` 7 on Linux and macOS. This check found and fixed a culture-dependent date-parsing bug.
