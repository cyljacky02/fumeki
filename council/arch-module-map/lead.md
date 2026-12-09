# Lead position (before reading panel reports) — candidates 7, 9

## C7 Versioned Config — worth exploring; decide by M3 (registry) / M4 (SLA) / M5 (rules). Confidence: low-medium.
- 7.1, 7.2, 7.3 hold (I believe). 7.4 is the risk: SLA policy versions bind to cases at creation and migrate only by authorized migration; rule sets switch atomically and apply to new decisions only; registry versions affect candidates. Shared lifecycle (draft/approve/effective/rollback + immutable versions + audit) is plausible; preview semantics differ (impact preview vs replay). Could be a small shared library rather than a module.
- YAGNI alternative: Registry versioning = append-only rows with effective_from; don't build approval for Registry in MVP.

## C9 10→6 — speculative; it's the consequence of C1/C5/C7. Confidence: low-medium.
- 9.2 weakest: scope also gates evidence body reads, exports, replay views — so scope is called from read paths everywhere; a pure function is still right but needs to be at the read-model seam too, not only the Ledger.
- 9.3 holds; a read-model/query module is missing in §4.
- 9.4: SQLite single connection writer; each module owning its tx is fine if cross-module atomic writes (page commit, case op + job enqueue) are inside one module. Case op + SLA recompute job enqueue crosses Ledger→Jobs — needs jobs table writable within the Ledger tx (a small shared enqueue function taking the tx).
