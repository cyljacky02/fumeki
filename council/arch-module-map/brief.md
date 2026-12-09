# Council brief: versioned config and overall module map (candidates 7, 9)

Read `/Users/bread/orca/fumeki/council/_common.md` first.

## Decisions to evaluate
Each candidate is a proposed re-cut of IMPLEMENTATION-SPEC §4. Treat every numbered claim as a hypothesis to falsify. Context: other councils are separately evaluating (a) a single "Case Ledger" write path with a bitemporal case event log that also serves as audit, (b) Decision as a side-effect-free function over a frozen "Decision Basis", (c) SLA as a pure evaluator, (d) MailSync absorbing Evidence. You may assume those as possibilities but judge this group on its own merits, including "keep §4 as is".

### Candidate 7 — one "Versioned Config" module for all approval lifecycles
Proposal: one module provides draft → validate → preview/replay → approve → effective → rollback, with immutable versions, atomic switch and audit, for: SLA Policy, Rule Set, System Registry, mail scope config, and per-operation Automation Qualification. Each artifact type supplies only payload validation and preview.
Claims:
7.1 Spec §5 requires recording registry/rule/policy versions in every acceptance scenario, but no doc designs Registry versioning.
7.2 Automation Qualification (tickets/12 Q61, GLOSSARY 正式自動化資格) has no owning module.
7.3 SLA Policy versioning has two owners (Spec §4 "SLA owns policy" vs R12 / tickets/16 Q53 under Governance).
7.4 The SLA policy lifecycle (tickets/16 Q53) and rule-set lifecycle (tickets/14) are similar enough that one implementation serves both without becoming the "generic abstraction platform" Spec §4 forbids. (Falsify: compare their states, approval rules, preview semantics, effect on existing cases — e.g. existing cases keep their SLA policy version, rules never rewrite past decisions.)

### Candidate 9 — reduce 10 planned modules to ~6 deep ones
Proposal: MailSync(+Evidence), Decision(+EDE execution), Case Ledger(+audit, Policy Gate, scope enforcement), SLA evaluator, Evaluation(replay + qualification), Versioned Config(+Registry); Web as read models + command forwarding; Jobs reduced to a small lease/retry/needs_attention runner, with transactions owned by each deep module; Governance split into audit (→ Case Ledger) and a pure scope-check function.
Claims:
9.1 Under Spec §4, Governance (audit + scope), Registry, and Jobs/storage fail the deletion test — deleting them moves complexity rather than concentrating it.
9.2 Data Access Scope can be a pure check function called by the Case Ledger and read models, rather than a module everyone depends on. (Falsify: scope also governs evidence body/attachment reads, exports, background jobs, replay — tickets/16 Q51, tickets/07 Q81.)
9.3 Dashboard/queues (tickets/16 Q48–Q50) have no home in §4; without a read-model module Web becomes the cross-module join layer.
9.4 Transactions can be owned per deep module without a shared storage module, while still meeting tickets/05 Q73 and tickets/07 Q80 atomicity and the single-instance/DB-lock requirement (R13).

## What a good answer contains (write to the report path you are given)
For EACH candidate above, a section with:
1. **Claim checks** — for each numbered claim: verdict (holds / partly / false / premature), the evidence (file + section/line, or experiment output), and what would make it false.
2. **Recommendation** — adopt / adopt-modified / defer to a later milestone / reject, and *which milestone* it must be decided by (M1 schema? later?).
3. **Alternatives considered** — at least one materially different cut (including "keep spec §4 as is"), with its trade-off in depth/locality/leverage/testability terms.
4. **Cheapest settling experiment** — something runnable in <1 day (ideally <1 hour) that would decide between the options; if you can run it in <15 minutes under /tmp/explore-<slug>/, run it and report the output.
5. **Confidence** (low/med/high) and the single assumption your recommendation depends on most.
Then, across the whole group:
- **Hidden problems** the claims missed (requirements in IMPLEMENTATION-SPEC/tickets that the proposed cut would break or make harder; interactions between candidates).
- **Opportunities** not asked about (≤5), ranked by information value ÷ cost.
- **What I could not check.**
Every finding cites a file you read or a command you ran. Keep it under ~2500 words.
