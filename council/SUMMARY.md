# Architecture council summary (2026-12-09)

Nine candidates from the architecture review were tested by four councils. Each council had two independent panelists (gpt-6.2-sol and claude-fable-5-2) who read the primary docs and ran throwaway prototypes. Per-group details are in `arch-*/decision.md`.

## Verdict per candidate

| # | Candidate | Verdict | What changed |
|---|---|---|---|
| 1 | Case Ledger | **Adopt-modified** | This deepens §4's Case module and is not a new module. An authority rule (source and confirmed per aspect) is needed on top of the staleness check. Case events ≠ audit rows; non-case audit goes to a separate kernel. The Policy Gate splits three ways. |
| 2 | Decision Basis | **Adopt-modified** | Persist the basis *before* the Codex call, and store provider runs as separate rows. The sampled double-call is rejected. Holdout isolation is enforced at the dataset interface and request assembly, not at Decide. |
| 3 | SLA pure evaluator | **Adopt-modified** | Each case is evaluated on its own timeline (merging histories as a union erases breaches). An append-only obligation-transition log is persisted. Reminders sit inside `sla`. |
| 4 | Observation coverage | **Adopt-modified** | `SyncCoverage(..., knownAt)` is owned by MailSync. It is necessary but not sufficient to decide a breach; whether a breach can be decided is worked out where the timeline is built. |
| 5 | MailSync + Evidence, transport seam | **Adopt-modified** | Use the transport seam plus a token-source seam on plain net/http, because kiota's retry swallows 429. Evidence is NOT merged. Layer cut: MailSync owns the Mailbox Item, Evidence owns the Logical Email. |
| 6 | Codex Runner | **Adopt-modified** | Typed task functions sit over one private runner. The fault seam is a stub executable, not a Go adapter. The output schema carries a per-request enum of IDs. |
| 7 | Versioned Config | **Rejected** | Only version-reference columns, append-only Registry revisions and a Version Manifest. Lifecycles stay with their own domains. |
| 8 | Shadow effect mode | **Rejected as framed** | Three pieces replace it: an egress guard (M1), provisional facts plus would-auto dispositions instead of simulated mutations, and a restore startup state (M6). |
| 9 | 10 → 6 modules | **Adopt-modified** | About 12 packages: 7 verticals, 4 small kernels (`store`, `jobs`, `access`, `audit`) and an edge layer. Registry stays. Transaction boundaries belong to modules; the mechanism belongs to `store`. |

## M1 capture checklist (facts that cannot be backfilled)

- **Time and ordering:** a monotonic commit sequence; event time and recorded-at on case events and email–case links.
- **Who changed what:** actor/source, before/after, reason and evidence refs on each operation row; `source` and `confirmed` on every case fact.
- **Decision inputs and outputs:** a Decision Basis row persisted before the Codex call; provider-run rows (raw output, config hash, CLI version, purpose).
- **Versions:** `registry_rev`, `ruleset_ver`, `sla_policy_ver`, `prompt/schema_ver` on decisions and events; append-only Registry revisions; a Version Manifest; an activation generation column.
- **Sync state:** append-only `sync_round` and `scope_version`; a per-folder checkpoint plus a generation counter.
- **Identity and idempotency:**
  - the Mailbox Item PK is tenant + mailbox + case-sensitive immutable ID;
  - folder membership is a separate table;
  - job idempotency keys are rooted in the basis.
- **Replies and audit:** reply role per (email, case) link with a pending state; an append-only `audit` table with triggers.
- **Restore:** an instance/epoch row for restore state.
- **Kernels:**
  - `store`: one writer and `BEGIN IMMEDIATE` (SQLITE_BUSY_SNAPSHOT 517 was reproduced), per-connection pragmas, an OS file lock;
  - egress guard: a read-only Graph transport that stamps `Prefer: IdType="ImmutableId"`.

## Escalated to owner (batched)

| ID | Question | Needed by | Recommended default |
|---|---|---|---|
| E1 | Codex has no supported tool-free mode; an outer seatbelt breaks Codex's own sandbox (nested `sandbox_apply` fails, verified locally) (openai/codex#58662, NOT_PLANNED). Is "isolated runner" satisfied by OS-enforced isolation plus a doctor canary gate, with residual risk accepted? | M1 | Yes: run Codex as a separate OS user with no access to the data dir (or use the deny-root profile), empty per-request workdir, dedicated `CODEX_HOME`, `--ephemeral`, canary check must fail-closed |
| E2 | May the UI say "breached" when private replies are structurally unobservable? | M4 | Use "no observed reply — overdue" until the M1 reply-visibility probe shows most replies are observable |
| E3 | 7 SLA semantics questions: pause vs reminders, reopen anchor, merge obligations, priority change, non-mail progress, resolved-pending-closure, closed-unanswered | M4 | See `arch-time-coverage/decision.md` E3 |
| E4 | Should unique, header-validated reply links apply provisionally in MVP? | M3 (M1 for schema) | Yes, as `source=rule, confirmed=0`, visible in review |
| E5 | GLOSSARY wording for Shadow (four senses) | any | Clarify that 正式 = Production; add the terms "Shadow rule set" and "would-auto disposition" |

## Corrections to the original review

The original review is at `$TMPDIR/architecture-review-20261209-103447.html`. These corrections apply to it:

- **Refuted:**
  - C7 (as a module), C8 (single mode) and C2's sampled double-call;
  - "case event = audit row";
  - "evaluating sync coverage alone decides breach";
  - "union merge in the evaluator";
  - "Evidence merges into MailSync";
  - "pause semantics need owner" (the docs settle it);
  - "correction vs breach needs owner" (Q49 settles it).
- **Overstated:**
  - "no mocked Graph" (Spec §1 says "no *mandatory*");
  - "docs disagree on the version list" (the lists cover two different steps);
  - the GLOSSARY Shadow conflict (an ambiguity, not a contradiction).
- **New, not in the original review:**
  - the authority vs staleness gap;
  - the unowned proposal/disposition store;
  - the Codex isolation limit;
  - kiota's retry hiding 429;
  - SQLITE_BUSY_SNAPSHOT;
  - an evaluator code change rewriting history;
  - the holdout group bridge via a later merge.
