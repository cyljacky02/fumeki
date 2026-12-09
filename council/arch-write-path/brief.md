# Council brief: write path, decision input, Shadow (candidates 1, 2, 8)

Read `/Users/bread/orca/fumeki/council/_common.md` first.

## Decisions to evaluate
Each candidate below is a proposed re-cut of IMPLEMENTATION-SPEC §4. Treat every numbered claim as a hypothesis to falsify.

### Candidate 1 — "Case Ledger": single write path + bitemporal case event log
Proposal: every business change to Mail Cases (from human UI actions, AI/EDE proposals, Shadow) goes through one module that, in one SQLite transaction, checks data-access scope, checks that the versions the proposal was computed on are still current (reject stale), enforces case invariants (no auto close/reopen/merge, one primary assignee, …), applies an idempotency key, and appends a case event that doubles as the audit record, stamped with both event time and known/recorded time. SLA, Dashboard and Evaluation read case history "as of" a time from it. Decision produces proposals only; it never commits. Governance's audit-writing and the "Go Policy Gate" invariant checks move into it.
Claims:
1.1 The rule "stale AI results cannot overwrite current confirmed human decisions" is currently spread across ≥3 planned modules (Jobs/storage, Decision/Policy Gate, Case, Governance) and the docs disagree on which versions the stale check covers (Spec §4 vs tickets/07 Q80 vs tickets/12 Q58).
1.2 Case Event, Audit Record, AI Prediction and Classification Record are overlapping logs; Case Event and Audit Record can be the same row without losing any requirement in R07/R11/R12 or tickets/16 Q49/Q52.
1.3 A bitemporal (event time + known time) event log is sufficient to satisfy "report cutoff + explicit corrections, not silent rewrite" (tickets/16 Q49) and "preserve original deadlines/breaches" vs "human corrections are authoritative" together.
1.4 Policy Gate placement: Decision should validate only proposal well-formedness (IDs, enums, evidence refs); "may this be applied to the current case" belongs in the Case Ledger. This resolves the Spec §4 vs tickets/07 Q78 ambiguity.
1.5 This must be decided before the M1 SQLite schema because it fixes the shape of case, audit, label and SLA data.

### Candidate 2 — Decision as a side-effect-free function over a frozen "Decision Basis"
Proposal: each decision freezes its full input (evidence revision IDs, candidate open cases/links, registry version, ruleset version, policy version) as a stored Decision Basis attached to the Classification Record; Decision outputs a Proposal and writes nothing. Live, Shadow and Evaluation's three-way replay (AI-only / current rules / candidate rules, tickets/12 Q59) all call the same function with a different ruleset/provider mode.
Claims:
2.1 Without a frozen basis, Evaluation's decision-time replay must reconstruct past Case and Registry state, leaking across seams.
2.2 Replay ownership is currently ambiguous (Spec §4 "Evaluation owns independent replay" vs tickets/14 lifecycle "replay/shadow" and tickets/07 Q80 "evaluation/規則 replay 工作").
2.3 Because rules-first skips model calls for rule-answered fields (tickets/07 Q80), an AI-only baseline has no stored AI output for those fields; replaying it requires new non-deterministic Codex calls, conflicting with §5 REPLAY "deterministic behavior". Storing full AI output on a sampled fraction of decisions is the better fix and needs a schema slot in M1.
2.4 Holdout isolation ("never reveal holdout for rule generation", §6) is best enforced at this same seam.

### Candidate 8 — Shadow as a single "effect mode" decided at write time
Proposal: since MVP has no external effects at all (no Mail.Send, no Outlook write, no Aigile), Shadow in MVP only means (a) a rule-set version in shadow vs active state and (b) unqualified automatic decisions marked "simulated". Decide real/simulated once, at Case Ledger write time; add a runtime mode (normal / restored-readonly for backup restore, tickets/07 Q83). Delete the outbox / external-effect seam (tickets/10 Round 4) as it has zero adapters.
Claims:
8.1 GLOSSARY "影子模式 … 不對正式案件…生效" contradicts Spec §1 / tickets/02 Live-first revision / tickets/12 Q58 ("Shadow only simulates external operational effects").
8.2 A Shadow flag threaded through Decision, Case, SLA reminders, rule lifecycle, Dashboard and restore would be a shallow cross-cutting concern; deciding it in one place loses no requirement in R12, A07, A10, tickets/16 Q54, tickets/07 Q85.
8.3 The outbox / external-effect seam has zero MVP adapters and should not be built.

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
