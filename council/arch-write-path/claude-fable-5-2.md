# Council report: write path, decision input, Shadow (candidates 1, 2, 8)

Panelist: claude-fable-5-2, independent explorer. 2026-12-09.

Method: read IMPLEMENTATION-SPEC, GLOSSARY, MAP and tickets 02–08, 10–16 in full. Ran five throwaway prototypes under `/tmp/explore-arch-write-path-fable/` (python sqlite3 3.54.1, go 1.27.5, cel-go v0.33.4, codex-cli 0.172.0 `--help`). They are synthetic: they test logic and SQLite/CEL behaviour, not the live system. Citations are `file:line`; `Spec` = IMPLEMENTATION-SPEC.md, bare numbers = `tickets/NN-*.md`.

## Bottom line

| Candidate | Verdict | Decide by |
|---|---|---|
| 1 Case Ledger | Adopt-modified: one commit path yes; "audit = same row" no; add the authority rule it lacks | Capture rules before M1 schema; behaviour M3 |
| 2 Decision Basis | Adopt-modified: basis + provider-run rows yes; sampled double-calls no; holdout enforcement belongs elsewhere | Rows M1; shared replay M5 |
| 8 Effect mode | Reject as framed; adopt three smaller pieces | Egress guard and provisional/confirmed columns M1; restore state M6 |

The biggest gap is one all three candidates share: nobody owns the stored proposals, decision records and review queue (Hidden problem 1).

## Candidate 1 — Case Ledger

### Claim checks

**1.1 Partly.** The spread is real: Spec:57 gives invariants to Case, the Policy Gate to Decision, audit to Governance and transactions to Jobs/storage, and Spec:58 puts the version check in Storage. "The docs disagree" is overstated:
- Spec:58 ("evidence, human and policy versions") and 07:53 Q80 ("證據/案件/政策版本") are the same commit-time list.
- 12:54 Q58 ("current registry and owner, scope, rules/model … version gates") describes a different step, the decision-time Auto/Review/Deferred gate. The docs never say these are two steps.
- Neither commit list names the ruleset version, yet 12:55 Q59 requires "atomic release/disable/rollback": a proposal from a just-disabled rule must fail at commit.

The claim also misses that this is two rules: staleness (the basis changed) and authority: 13:25 "人工修正不可被新 AI 預測靜默覆寫", 05:53 Q72 "不覆寫已確認 link", 14:47 Q35. A fresh AI result computed on current versions passes any version check. X1-A output (abridged; the tuple is the stored value, source, confirmed):

```
policy=case_version             fresh-AI-over-confirmed-human: applied  ('ERP','ai',0)  | AI link after unrelated human edit: rejected_stale
policy=aspect_version           fresh-AI-over-confirmed-human: applied  ('ERP','ai',0)  | AI link after unrelated human edit: applied
policy=aspect_version+authority fresh-AI-over-confirmed-human: rejected_human_authoritative ('CRM','human',1) | ...: applied
```

A case-level version both lets AI overwrite a confirmed human value and falsely rejects an unrelated reply link. The staleness framing would be right only if a version check protected confirmed values.

**1.2 False as worded ("same row"); holds as "same transaction, linked rows".**
- Cardinality: merge, split and one reply serving two cases are one operation with several case events. X1-C: `merge → case_events=2`.
- Audit is a superset: 16:39 Q52 requires audit of "AI/EDE 決策", policy changes and "敏感讀取、匯出與拒絕的高風險操作"; Spec:48 requires "denial and sensitive action audit". X1-C: 4 of 18 audit-worthy operations had zero case events (denied body read, policy approval, two rejected AI commits).
- Classification Records exist with no case (GLOSSARY:27), and 12:29 keeps "Prediction / operation audit / verified label 分離". Moving "Governance's audit-writing" into the ledger leaves non-case audit homeless.

It would hold if audit were required only for committed case mutations.

**1.3 Partly: necessary, not sufficient.** X1b replays the Spec §6 example with a reply sent 12:30, observed 15:05 after a sync gap, then corrected by a human to "ack" on day 2:

```
report cutoff D1 14:00: UNKNOWN (observation gap)
report cutoff D1 16:00: SATISFIED at D1 12:30
report cutoff D2 12:00: BREACHED (due D1 13:00)
after the D2 correction, re-running the D1 16:00 report still gives: SATISFIED at D1 12:30
same D1 14:00 cutoff WITHOUT coverage-as-known-then: BREACHED
same D2 12:00 cutoff, evaluator code changed (v2): SATISFIED
```

What works: two timestamps plus a `supersedes` pointer reproduce an old report after a correction (16:36 Q49 "不靜默改寫"). What is missing:
- The answer depends on rows that are not case events: coverage as known then, SLA policy version, calendar. Without coverage the 14:00 report says BREACHED, violating Spec:81 "no confirmed non-reply/breach without adequate evidence". Known-time must also sit on sync gaps and versioned config.
- Breaches derived on read change when evaluator code changes (last line). "Preserve original deadlines/breaches" (Spec:44) needs deadline and breach facts written as events with policy and evaluator version. That makes SLA a writer, colliding with Candidate 3's "pure evaluator, no storage" unless a job writes on its behalf.
- Report cutoff is "資料可取得時間邊界" (GLOSSARY:103). That should be a monotonic commit sequence, not a laptop wall clock that sleeps and gets restored.

It would be sufficient only if every report input lived in the log and evaluator code never changed. Which view is the default is already settled by Q49 (cutoff view plus a separate corrected version).

**1.4 Partly.** The core is right: with "no long transaction around AI" (Spec R13), any state-dependent check outside the commit transaction is a race. The "ambiguity" is thin: 07:51 Q78 gives Go Policy no home and Spec:57 assigns it to Decision. The split is three-way, not two:
- (a) Well-formedness, in Decision.
- (b) Automation eligibility per operation and scope (Q58 calibration, version gates, data sufficiency; Q57/Q61). This is neither well-formedness nor case state.
- (c) Case admissibility, in the commit.

(b) produces outcomes that never touch a case: auto no-case exclusions (Q58 "validated narrow no-case rules"), Deferred, and Review items. A Case Ledger cannot own those. The two-way split would hold only if every gate outcome were a case change.

**1.5 Partly, overstated.** What must be fixed before M1 is capture, not module structure: facts that cannot be backfilled without inventing data. X1-D: `ALTER ADD recorded_at NOT NULL → Cannot add a NOT NULL column with default value NULL`; a nullable add leaves old rows unknown. Spec:29 (same data model) supports this. Against the claim: 07:52 Q79 defers schema to implementation, migrations are mandatory anyway, M1 holds "a small related window" (Spec:114) re-derivable from Outlook, and merge/split/scope invariants are not exercised until M3 (Spec:116).

### Recommendation

Adopt-modified. Fix the capture rules before the M1 schema; complete the behaviour in M3.
- **Deepen §4's Case module** into the single commit path; no new module. One `Commit(command)` envelope (actor/source, idempotency key, basis refs, reason, evidence refs) checks scope, per-aspect staleness, authority and invariants in one transaction, then writes one operation row, N case events and the current-state projection.
- **Authority as data:** every case fact carries `source` and `confirmed`.
- **Audit:** the operation row is the audit record for case changes. Governance keeps a small shared append for non-case audit.
- **Time:** capture event time, commit sequence and recorded-at from M1; build as-of queries in M4 (A09).
- **Eligibility gate:** a pure function, called inside the commit for case effects and by the decision recorder otherwise.

### Alternatives considered

- **Keep §4.** Four modules must agree on the version list and audit is an obligation at every call site, so A04/A10 need cross-module tests. Cheapest in M1, worst locality by M3.
- **History by triggers.** Cannot be forgotten and adds no interface, but triggers do not know actor, reason or evidence (Q52) and capture no event time. Reject.

### Cheapest settling experiment

Run: `x1_ledger.py`, `x1b_bitemporal.py` (outputs above; also `second active primary → UNIQUE constraint failed`, `UPDATE case_event → append-only`). Next, under an hour: the authority/staleness decision table (source × confirmed × fresh/stale × aspect × actor) as a Go table test, before any schema.

### Confidence

Medium-high. It depends most on authority being per aspect, not per case: confirming one aspect must not freeze AI updates to the others.

## Candidate 2 — Decision Basis

### Claim checks

**2.1 Holds in substance, but is less new than claimed and overlaps Candidate 1.** The docs already require the pieces as provenance: 12:18, 12:32 ("重播只用原始決策時間已可取得的證據與候選集"), 07:55 Q82, Spec:59. What is missing is the content of mutable inputs: candidate cases as shown to the model, and the Registry, which has no versioning design. Evidence revisions are immutable (Spec R03), so reference them rather than copy (02:40 Q66). If Candidate 1 delivers as-of case state, the basis needs only case IDs plus a ledger sequence; do not build both. False if Registry and cases were both immutable-versioned and as-of queryable.

A frozen basis also freezes its feature set. X2:

```
unguarded      b3(schema v1) -> err="eval: no such key: sender_domain"
has()-guarded  b3(schema v1) -> by=none
```

A candidate rule using a newer field errors or silently fails to match on old bases. Replay must report "not evaluable" separately from "no match" (Spec §5: unknown is not a negative).

**2.2 Partly, weak.** Spec:57 assigns replay to Evaluation; 14:24 "replay/shadow" is a lifecycle state and 07:53 lists job kinds. These are not competing owners, only unstated layering (Evaluation orchestrates, Decision executes). The real gap: no doc says the three execution contexts (live-active, live-shadow ruleset per A07, replay) share code. The claim would hold if another module were named as replay owner; none is.

**2.3 Partly; the fix is the wrong size and premature for M1.**
- The "conflict with §5" is a misreading. Spec:68 says replay is "for rule comparison and deterministic behavior", not that provider calls are deterministic; Spec:58 says "External AI may repeat". `codex exec --help | grep -ciE "seed|temperature|determin"` returns 0, so stored output is the only route to repeatability.
- The gap is real only once a rule is operationally active. In MVP, rules reach "approved isolated Shadow activation" (Spec:83, Spec:106). My inference, not stated in the docs: a shadow rule's answer is not operational, so the model still runs and every MVP decision has full AI output.
- Sampling does not fix the general case. X2, with one rule active:

```
AI-only                            evaluable=3 not-evaluable(no stored AI output)=2 of 5
active-hybrid                      evaluable=5 not-evaluable=0 of 5
candidate-hybrid(replaces r-erp)   evaluable=3 not-evaluable=2 of 5
```

A candidate that removes or narrows an active rule needs AI fallback output for every item that rule answered, not a sample.
- A sampled double-call also touches 07:53 Q80 "規則能回答的欄位不重複呼叫模型", which is a behaviour change.

Better: store provider runs as their own append-only rows, N per basis, keyed by provider config hash with a purpose (live, replay, baseline). Replay calls Codex once per missing (basis, config) pair and stores it, so later replays are deterministic. The only M1 requirement is that AI output is not a column on the decision. Sampling would suffice only as an estimate of the AI-only arm, and only if candidates never removed or narrowed a rule.

**2.4 Mostly false.** Evaluating holdout through `Decide` is the legitimate use. The leak paths are elsewhere:
- Example selection for rule generation and tuning (Spec §6, 12:52 Q56).
- Few-shot examples in the live prompt (12:33).
- Per-item holdout results shown to the human or summarised to Codex, followed by iteration.
- Retroactive group leakage when a later human merge or link joins a development group and a holdout group.

Enforce at Evaluation's dataset interface (`Examples(purpose)`) and at Codex request assembly (refuse generation tasks containing holdout-tagged IDs). Re-validate groups at dataset freeze using ledger links. The claim would hold only if `Decide` were the sole consumer of examples; generation and prompt assembly are not `Decide`.

### Recommendation

Adopt-modified. M1: persist a basis row before the Codex call, plus provider-run rows. M5: share one `Decide` across live, shadow and replay.
- The basis holds references to immutable evidence revisions, registry/ruleset/prompt/schema versions, a ledger sequence and the rendered candidate view.
- "Writes nothing" applies to `Decide` only; a recorder must persist the basis, runs and proposals (Hidden problem 1).

### Alternatives considered

- **No basis; reconstruct by as-of queries.** One mechanism, but replay then depends on every input (Registry, prompt) being bitemporal and on reconstruction code never drifting.
- **Store only the exact rendered request.** Faithful for AI replay, useless for rules (CEL needs typed fields), and it duplicates mail bodies against Q66.

### Cheapest settling experiment

Run: `x2cel/main.go` (outputs above; `rule arm deterministic on stored basis: true`). Next, at M1 and about an hour: kill the process between Codex returning and the commit, restart, and count Codex calls and cases. One call and one case means the basis and output were persisted correctly.

### Confidence

Medium. It depends most on MVP rules never becoming operationally active without passing gates, so AI output exists for every MVP decision.

## Candidate 8 — Shadow as one effect mode

### Claim checks

**8.1 Partly: ambiguity, not contradiction.** GLOSSARY:16 "不對正式案件或外部工作流程生效" is consistent if 正式 means official/Production, with the local MVP instance as the "隔離範圍". Spec:16, 02:59 and 12:54 then agree, and Spec:6 gives later decisions precedence anyway. A contradiction would exist only if 正式案件 meant MailOps' own local cases; "演練案件" does invite that reading. The claim missed that "Shadow" carries three senses, plus a fourth thing the candidate folds in:
- Deployment stage: everything local is a rehearsal (07:58 "演練派工與真實回覆證據清楚分開", 10:32).
- Ruleset state (14:24).
- Unqualified automation (Spec:92, 12:57 Q61).
- Restored copy (07:56), which the docs never call Shadow.

**8.2 Partly.** A threaded boolean is shallow, agreed. But "one place = Case Ledger write" would hold only if every Shadow concern were a case write, and most are not:
- External effects are stopped at egress, not at local writes. X3: a read-only Graph transport blocked `POST /me/sendMail`, `PATCH`, `DELETE`, `POST /$batch` and a non-Graph host; one `GET` passed. This makes A10's "external Shadow effects" testable when no effect adapter exists.
- A shadow ruleset's matches are recorded, not applied (Spec:83 "isolated Shadow activation", "no current case mutation on replay"), so they never reach the ledger.
- Restore: a snapshot carries queued sync, analysis and reminder jobs (X3b), none a case write. Enforcement belongs at job-runner admission and the DB connection (`PRAGMA query_only=ON → attempt to write a readonly database`). Nor is it purely read-only: 07:56 Q83 requires revalidation and re-reconciliation before resuming.
- The read side is unavoidable: 16:41 Q54 "清楚標示觀測事件與模擬狀態", 06:26 simulated reminders. A `simulated` flag on case mutations moves the threading to every reader (SLA, Dashboard, queues) and risks Spec:16 "silently promote Shadow decisions".

**8.3 Holds, nearly vacuous.** `grep -i outbox` finds only 10:25 (preliminary, "superseded in part") and 10:34 ("建議而非已確認"), both superseded by 10:43. The Spec has no outbox, so there is nothing to delete. Spec R14's integration need is served by the versioned API over the ledger's commit sequence. False if any MVP requirement emitted an external business write; R08 reminders are local and backups/exports are files.

### Recommendation

Reject the single effect mode. Adopt three pieces:
1. **Egress guard (M1):** a read-only Graph transport plus a granted-scope check at onboarding. About 20 lines and one targeted test.
2. **No simulated case mutations (M1 schema):** unqualified automatic outcomes stay as recorded dispositions (would-auto, qualified=false) and route to review. What is applied locally is a provisional fact (`source=ai|rule, confirmed=0`), the same columns Candidate 1 needs for authority. Deployment-stage Shadow is a constant plus a UI label by event kind (observed vs local operation).
3. **Restore startup state (M6):** normal / restored-pending-validation, enforced by the job runner and the connection. Reserve an instance/epoch row in M1.

### Alternatives considered

- **One effect-mode enum at the ledger (the candidate).** One switch, but it conflates four independent axes and misses egress, jobs and shadow rulesets.
- **Keep §4 silent.** The flag grows ad hoc across six modules; worst locality.

### Cheapest settling experiment

Run: `x3guard/main.go`, `x3_restore.py` (outputs above). Next: list every MVP automatic outcome and mark it "applied provisional" or "recorded only". If none needs "applied but simulated", the flag is unnecessary.

### Confidence

Medium-high. It depends most on MVP having no qualified automatic operations, so the two-week Shadow measurement (Q61) can come from recorded would-auto dispositions.

## Hidden problems

1. **Unowned proposal store and review queue.** Candidate 2 "writes nothing" and Candidate 1 commits case changes. Between them sit the basis, provider runs, proposals that wait days for human review (Spec:43 R07), Auto/Review/Deferred dispositions, no-case exclusions and verified annotations. The human-over-AI rule applies there too (05:56 Q75 "新正文或證據才重評，保留先前決策"), so either the write path covers candidate-email dispositions or the rule lives in two modules again. Stale-reject → re-analysis retry is unowned too.
2. **Idempotency keys cannot derive from AI output.** A re-run may extract two issues instead of one, producing new keys and duplicate cases (A03). The key must root in a basis persisted before the call. If rejected attempts are audited under their key (as my prototype did, following Q52), re-analysis needs a new basis.
3. **A human approving an old Review proposal** should see a diff or warning, not a hard stale-reject. Commit semantics depend on the actor, which no doc states.
4. **Known-time outside the ledger.** Without it on coverage, Registry and policies, as-of reports silently mix "then" and "now" (X1b).
5. **God-module risk.** The candidate ledger holds scope, staleness, invariants, idempotency, audit, as-of, effect mode and policy gate. Keep eligibility and scope as pure functions and as-of reads in a read model.
6. **Auto-link in MVP is undecided.** R05 lets unique replies auto-qualify, while Spec:92 keeps unqualified operations manual or simulated. Whether such links apply provisionally decides whether SLA tracking works without reviewing every reply.

## Opportunities (ranked by information value ÷ cost)

The three "Next" experiments above come first. Beyond them:
1. **M1 capture checklist** (30 min, doc): the facts that cannot be backfilled — commit sequence, event time, actor/source, before/after, basis refs, raw provider output.
2. **Projection-rebuild equality test from M3**: current state rebuilt from events must equal the stored projection, which guarantees the log completeness M4 as-of reports depend on.
3. **Glossary line for Shadow** (owner's wording): separate the senses in 8.1.

Incidental: `go get github.com/google/cel-go@latest` fails ("module declares its path as: cel.dev/cel-go"); the M5 spike should import `cel.dev/cel-go`.

## What I could not check

- Live Graph and Codex behaviour. The Go SQLite driver is unverified (Spec §8); `BEGIN IMMEDIATE`, partial unique indexes, triggers and `query_only` were tested through Python's binding.
- The owner's intent on Hidden problem 6, and whether sampled double-calls are acceptable under Q80.
- As-of query cost at real volume, and how audit retention (Q52 "不承諾無限期保留") interacts with a log SLA history depends on.
- I did not read other panelists' reports or write to `.discovery/ledger.jsonl` (file-scope rule).
