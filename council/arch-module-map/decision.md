# Decision — module map (candidates 7, 9)

Panel: `gpt-6.2-sol.md`, `claude-fable-5-2.md`. Lead: `lead.md` (written before reading).

## Decided (with evidence)

- **C7: do not build a Versioned Config module.**
  - Both panelists agree; my lead rated it "worth exploring" and is overruled.
  - Evidence: GPT config probe, a revision pointer alone matched 0/5 ticket-derived cases. Fable's 114-line generic core met 4 of 15 doc requirements; the other 11 would need about 8 mode flags, which is the "generic abstraction platform" Spec §4 forbids. The fable comparison table shows rule sets and SLA policies differ in states, preview, effect and rollback (T14 vs T16 Q53).
- **M1 schema: version references, not a lifecycle module.**
  - Every owner stores immutable revision rows.
  - Every decision and classification record and every case event carries nullable `registry_rev`, `ruleset_ver`, `sla_policy_ver` and `prompt/schema_ver`.
  - Registry gets append-only revisions in M1, because A01 needs an owner candidate and a registry version.
  - Evidence: both reports.
- **Lifecycles stay with their domains.**
  - SLA owns its policy lifecycle in M4, including authorized per-case migration as an audited case operation.
  - Decision/EDE owns the rule lifecycle in M5.
  - Mail scope history lives in MailSync, and a scope change requires a new baseline.
  - Evaluation owns qualification evidence. An `automationMode(operation, scope)` switch, default manual, sits beside the Policy Gate.
  - Evidence: T16 Q53, T14 Q35, T05 Q70, T12 Q58/Q60/Q61.
- **Version Manifest (fable opportunity 1): adopt for M1.** One function returns build, schema, prompt, registry, ruleset and policy versions. It serves Spec §5 evidence records, backup manifests and Health.
- **C9 count target: dropped.** Adopt "verticals + small kernels"; the honest count is about 12 packages, not 6. Registry stays a module, because deleting it pushes as-of candidate lookup into about 5 callers. Claim 9.1 was false for Registry and Jobs.
- **Audit is a superset of case events.**
  - Keep a separate append-only `audit` log. The case-changing command appends to it inside its own transaction.
  - Sensitive reads, exports, config approvals and denials append outside any case transaction, and denials are persisted even when the command rolls back.
  - Evidence: T16 Q52, Spec R12; GPT hidden problem 1; fable A5 trigger probe.
- **Scope = `access` kernel.** It has three forms:
  - a pure decision (A10 table tests);
  - an enforcing wrapper that audits;
  - a SQL predicate for counts, so filtering after counting doesn't leak totals.

  Call sites: Ledger commands, body/attachment reads, export, approvals, audit viewing, evaluation drilldown and restore. Every exported module entry point takes an `Actor` from M1.
  - Evidence: T16 Q51/Q52, T07 Q81; both reports.
- **Storage = `store` kernel; modules own transaction boundaries.**
  - The kernel provides:
    - one writer handle;
    - `WithWriteTx` using `BEGIN IMMEDIATE`;
    - per-connection pragmas (`foreign_keys` silently fails on other pool connections, fable A2);
    - migrations and backup;
    - an OS file lock as the instance lock;
    - restored-readonly mode.
  - A transaction-participation rule lets one module call another inside its transaction, e.g. `jobs.EnqueueTx(tx)`, `X.CurrentVersion(tx)`.
  - Evidence:
    - Fable A1: a deferred read-then-write fails with SQLITE_BUSY_SNAPSHOT (517). **I reproduced this independently** with Python sqlite3 (`database is locked 517`; BEGIN IMMEDIATE sees the fresh value).
    - GPT SQLite probe: an idle connection allowed a second writer, while a process file lock denied it.
    - GPT crash probe: one transaction gave (0,0,1) versus (1,1,1) with independent commits.
- **Activation generation counter, not payload ID, for stale checks (GPT hidden problem 3).** A rollback can restore an old ruleset ID (ABA). Adopt in M5; reserve the column in M1.
- **Reporting: an `insights` module (case-centric) at M4.** Health queues stay with MailSync/Jobs, and evaluation views stay with Evaluation. Web composes pages but adds no semantics. A09 is its test surface. Evidence: T16 Q48–Q50; both reports, 9.3 holds.

## Escalated (needs owner)

- None in this group. All items are reversible technical choices inside the approved scope.

## Dissent and unknowns

- GPT would keep Evidence and Governance as separately named interfaces. Fable splits Governance into `access` + `audit` kernels. These are compatible; the naming is decided in favour of the fable split.
- The scope of unlinked or excluded mail is undefined (GLOSSARY:107 vs Spec R01). It is harmless with one operator. The `access` descriptor must not assume a case exists.
- The modernc vs mattn driver choice is unverified; the SQLite semantics hold per sqlite.org.

## Experiments run

- GPT: `config_probe.py`, `sqlite_probe.py`, `query_probe.py` (in-memory SQLite 3.54.1).
- Fable: `vconfig` go test (pass=4, skip=11 — the 11 are encoded readings, not executed evidence); `sqlitex/main.go` A1–A6 on modernc v1.64.0.
- Lead: independent reproduction of SQLITE_BUSY_SNAPSHOT 517 (python sqlite3, WAL, deferred read → foreign commit → write).
