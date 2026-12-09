# Decision — write path, Decision Basis, Shadow (candidates 1, 2, 8)

Panel: `gpt-6.2-sol.md`, `claude-fable-5-2.md`. Lead: `lead.md` (written before reading).

## Decided (with evidence)

### C1 Case Ledger → adopt-modified: deepen §4's Case module into the single commit path; no new module

- **One command envelope:**
  - Contents: actor/source, idempotency key, basis refs, reason, evidence refs.
  - In one `BEGIN IMMEDIATE` transaction it checks scope, per-aspect staleness, authority and invariants.
  - It writes one operation row, N case events and the current-state projection.
  - Both panels converge on this. GPT `probe.py ledger` returned stale, human-confirmed, duplicate, rolled back and denied as expected. Fable X1 also hit the UNIQUE constraint on a second primary and the append-only trigger.
- **Staleness is not authority, so both rules are needed.**
  - A fresh AI result computed on current versions passed a case-version check and overwrote a confirmed human value (fable X1-A). A case-level version also falsely rejected an unrelated AI link.
  - Decision:
    - Every case fact carries `source` (human/ai/rule) and `confirmed`.
    - Staleness is checked per aspect (assignment, system, link set, lifecycle…).
    - AI or rules never overwrite a confirmed human fact.
  - GPT reached the same rule independently ("Protect confirmed fields even from a freshly computed AI result"). Doc basis: 13:25, 05 Q72, 14 Q35, 12 Q58.
- **Auto link/create also checks the candidate-set predicate, not just selected-case revisions.** GPT probe: matching revisions missed a newly eligible case.
- **The Policy Gate splits three ways:**
  - (a) Proposal well-formedness, in Decision.
  - (b) Automation eligibility: a pure function producing Auto/Review/Deferred, including no-case exclusions. Decision calls it at decision time; the commit re-calls it for case effects.
  - (c) Case admissibility, at commit.
  - My lead's two-way split is refuted by both panels: (b) produces outcomes that never touch a case (Q58 no-case rules, Deferred).
- **Audit:**
  - The case operation row *is* the audit record for case changes.
  - Non-case audit lives in the `audit` kernel: denials, sensitive reads, policy approvals, AI/EDE decisions without a case.
  - "Case event = audit row" is refuted: a merge is one operation with two events (fable X1-C), and 4 of 18 audit-worthy operations had zero case events. This is consistent with `arch-module-map/decision.md`.
- **Time capture:**
  - From M1, record event time, recorded-at and a **monotonic commit sequence**. Report cutoff uses the sequence, not a wall clock, because laptops sleep and restore (GLOSSARY:103).
  - Bitemporal case history is necessary but not sufficient. Coverage-as-known, policy/calendar version and evaluator version are also report inputs (fable X1b: without coverage, the 14:00 report says BREACHED, violating Spec:81). These come from `arch-time-coverage/decision.md`: append-only `sync_round`/`scope_version` and the obligation-transition log.
- **What must be fixed before M1 is the capture of facts that cannot be backfilled; the full module behaviour completes in M3.** Fable X1-D: a NOT NULL `recorded_at` cannot be added later without inventing data. Both panels agree.
- **Idempotency keys are rooted in a basis persisted before the Codex call, never derived from AI output.** A re-run may split issues differently (fable hidden problem 2; A03).
- **A human approving an old Review proposal gets a diff/warning, not a hard stale-reject.** Commit semantics depend on actor kind. Reversible default (fable hidden problem 3).
- **The proposal and disposition store has an owner: a Decision recorder.**
  - It persists the basis, provider runs, proposals, Auto/Review/Deferred dispositions and no-case exclusions.
  - It applies the same pure authority/staleness rules as the Case commit, and human review actions on dispositions use the same command envelope.
  - Both panels flagged this gap (fable hidden problem 1; GPT "no-case exclusion … needs its own current-state eligibility check").

### C2 Decision Basis → adopt-modified

- **M1: persist a basis row *before* the Codex call.**
  - The row holds references to immutable evidence revisions; registry, ruleset, prompt and schema versions; the ledger commit sequence; and the rendered candidate view.
  - It stores references, not body copies (T02 Q66).
  - It is written even for no-case outcomes.
- **Provider runs are their own append-only rows: N per basis, keyed by provider-config hash plus purpose (live/replay/baseline).** AI output is not a column on the decision (fable).
- **The sampled double-call fix (my original report's option (a)) is rejected.**
  - Both panels: it changes T07 Q80 behaviour ("規則能回答的欄位不重複呼叫模型"), and sampling does not cover a candidate that narrows an active rule (fable X2: 2 of 5 not evaluable).
  - Instead, at M5, replay fetches missing (basis, config) pairs once, stores them, and then replays deterministically. Inference, not a doc fact: in MVP, Shadow rules do not skip the model, so full AI output exists for every MVP decision anyway.
- **Replay distinguishes "not evaluable" from "no match".** A rule using a newer field errors or fails to match on old bases (fable X2, cel-go v0.33.4). Spec §5: unknown is not a negative.
- **2.4 is refuted: holdout isolation is not enforced at the Decide interface.**
  - Enforce it in three places:
    - Evaluation's dataset interface (`Examples(purpose)`);
    - a Codex request-assembly guard that refuses generation tasks containing holdout-tagged IDs;
    - group re-validation at dataset freeze using current case/thread links, because a later human merge can bridge development and holdout groups (GPT probe observed the collision).
  - Both panels agree.
- **Ownership:** Evaluation orchestrates replay, Decision executes, Jobs runs it. One `Decide` is shared across live, live-shadow and replay from M5.
- **Settling test at M1:** kill the process between the Codex return and the commit, then restart. Expect 1 Codex call and 1 case (fable).

### C8 single effect mode → rejected as framed; adopt three smaller pieces

- **Egress guard (M1):**
  - a read-only Graph transport that allows only GET to the Graph host, and blocks `sendMail`, PATCH, DELETE, `$batch` and other hosts (fable X3 ran this);
  - a granted-scope check at onboarding.

  This makes A10's "no external Shadow effects" testable with no effect adapter.
- **No simulated case mutations (M1 schema):**
  - Unqualified automatic outcomes are recorded as dispositions (would-auto, qualified=false) and routed to review.
  - What is applied locally is a provisional fact (`source=ai|rule, confirmed=0`), the same columns as C1's authority rule.
  - GPT probe: a simulated tag on a shared live row corrupted the live owner count. Both panels reject in-place simulation flags.
- **Shadow rule sets and replay write only to isolated result records** (separate tables or namespaces); they never touch the live projection. Spec A07 "no current case mutation on replay".
- **Restore startup state (M6):**
  - `normal` / `restored-pending-validation`, enforced by job-runner admission and `PRAGMA query_only`, then identity revalidation and reconciliation before resuming.
  - Reserve an instance/epoch row in M1.
  - Evidence: GPT online backup plus `SQLITE_READONLY`; fable X3b showed queued jobs inside the snapshot.
- **No outbox** (8.3 holds trivially; only T10:25/34, superseded).
- **8.1 is downgraded from contradiction to ambiguity:** GLOSSARY "正式案件" is consistent if 正式 means Production (both panels). The wording clarification goes to the owner (E5).

## Escalated (needs owner)

**E4. Does MVP apply unique, header-validated reply links automatically (provisionally)?**
- Conflict: R05 says "only uniquely supported eligible links auto-qualify", while Spec §5:92 says to keep unqualified decisions in human review/Shadow.
- Consequence: if every reply link waits for review, SLA tracking stalls on review burden; if applied, an unreviewed link drives reply tracking.
- Options:
  - (a) Apply provisionally (`source=rule, confirmed=0`) only for validated reply headers/references with a unique match; show them in the review queue; human confirm/undo.
  - (b) Record as would-auto only and wait for a human.
- Positions: fable raised it as undecided; GPT did not address it.
- **Recommended default: (a).** It is reversible, keeps human authority, and only uses the strongest correlation evidence (T05 Q72 hierarchy).

**E5. GLOSSARY wording for Shadow.**
- Today "影子模式" covers four senses:
  - deployment-stage rehearsal;
  - rule-set state;
  - unqualified automation (would-auto);
  - a restored copy, which the docs never call Shadow.
- Recommended: clarify that 正式 means Production/formal external effects, and add separate terms for "Shadow rule set" and "would-auto disposition".
- This edits approved vocabulary, so it needs owner sign-off.

## Dissent and unknowns

- GPT keeps a separate Governance-owned authorization/audit implementation behind Case's commit interface; fable puts the operation row in Case plus a small shared audit append. This is compatible with the module-map decision (`access` + `audit` kernels).
- Fable warns of a god-module risk: keep eligibility and scope as pure functions and as-of reads in `insights`, not in Case.
- Unverified:
  - Go SQLite driver behaviour for `BEGIN IMMEDIATE`, partial unique indexes and `query_only` (tested via Python only);
  - as-of query cost at real volume;
  - audit retention vs. SLA history (Q52 "不承諾無限期保留").
- Fable incidental: the CEL module path is `cel.dev/cel-go`; `github.com/google/cel-go@latest` fails.

## Experiments run

- GPT: `probe.py ledger|basis|shadow`, covering:
  - stale/authority/duplicate/denial;
  - SQLITE_BUSY_SNAPSHOT;
  - cutoff vs corrected edition;
  - registry divergence and AI-only ambiguity;
  - holdout group bridge;
  - simulated flag corrupting live counts;
  - read-only restore.
- Fable:
  - `x1_ledger.py` (version policies × authority, merge cardinality, audit superset);
  - `x1b_bitemporal.py` (cutoff/coverage/evaluator-version);
  - X1-D (NOT NULL migration);
  - `x2cel/main.go` (frozen feature set, arm evaluability);
  - `x3guard/main.go` (egress guard);
  - `x3_restore.py`.
- Lead: SQLITE_BUSY_SNAPSHOT reproduced independently (see `arch-module-map/decision.md`); both panels independently found the authority-vs-staleness gap with different probes.
