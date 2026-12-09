# No Shadow effect-mode flag and no simulated case mutations

Shadow is not a mode flag on writes. Instead:

- A read-only Graph egress guard allows only GET to the Graph host, making external effects impossible in MVP.
- Unqualified automatic outcomes are recorded as would-auto dispositions and routed to review. What is applied locally is a provisional judgement (source=ai|rule, unconfirmed).
- Shadow rule sets and replay write only to isolated result records.
- A restored copy starts in `restored-pending-validation` and is enforced at job-runner admission and DB connection.

A probe showed that a "simulated" tag on a shared live row corrupts live counts.

## Considered Options

- **One effect-mode enum decided at case write.** Rejected: it conflates deployment stage, rule-set state, unqualified automation and restore, and misses egress, jobs and shadow rule sets.
- **Outbox / external-effect port.** Not built: MVP has no external effect adapter (T10 outbox was only a suggestion).

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-write-path/).
