# Single case commit path with per-aspect staleness and human authority

Every change to a Mail Case uses one command path inside the Case module, whether it comes from a human, AI/EDE or a provisional judgement. The path runs in one `BEGIN IMMEDIATE` SQLite transaction, which:

- checks data-access scope;
- checks per-aspect staleness against the proposal's Decision Basis;
- checks per-aspect authority, so that AI or rules never overwrite a confirmed human fact;
- checks case invariants and the idempotency key;
- writes one operation row, the N case events and the current-state projection.

A version check alone was shown to let a fresh AI result overwrite a confirmed human value. A case-level version also falsely rejected unrelated work. Per-aspect `source` and `confirmed` therefore exist on every case fact.

The Go Policy Gate is split into three parts:

- proposal well-formedness, in Decision;
- automation eligibility, a pure function producing Auto/Review/Deferred, including no-case outcomes;
- case admissibility, checked at commit.

## Consequences

- From M1, case history captures event time, recorded-at and a monotonic commit sequence. Report cutoffs use the sequence, not wall-clock time.
- Case operation rows are the audit record for case changes. Non-case audit (denials, sensitive reads, approvals) lives in a separate append-only audit log, because one merge is one operation with two case events, and many audited operations touch no case.

## Considered Options

- **Keep the check spread across Jobs, Decision, Case and Governance** (spec §4 as written). Rejected: four places must agree on the version list.
- **Case event = audit row.** Rejected for the reasons above.

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-write-path/).
