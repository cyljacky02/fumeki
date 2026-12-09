# Module map: verticals plus small kernels; no Versioned Config module

The planned §4 modules are re-cut into:

- **Verticals:** `mailsync`, `evidence`, `registry`, `decision` (+ rule execution and rule lifecycle), `cases` (+ commit path, eligibility switch), `sla` (+ policy lifecycle, reminders), `evaluation`, `insights` (case-centric reporting).
- **Small kernels:**
  - `store`: one writer, `BEGIN IMMEDIATE`, per-connection pragmas, migrations, backup, OS file instance lock, restore state;
  - `jobs`: leases, priorities, retry;
  - `access`: pure decision, enforcing wrapper and SQL predicate;
  - `audit`: append-only.
- **Edge:** `web`, the Codex runner.

Modules own their transaction boundaries and may join another module's transaction through `...Tx(tx)` entry points.

## Considered Options

- **One Versioned Config module for all approval lifecycles.** Rejected: SLA policy and rule set lifecycles share only immutable versions, an approval stamp and audit. A generic core met 4 of 15 doc requirements. Instead, each owner stores immutable revisions, all decisions and events carry version-reference columns, and a Version Manifest function reports them.
- **A storage module that owns transactions.** Rejected: a deferred read-then-write in WAL fails with SQLITE_BUSY_SNAPSHOT (517, reproduced), so the mechanism lives in `store` while boundaries live in modules.

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-module-map/).
