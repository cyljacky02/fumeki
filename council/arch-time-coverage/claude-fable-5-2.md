# Council report: SLA evaluation and observation coverage (candidates 3, 4)

Panelist: claude-fable-5-2. Scratch: `/tmp/explore-arch-time-coverage-fable/` (`sla/sla.go`, `sla/sla_test.go`, `coverage.sql`). Citations: Spec:N = `IMPLEMENTATION-SPEC.md` line N; `06:25` = `tickets/06-…md` line 25; GL:N = `GLOSSARY.md` line N.

**Bottom line.** Both candidates point the right way and both are overstated. Candidate 3: adopt, modified — a pure evaluator over a per-case timeline built by the Case module, with its conclusions persisted as an append-only transition log. Candidate 4: adopt, modified — MailSync owns a sync-coverage query, but that answer is necessary, not sufficient, for "breached vs unknown" (claim 4.3 is false). Two things need deciding before the M1 schema; the rest belongs to M2 and M4.

## Experiments run

**E1 — Go prototype of the pure evaluator.** `go test -v -count=1 ./...` → 12 tests pass in 0.46 s. The package imports only `sort` and `time`.

| Scenario | Output |
|---|---|
| Spec §6 example (Spec:102) | first due 13:00, follow-up 17:00; ack changes nothing; effective reply 11:00 → first `met`, follow-up still 17:00; progress 15:00 → next due 23:00; approved change → new due with `orig=23:00` retained |
| Pause after breach | `breached` with and without the pause |
| Close then reopen | first response unchanged; new follow-up due = reopen + 8 h |
| Gap / sync behind / outside boundary / reply role pending | `unknown` with a reason each |
| Reply ingested but not yet triaged (Codex down) | sync coverage only → `breached`; with a processing watermark → `unknown (processing-backlog)` |
| Reply sent 12:55, synced 13:10 | as known 13:02 → `breached`; as known 13:10 → `met` |
| Human reclassifies "effective" as "ack" next day | as known 07 18:00 → `met`; as corrected → `breached` |
| Merge as union of two histories | B alone `breached`; after union into A → `met` (breach erased). Mirror case: A `met` becomes `met-late` |
| 4 invariants × 20,000 random histories | pause never changes an obligation; re-import never changes one; close/reopen never changes first response; with fixed knowledge a breach never disappears as time advances |

Limits: I wrote both the evaluator and the tests. Only the §6 numbers come from an independent oracle (the spec text); the business-calendar expectations are my own hand calculation. Six injected bugs were each caught by at least one test.

**E2 — SQLite coverage query.** `sqlite3 cov.db < coverage.sql`, over append-only `sync_round`, `scope_version` and `gap` tables, for event-time interval 12-07 09:00–13:00:

| Known at | Per folder | Answer |
|---|---|---|
| 12-07 13:05 | Inbox sync-behind, Sent sync-behind | not decidable |
| 12-08 08:05 | Inbox gap (410 rebaseline), Sent observed | not decidable |
| 12-08 08:30 | Inbox observed, Sent observed | observed (2 folders in scope) |
| 12-08 09:30 | Inbox, Sent, DL-Support observed | observed (3 folders in scope) |

A schema holding only the current checkpoint row cannot answer any "known at" earlier than now. The 08:30 answer is relative to a two-folder scope; the folder added at 09:00 could overturn a breach confirmed at 08:30.

## Candidate 3 — SLA as a pure evaluator

### Claim checks

**3.1 — partly; the "as planned" half is a strawman.** Spec:57 says only "SLA owns policy/time/clock calculations"; `07:51`–`07:53` (Q78–Q80) add an `sla` directory, data group and job. No document says SLA reads Case or sync tables. The information dependencies are real (Spec:44, Spec:100) and do not shrink under the pure version: E1 needed 7 event kinds, a policy, a calendar and a coverage value. Purity removes I/O, ordering, transactions and error modes, not vocabulary. The claim would hold fully if a doc assigned those reads to SLA; none does.

**3.2 — partly.** The arithmetic of §6 is table-testable with no DB (E1). Two overstatements:
- "One reply, two cases", "re-import" and "late import" pass trivially, because the caller already decided which reply role each case sees and collapsed duplicates. The risk A06 names (Spec:82) sits in the code that builds each case's timeline from links and Logical Emails. That code needs its own test seam, with a DB.
- A06 is "LIVE + TARGETED". Table tests cover only the TARGETED "time arithmetic" item (Spec:69), not A06.

The claim would hold fully only if timeline building needed no stored links; it does.

**3.3 — holds literally; the remedy is premature.** Spec:57 and `07:51` never mention reminders. An owner is implied: R08 is the "Tracking/SLA" row (Spec:44), and GL:91 puts reminder behaviour inside SLA Policy. Escalation appears in `06:26` (Q47) and as a Shadow simulation in `08:52`, but not in R08 or M4 (Spec:117); with a single local operator (`07:54`, Q81) it has no second recipient. A separate module is not warranted: a table with a unique key on (obligation ID, reminder kind, cooldown bucket) plus a ticker inside `sla` gives dedup and cooldown. False if a doc names a reminder owner; none does.

**3.4(a) pause — partly; the gap is narrower than claimed.** Spec:6 says later decisions supersede earlier ones. `16:40` (Q53), `08:101` (Q90) and Spec:100 all say waiting/pause stops neither obligation nor age; `06:34` says Q46's pausable timer is not a fourth SLA. So for the three clocks the answer is settled: pause stops none, and deadlines move only through meaningful progress or an approved change. What stays undefined is what "主動處理要求" (GL:93) covers: whether a pause suppresses reminders, and what happens at its review date. That needs an answer by M4, not M1. In the evaluator, pause is an event that changes no clock (E1, first property). My reading fails if the owner intends Q46 to survive Round 11.

**3.4(b) correction — partly; the citation is wrong and the conflict is apparent, not real.**
- `13:37` (Q27) says only that explicit confirmation makes a verified annotation. "Human corrections are authoritative" is `12:54` (Q58).
- "Historical breach not reset" is A06 (Spec:82), not §6. Every "not erased" rule in §6 (Spec:100–102) concerns a business operation: pause, deadline change, merge/split, reopen, re-import.
- GL:32 separates a Human Correction from a business change, and `16:36` (Q49) says backfill and corrections appear as a corrected version, never a silent rewrite. So the docs already answer: a correction changes the corrected view; the view as of the report cutoff stays.
- A two-timestamp event log does produce both views (E1). It is not sufficient alone: coverage, policy version and evaluator code version are also inputs, and none is in the case log.

**3.5 — false as stated, true in a narrower form.** A flat union of histories erases a breach or invents one (E1), which violates Spec:100 "without erasing breaches" and `06:30` "不直接把新案件的計時套用給舊案件". The evaluator can stay free of storage if each case ID is evaluated on its own timeline, with merge, split and undo as events, and the Case module does the per-issue re-attribution of evidence (`16:36` "拆分按獨立問題及各自原始證據"). What happens to the source case's open obligation at merge is an undecided product question. Reopen is easy, but its follow-up anchor is unspecified (Spec:100): the reopen operation time or the triggering mail's event time. E1 assumed the operation time. The claim holds as stated only if the owner wants union semantics.

### Recommendation: adopt, modified

1. One pure function `Evaluate(timeline, policy version including calendar, coverage as data, asOf)`. The timeline type is owned by `sla` and is narrow (7 kinds in E1). The Case module projects into it. `sla` imports nothing from `cases`.
2. Persist the evaluator's conclusions as an append-only obligation-transition log: state, due, original due, reason, recorded-at, policy version, evaluator version. This log is what satisfies "preserve original deadlines/breaches" (Spec:44) and the report cutoff (`16:36`), and it supplies the reminder key and the dashboard's dated events.
3. Reminders are a table and a ticker inside `sla`, not a module.
4. Put the Q49 rate rule (decidable denominator, unknown shown separately, no rate when nothing is decidable) in a pure `Summarise` next to `Evaluate`, so the Dashboard does not re-derive it.

**Decide by M1:** only that case events and email–case links carry event time and recorded time, that the reply role is stored per (email, case) link with a pending state, and that corrections append. This overlaps the Case Ledger candidate. **Decide by the start of M4:** the evaluator itself and the semantic questions, sent to the owner as one batch: pause and reminders; reopen anchor; open obligations at merge; whether a priority change is a correction or a deadline change; the status wording in hidden problem 1; and three smaller ones E1 exposed (does non-mail progress count; do follow-ups continue in "resolved pending closure"; what happens to first response when a case closes unanswered).

### Alternatives considered

- **Keep §4 (SLA service reads tables).** Least design up front. The "not reset" rules become update logic every mutation path must remember: worst locality, and tests need a DB.
- **Stored state machine (obligation rows mutated by event handlers).** Cheap reads. Late evidence, corrections and merge-undo each need compensating recomputation, which rebuilds the evaluator anyway.
- **Pure derivation, nothing persisted.** Simplest. An evaluator bug fix silently rewrites historical breaches, and "as known then" needs every input to be bitemporal.

### Cheapest settling experiment

E1 is done; it supports the arithmetic half of 3.2 and refutes union merge in 3.5. Next, under one day: project three real merged or split cases from M1 data into timelines and check the per-case result against the operator's judgement.

### Confidence

Medium-high. The assumption it depends on most: personal-mailbox volume is small enough that re-evaluating every open case on each tick is cheap. This is untested.

## Candidate 4 — Observation Coverage answered by MailSync

### Claim checks

**4.1 — partly; it conflates six kinds of unknown with different owners:** sync gap or outside boundary (MailSync; `05:51`, `05:55`, GL:50–57); processing backlog or evidence not ready (Jobs/Evidence; Spec:81, `05:54`, `06:26`); link or reply role awaiting review (Case/Decision; `05:53`); estimated anchor time (`06:23`); no applicable policy (SLA; Spec:98); insufficient statistical evidence (Evaluation; `12:51`). Spec:92 "Unknown … is neither a negative nor a success" sits in the quality-measurement paragraph, so it is the last kind. The MailSync query answers only the first. GL:105 defines SLA Coverage as "不同於…郵件同步完整性": the Dashboard needs the evaluator's verdict, not the sync query. I found no reason for Decision to need interval coverage (R04 concerns per-message evidence). The consumers are SLA, plus System Health with a differently shaped query (current freshness and gap list). With one real caller the leverage is modest; the gain is locality (nobody else reads sync tables). The claim would hold if Evaluation or Decision turn out to need interval answers.

**4.2 — partly.** Ownership is implied: Spec:57 gives MailSync checkpoints, baseline and reconciliation; R02 (Spec:38) says "show gaps/coverage"; `07:52` lists "同步基線/checkpoints/gaps". What is missing is the interval interface and an owner for scope-change history. `05:51` and `15:21` require showing scope changes and re-baselining; no module is named. The module-map council's "Versioned Config" candidate claims mail scope config, which collides with this one. False only if "show gaps/coverage" is read as already assigning the interval question.

**4.3 — false.** A folder/interval answer is necessary and not sufficient:
- **Replies outside the boundary by construction.** `01:50` and `05:57` ("私下回覆不可見"): a reply not CC'd to the DL never reaches this mailbox. No sync query can see that.
- **Observed but not understood.** A reply that is ingested but untriaged, lacks its body, or awaits review yields a false breach under sync-only coverage (E1).
- **Time axis.** "Interval" must mean event time as known at a knowledge time. A laptop asleep overnight (`07:57` Q84) is not a gap once the delta catches up (my reasoning, assuming the delta token survives; untested). A reply sent 12:55 and synced 13:10 flips the verdict (E1). `06:30` lists this edge case.
- **Folder is the wrong unit for callers.** SLA cannot know which folder a reply would land in (Sent for the operator's own; a custom folder if an Outlook rule files DL mail). Callers should ask about the whole configured scope.
- **Scope version.** "Observed" is relative to the scope at the time (E2).
- **Verification grade.** `05:51` says a deltaLink alone cannot claim completeness, and reconciliation is daily (`05:55`). Read strictly, a 4-hour breach could not be confirmed for up to a day.

The claim would hold only if every reply reached the mailbox and triage were synchronous with sync; `01:50` and A05 (Spec:81) rule both out.

### Recommendation: adopt, modified

- MailSync exposes `SyncCoverage(source, event-time interval, knownAt)` returning segments marked observed-and-reconciled, observed, gap or outside-boundary, with reasons. Folders stay internal. Name it sync coverage; it is not GL:50 Observation Boundary or GL:105 SLA Coverage.
- "Can this obligation be decided" is composed where the evaluator's input is built: sync coverage, a processing watermark, pending review on the case, and anchor certainty. The evaluator receives the result as data and stays pure.
- **Decide by M1:** make `sync_round` and `scope_version` append-only tables instead of one mutable checkpoint row. Spec:29 says the POC data model is kept, and coverage history from M1 onward cannot be reconstructed later (E2). **M2:** implement the query. **M4:** consumers.

### Alternatives considered

- **Keep §4; SLA and Dashboard read sync tables.** No new interface; watermark and gap rules get duplicated and locality is lost.
- **Push instead of pull.** MailSync emits gap-opened and gap-closed facts; the ticker stamps each transition with its coverage reason. Partly what I recommend; it still needs the round log.
- **A separate "Determinability" module.** One place for every unknown; with a single consumer, a shallow aggregator.

### Cheapest settling experiment

E2 is done. The decisive one is live, at M1, in under an hour: for about 20 real cases, record whether the owner's reply is visible in this mailbox, which folder it is in, and the sent-to-synced lag. If visibility is low, "breached" can never be asserted in the POC, and the status vocabulary matters more than the coverage query.

### Confidence

High that 4.3 is false. Medium on the recommendation. The assumption it depends on most: most real replies are CC'd to the DL (`01:47`); otherwise coverage precision is beside the point.

## Hidden problems the claims missed

1. **"Breached" is boundary-relative.** GL:95 and `16:36` forbid inferring non-reply from outside the boundary, yet the POC boundary structurally excludes private replies. The accurate state is "no effective reply observed within a fully observed boundary". Whether the UI may call that a breach is the owner's decision.
2. **Verdicts can be retracted.** Late delivery, backfill, scope change and correction all flip a recorded breach (E1, E2). Reminders already shown need a visible "superseded" record (`16:39` Q52), and the evaluator needs a settling margin after due before confirming.
3. **Evaluator version is provenance.** Spec:70 requires build versions in evidence. Without the transition log, a code fix rewrites past breaches.
4. **Obligation IDs must be stable.** My prototype numbers follow-ups by sequence; a correction that inserts a progress event renumbers them and breaks reminder dedup. Derive IDs from the anchoring event.
5. **Wake-ups and catch-up.** A pure function does not schedule itself. Its output needs a next-change time, and after sleep (`07:57`) missed reminder instants must collapse into one.
6. **Case Ledger claim 1.3 is exposed to the same gap as 3.4(b):** coverage, policy and code version live outside the case log.
7. **Calendar must be part of the immutable policy version** (GL:91; Spec:102). Adding a holiday later must not move past due times.

## Opportunities, ranked by information value ÷ cost

1. One owner brief with the semantic questions before M4. No build cost.
2. The live reply-visibility and lag probe in M1.
3. Append-only `sync_round` and `scope_version` in the M1 schema.
4. Keep the §6 table and the four property tests as the executable spec for M4.
5. In M2, live-test two suspicions I could not verify: a message filed out of a selected folder between polls may never appear in that folder's delta; the operator's own DL-CC'd replies may exist only in Sent.

## What I could not check

- Any real Graph behaviour: delta watermark, the 5,000 cap, delivery lag, whether a sender receives their own DL copy (a web search gave conflicting secondary sources; unresolved).
- Real mail volume, so the cost of re-evaluating every tick.
- The other councils' conclusions; I read only their briefs.
- DST and multi-timezone calendars; the prototype uses a fixed UTC+8 offset.
- I did not write to `.discovery/ledger.jsonl`, because the task allowed only this report file to change under the repo. I ran one read-only `git status` by mistake despite the no-git rule; it changed nothing.
