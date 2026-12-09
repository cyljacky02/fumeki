# Persist the Decision Basis before calling the provider; provider runs are separate rows

Before any Codex call, a Decision Basis row is persisted. It holds references (not copies) to:

- immutable evidence revisions;
- the rendered candidate view;
- registry, ruleset, prompt and schema versions;
- the ledger commit sequence.

Provider outputs are stored as their own append-only rows, N per basis, keyed by provider-config hash and purpose. Idempotency keys are rooted in the basis, never in AI output, because a re-run may split issues differently.

Replay against stored bases is how deterministic rule comparison works: missing (basis, config) pairs are fetched once and then stored. Replay reports "not evaluable" separately from "no match".

## Considered Options

- **Sample extra AI-only calls on live decisions.** Rejected: it violates "rule-answered fields are not re-sent to the model" (T07 Q80), and it cannot cover a candidate that narrows an active rule.
- **Reconstruct inputs with as-of queries.** Rejected: every input would have to be bitemporal forever.
- **Enforce holdout isolation at the Decide interface.** Rejected: it is enforced instead at Evaluation's dataset interface, at Codex request assembly, and by group re-validation at dataset freeze.

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-write-path/).
