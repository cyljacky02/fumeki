# Arch council — module map (candidates 7, 9) — panelist report (claude-fable-5-2)

Scratch work: `/tmp/explore-arch-module-map-fable/` (`sqlitex/main.go`, `vconfig/core.go`, `vconfig/req_test.go`). Docs read in full: IMPLEMENTATION-SPEC, GLOSSARY, MAP, tickets 02–08, 10–16, the four council briefs. "Spec:N" = `IMPLEMENTATION-SPEC.md` line N; "T16:40" = `tickets/16-…md` line 40.

**Bottom line.** Candidate 7: reject as a module, keep one small piece (a version-reference convention and a Version Manifest) for M1. Candidate 9: adopt-modified. The read-model module and the small Jobs runner are right; "audit into Case Ledger", "scope as a pure function" and "no shared storage" are each half wrong; "10 to 6" is an accounting artifact (honest count is about 12 packages).

---

## Candidate 7 — one "Versioned Config" module

### 1. Claim checks

**7.1 — holds, but it implies less than the proposal assumes.**
- Spec:70 requires "build/runtime/schema/rule/policy/registry versions" in every scenario record.
- Registry version is referenced at T12:18 ("prompt/registry 版本"), T12:54 ("current registry and owner") and T12:56. No doc defines it: T04:33 (Q20) says only "由 UI 管理", and T07:52 lists "Registry" as a data group (grep for `registry` with version/版本/revision returned only these lines).
- No doc requires draft/preview/approval for Registry edits. The requirement is a revision id plus as-of read, not a lifecycle.
- The same Spec:70 sentence also wants build/runtime/schema versions, which no config-lifecycle module would hold. What §5 needs is a manifest of current versions.
- False if: a doc specified Registry approval states. None does.

**7.2 — holds (no owner), premature as a lifecycle artifact.**
- GLOSSARY:155 defines it; T12:57 (Q61) requires "human approval of one operation/system scope at a time" and "revert to manual/Shadow on regression"; T12:56 (Q60) adds "affected automation freeze/fallback". Spec:57 names no owner.
- It is two things. Qualification evidence is derived (Evaluation's gate report against Q57). The activation switch per (operation, scope) is what the Policy Gate reads (T12:54).
- Spec §2 puts production qualification outside this delivery. MVP needs only "gate status recorded per scope/action" and "manual fallback for unqualified operations" (Spec:92, A08), i.e. a default-manual lookup.
- A freeze must be immediate, so it cannot go through draft, validate and preview.

**7.3 — partly.**
- Spec:57 names one owner: "SLA owns policy/time/clock calculations"; Governance owns only "role/scope and append-only audit".
- R12 (Spec:48) groups "Policy draft/preview/approval/effective version" with governance, but Spec:33 says module names are working suggestions. This is a requirement-grouping ambiguity, not two module owners.
- The genuinely unowned piece is the "authorized migration" of existing cases (T16:40). That is a per-case audited event preserving original deadlines, so it is a Case/Ledger operation, not a config operation.

**7.4 — false for everything that carries behaviour; true only for bookkeeping.**

| Aspect | Rule Set (T14:24, Q35 T14:47, T12:55, Spec §6) | SLA Policy (T16:40, T06:24, Spec §6) |
|---|---|---|
| States | draft → validated → replay/shadow → approved → active → superseded/disabled | draft → preview impact → approve → effective time |
| Granularity | two levels: immutable rule version and active ruleset version | one policy document |
| Author | Codex candidate from development samples | human |
| Preview | async three-way replay on a frozen dataset, holdout isolation | simulation over existing cases |
| Approval | comparative quality gate; "approved for isolated Shadow" differs from operational release | human approval |
| Effect | instant atomic switch; each decision records its version | scheduled effective time; cases pinned to their version |
| Undo | pointer rollback or disable | none stated (grep 回滾/rollback/回退 in T16 and T06: zero hits); undo is a new version plus optional per-case migration |
| Concurrent versions | active plus shadow | every version still pinned by an open case |

Shared: immutable version rows, an approval stamp (actor, reason, time), an audit entry.

### 4. Experiment (run, about 10 min)
`vconfig/core.go` is a 114-line generic core exactly as proposed (the artifact supplies only `Validate` and `Preview`). `req_test.go` holds 15 doc-stated requirements. `go test -v`: **pass=4, skip=11**.
- The 4 that pass: immutability/approval/audit, invalid payload blocked, rule switch and rollback, SLA pin by id.
- The 11 skipped were not executed. Each is my reading of a cited doc line, encoded as a test I could not write against the proposed interface. This is a consistency check on that reading, not independent evidence.
- Knobs they would need: effective-at resolver; case-aware preview; a second "shadow" pointer; rule/ruleset composition; a fast disable path; an approval-evidence hook with two approval kinds; async preview jobs; pointers keyed by (operation, scope); skip-states for Registry; async activation for mail scope (T05:51: "變更觀測範圍需新 baseline").
- About eight mode flags on one interface is the "generic abstraction platform" Spec:57 forbids. Without them the module is shallow: its interface is roughly its 114 lines.

### 2. Recommendation — reject the module; adopt a convention; revisit at M5
- **M1 (schema):** each owner stores immutable revision rows. Every classification/decision record and case event carries `registry_rev`, `ruleset_ver`, `sla_policy_ver`, `prompt/schema_ver` columns (nullable until the owner exists). Registry gets append-only revisions now, because A01 is M1's exit and needs an owner candidate and a registry version (Spec:77, Spec:114).
- **M1:** a `versions.Manifest()` function. See Opportunity 1.
- **M3:** Policy Gate reads `automationMode(operation, scope)`, default manual. Evaluation produces the evidence; the switch lives beside the gate.
- **M4, M5:** SLA owns its policy lifecycle; Decision/EDE owns the rule lifecycle. After M5 two real implementations exist; extract a helper only if duplication is observed.
- Mail scope history stays in MailSync.

### 3. Alternatives
- **Keep §4 as is** (lifecycles inside SLA and Decision). Best locality: the pinning logic sits next to the clock maths and the shadow logic next to rule execution. Cost: approve-and-audit boilerplate written twice, about 30 lines each going by the core above.
- **Shared approval-stamp helper** (one `approvals` table and a function: role check, reason, audit append). Real but small leverage. It is the only part that passed in the experiment, so adopt it if two-person approval (T16:38, deferred to Production) becomes real.
- **Full Versioned Config.** Leverage is one UI pattern. It costs depth (flags) and testability (every artifact test goes through the generic state machine).

### 5. Confidence
High on rejecting it for M1; medium on "never". Key assumption: the M1 schema only needs version-reference columns, so deferring the lifecycle module is reversible.

---

## Candidate 9 — 10 modules to about 6 deep ones

### 1. Claim checks

**9.1 — partly; true for the names, false for three of the four contents.**
- *Governance as named:* a horizontal that everyone imports, so it fails. But audit cannot fold wholly into the Case Ledger. T16:39 (Q52) and R12 (Spec:48) require audit of sensitive reads, exports, denied high-risk actions, policy changes and security-sensitive operations, none of which are case events. Delete "audit" and it reappears in at least 5 writers (Ledger, evidence body/attachment reads, export, config approvals, access denials). It passes the deletion test as a small append-only log.
- *Registry:* false. Delete it and as-of candidate lookup reappears in Decision (R04 candidate IDs), Policy Gate (T12:54), manual assignment validation (R06), dashboard filters (T16:37) and decision-time replay (T12 Q30). "Versioned Config (+Registry)" stores payloads but offers no query interface.
- *Jobs:* passes. Lease, backoff and needs_attention serve five job kinds (T07:53), and the candidate keeps it anyway.
- *Storage:* fails as "owner of transactions", passes as a kernel (see 9.4).

**9.2 — partly.** The decision can be pure (role × grants × action × resource descriptor → allow/deny), a good table-test surface for A10. Enforcement cannot be:
- Denials and sensitive reads must be audited (T16:39, Spec:48), so check and audit must be one call or they will drift.
- Call sites are at least six, not two: Ledger commands, body/attachment reads and export (T16:38 "讀取正文/附件、跨團隊存取與匯出需另有明確權限"), config/rule approval (Policy Administrator), audit viewing ("查看稽核不等於查看郵件內容", T16:39), Evaluation drilldown (T12:56), restore (T07:56 "驗證…scope").
- Read models need a predicate form. Dashboard counts must be filtered (A09), and a per-row check after counting leaks totals. Two forms that must agree need one owner.
- Scope is defined over team/system/case/evidence (GLOSSARY:107). An email's scope derives from its linked cases, so MailSync(+Evidence) cannot evaluate it alone. Excluded and unlinked candidates (Spec:37, T16:35) have no case, and the docs do not say what scope they fall under.
- Background jobs run as a system actor inside the mail scope, not the Data Access Scope (T07:54 "技術身份與業務負責人分離"), so that part of the falsifier does not bite.

**9.3 — holds.**
- Spec:57 and the Q78 package list (T07:51) have no reporting module.
- The behaviour is real: cutoff versus correction versions, dedup by effective primary case, reopen counted separately, no rate shown when the denominator is empty (T16:36). A09 ("UI totals match independently checked case IDs/events for the same cutoff") is its natural test surface.
- One "read models" module is too wide. T16:35 keeps case metrics, sync/processing health and AI evaluation separate. Make it a case `insights` module; health queues stay with MailSync/Jobs and evaluation views with Evaluation; Web composes pages but applies no semantics.

**9.4 — partly: boundaries per module yes, "without shared storage" no.** Experiment (`sqlitex/main.go`, modernc.org/sqlite v1.64.0, run):

```
A1  per-module handles, deferred tx, read then write after another module commits
    -> database is locked (517)   [busy_timeout=2000ms did not help]
A1b one writer conn + BEGIN IMMEDIATE, stale check inside the tx
    -> v1 proposal after switch to v2: "stale"; v2: ok; replayed idempotency key: UNIQUE failed
A2  PRAGMA foreign_keys on one pooled conn: conn1 rejects orphan, conn2 (same pool) accepts it
A3  page tx (items + jobs.EnqueueTx(tx) + checkpoint):
    abort -> items=0 jobs=0 cursor=c0; commit -> 2/2/c1; replay -> 2/2/c1
A5  audit UPDATE/DELETE -> "audit is append-only" (trigger)
A6  locking_mode=EXCLUSIVE as instance lock: a second handle in the same process -> SQLITE_BUSY
```

- 517 is SQLITE_BUSY_SNAPSHOT: "tries to promote a read transaction into a write transaction but finds that another database connection has already written" (sqlite.org/rescode.html, fetched). The stale-version check is exactly a read then a write.
- Q73 and Q80 atomicity work without a table-aware storage module (A3, A1b). They need a shared kernel: one writer handle, a `WithWriteTx` helper using BEGIN IMMEDIATE, per-connection pragmas (Spec:58 "foreign keys on every connection"; A2 shows how this fails silently), migrations, backup (T07:56) and the instance lock.
- They also need a participation rule: `jobs.EnqueueTx(tx)` and `X.CurrentVersion(tx)` are callable inside another module's transaction.
- A6: the R13 lock should be an OS file lock held by the kernel. SQLite exclusive mode would lock out a read-model pool (wal.html: "all queries … will return SQLITE_BUSY").
- T07:51 literally says "storage 集中交易". The consistent reading is that storage centralises the mechanism and modules own the boundaries. Record this reading; it is not a behaviour change.

### 2. Recommendation — adopt-modified ("verticals + kernels"); do not target a count
- **Verticals:** `mailsync` (+evidence, if that council agrees), `registry`, `decision` (+rule execution and rule lifecycle), `ledger` (cases + Policy Gate + automation switch), `sla` (+policy lifecycle), `evaluation`, `insights`.
- **Kernels, each under about 200 lines:** `store` (handle, write tx, pragmas, migrations, lock, backup, restored-readonly mode), `jobs`, `access` (pure policy, enforcing wrapper that audits, SQL predicate), `audit` (append-only log; Ledger appends in its own tx).
- **Edge:** `web` (+session, T07:54), `codexrunner`, `reminders`.
- **Decide by M1:** the `store` kernel and tx-participation rule; the `audit` table; `Actor` as a parameter on every module entry point (Spec:116: "Integrate local auth and scopes from the first slice").
- **Decide by M3:** `access` enforcement. **By M4:** the `insights` interface.

### 3. Alternatives
- **Keep §4.** Familiar and matches the Q78 names. But "Jobs/storage own durable transactions" either passes `*sql.Tx` everywhere or knows every table, both shallow. Governance is a universal dependency, and Web inherits the dashboard semantics, so A09 gets no single test surface.
- **Candidate 9 literally.** Good depth in the Ledger. But audit splits into two stores, access checks are scattered, and A1/A2/A6 get re-solved in each module, which is poor locality.
- **Scope only in Web middleware.** Smallest. Misses export and evidence reads reached from other paths, and A10 loses a module-level test surface (Spec:52: "both API and UI use the same rules").

### 5. Confidence
Medium-high. Key assumption: the Case Ledger council does not make the case event log the only audit store. If it does, non-case audit (Q52) needs an explicit home.

---

## Hidden problems
1. **The group contradicts itself.** Candidate 7 puts Automation Qualification in Versioned Config; Candidate 9 puts it in Evaluation. Resolve as evidence in Evaluation, switch beside the Policy Gate.
2. **Audit is a superset of case events** (T16:39). "Case event = audit row" (Candidate 1) plus "audit → Case Ledger" (Candidate 9) leaves sensitive-read, export, denial and config-approval audit homeless.
3. **Mail scope has two proposed owners.** Candidate 7 versions it in Versioned Config; Candidate 4 has MailSync answer scope-change history. Its "effective" is an async re-baseline with no rollback (T05:51).
4. **The most demanding client arrives last.** Registry at M1/M3, SLA at M4, rules at M5 (Spec:114–118). A generic module built at M3/M4 would be shaped by its weakest clients and reworked at M5, against §7 "avoid … all-infrastructure-first".
5. **Homes missing from the 6-module map:** reminders (R08), session/operator identity (T07:54), backup/restore/doctor (T07:56–57, A11), Registry queries, export, restored-readonly mode (T07:56 "停 worker…不得直接接續過期 cursor"). Adding these to the six deep modules, Web and Jobs is how I reach about 12.
6. **The stale check reads pointers owned by other modules inside the Ledger's tx** (Spec:58 "evidence, human and policy versions still match"). Per-module transaction ownership needs the in-tx reader rule or it has a TOCTOU gap. A1b shows the working form.
7. **Scope of unlinked or excluded mail is undefined** (GLOSSARY:107 versus Spec:37). Harmless with one operator, but the `access` resource descriptor must not assume a case exists.

## Opportunities (ranked by information value ÷ cost)
1. **Version Manifest.** One function returning build/schema/prompt/registry/ruleset/policy versions. It serves the Spec:70 evidence records, the Decision Basis, the backup manifest (T07:56 "配置/版本") and System Health (T07:57). About 50 lines at M1; it delivers what 7.1 actually asks for.
2. **A01–A12 → module-interface map as a fitness test.** One hour. Any cut where a scenario needs more than two interfaces to assert is suspect; this compares cuts objectively.
3. **Schema-level invariants in M1:** append-only triggers (A5), a partial unique index for one primary assignee, unique idempotency keys. They hold whichever module map wins, which makes later re-cuts cheap.
4. **Executable module map:** a `go list -deps` test asserting that `web` does not import `store` and `insights` uses a read-only handle. About 30 minutes.
5. **`Actor` on every exported module function from M1.** A10's "zero unauthorized actions" then has a countable surface.

## What I could not check
- No code exists; all structural claims rest on the docs plus my two prototypes.
- Real Graph and Codex behaviour, and the final SQLite driver. mattn/go-sqlite3 may differ from modernc in DSN and txlock syntax; the SQLite semantics in A1/A2/A6 are driver-independent per sqlite.org.
- Whether two-person approval or multiple operators will arrive before Production (T16:38 defers it). Either raises the value of a shared approval helper and of `access`.
- Outcomes of the other three councils (Case Ledger, Decision Basis, SLA evaluator, MailSync+Evidence). My Candidate 9 recommendation is conditional on them, as noted above.
