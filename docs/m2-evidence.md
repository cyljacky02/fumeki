# M2 acceptance evidence (issue #22)

Status as of 2026-12-11, branch `cyljacky02/m2-reliable-mail-per-folder-delta-checkpoints-du`.

- **TARGETED** results come from injected seams: the Graph `http.RoundTripper`, the Classic Outlook COM JSON executor, a real temporary SQLite database, `codexstub` and the clock. They are never counted as LIVE.
- **LIVE (Local Classic Outlook)** and **LIVE (Graph Delta)** are reported separately, as ADR 0013 and the owner decision of 2026-12-11 require.

## Summary

| Scenario | Mode | Status | Evidence |
|---|---|---|---|
| A02 Sync Baseline, recurring delta / watermark poll, Backfill, ID-set reconciliation | TARGETED | PASS (local macOS, `go test -race ./...`) | `TestTARGETEDCOMRecurringSyncMoveAndReconcile`, `TestTARGETEDCOMBackfillAgeingCacheAndUnavailability`, `TestTARGETEDGraphDeltaAtomicityMoveAndReconcile` |
| A03 replay, dedup, atomic checkpoints, edge cases | TARGETED | PASS (local) | see A03 table |
| A05 failures, backoff, rebaseline, independent processing | TARGETED | PASS (local) | see A05 table |
| Cross-platform CI (Windows, Linux `-race`, macOS `-race`, container smoke, UI) | TARGETED | PASS | PR #23 run [48767792241](https://github.com/cyljacky02/fumeki/actions/runs/48767792241) at `7ff6ceb`: all 5 jobs pass; Windows runs the real COM script under `powershell.exe` 5.1 |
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
| `503` without a header: capped jittered backoff, then recovery | `TestTARGETEDGraphFaultsRebaselineOfflineAndCoverage` | first backoff within (0, 2 s]; completes after the clock advances |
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
| 1 | Move one test-irrelevant email between two selected folders in Outlook | one Mailbox Item; Mail detail shows the new folder and "Removed from" the old one; record whether EntryID changed |
| 2 | Mark an email read during a poll | no new evidence job; nothing skipped |
| 3 | Switch Outlook to Work Offline and back | `outlook_cache_unsynced` gap opens, then resolves after reconnect and reconciliation; record `ExchangeConnectionMode` values |
| 4 | Download one small (<4 KB) and one larger (~1 MB) attachment | bytes match; the small one uses `PropertyAccessor`, the larger one `SaveAsFile` into `attachment-scratch`, which is empty afterwards |
| 5 | Leave MailOps running ≥ 30 min; send yourself a mail | new mail appears automatically within one poll interval |
| 6 | Reconcile now | `matched` = folder count in the window, `missing=0`, `unresolved=0` |
| 7 | Backfill an older week | older mail appears; the checkpoint is unchanged in Health |
| 8 | Close Outlook for one poll, then reopen it | round `retry_wait`, then `complete` without restarting MailOps |
| 9 | Restart MailOps | checkpoints and gaps persist; the next poll is incremental |
| 10 | Time the first Sync Baseline of the largest selected folder | completes without 45-second COM timeouts; record item count and duration |

## Decisions and known limits (this branch)

- **Body-only edits.** The business fingerprint covers business metadata, not the body. Graph change keys and COM modification times also move on read/unread, so a body-only edit with unchanged metadata does not produce a new Evidence revision.
- **Event time for window state.** Window state uses the later of received and sent time for every folder, because opaque folder IDs cannot identify Sent Items. Backfill ranges count as inside the window.
- **Re-authentication.** After a `401`, automatic polling stays paused until the operator signs in again and presses **Sync now** (or calls `POST /intake`). It does not resume by itself.
- **Abandoned rounds.** A round whose job reaches `needs_attention` (for example after retries are exhausted) is settled as `blocked`/`worker_gave_up` on the next scheduler tick or manual sync. Polling therefore never stalls behind a dead round.
- **Scheduled reconciliation cadence.** The cadence counts only scheduled full reconciliations. Targeted or manual reconciliations do not postpone it.
- **Script check on Windows PowerShell 5.1.** `TestTARGETEDRealCOMScriptAgainstMockObjectModel` runs the real script against `testdata/mockcom.ps1`. CI runs it with `powershell.exe` 5.1 on `windows-latest` and with `pwsh` 7 on Linux and macOS. It found and fixed a culture-dependent date-parsing bug.

LIVE (Graph Delta) stays **BLOCKED** until IT approves a delegated `Mail.Read` client. Items that need tenant verification:

- `$select` on attachment listings excludes `contentBytes`.
- Delta accepts `internetMessageHeaders` in `$select`.
- `Prefer: odata.maxpagesize` on delta.
