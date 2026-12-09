# Decision — SLA evaluation and observation coverage (candidates 3, 4)

Panel: `gpt-6.2-sol.md`, `claude-fable-5-2.md`. Lead: `lead.md` (written before reading).

## Decided (with evidence)

- **C3: adopt a pure evaluator.**
  - Interface: `Evaluate(timeline, policyVersion incl. calendar, coverage-as-data, asOf/knownAt)`. `sla` owns a narrow timeline type, and the Case module projects into it; `sla` imports nothing from `cases`.
  - Evidence: GPT `go test sla_test.go` (11 §6 rows plus holiday/DST/correction) and fable `go test` (12 tests plus 4 properties × 20,000 random histories) both pass. The §6 numbers come from the spec text, which is an independent oracle.
- **Merge is not a union of histories.**
  - Each case ID is evaluated on its own timeline. Case resolves per-issue evidence allocation, and merge, split and undo are events.
  - Evidence: both panels independently showed union merge erases or invents breaches: fable E1 (B `breached` → `met` after union); GPT SQL (one flattened history, two outcomes). Spec §6:100 "without erasing breaches".
  - Claim 3.5 as stated is refuted.
- **Persist an append-only obligation-transition log.**
  - Columns: state, due, original due, reason, recorded_at, policy version, evaluator version.
  - Without it, an evaluator bug fix silently rewrites historical breaches. That breaks Spec R08 "preserve original deadlines/breaches", T16 Q49 "不靜默改寫" and the Spec §5 version provenance.
  - Fable recommends this. GPT preferred deferring persistence; I resolved it on the requirement text.
- **Obligation IDs are derived from the anchoring event, not a sequence number.** Otherwise inserting a correction renumbers follow-ups and breaks reminder dedup (fable hidden problem 4).
- **Reminders: a table plus a ticker inside `sla`, not a module.**
  - The table is keyed on (obligation ID, kind, cooldown bucket). The evaluator outputs a next-change time; missed instants after sleep collapse into one reminder.
  - Both panels agree; the owner is implied by R08 and GLOSSARY SLA Policy.
- **Pause and clocks: settled by the docs, so no escalation.** Pause stops none of the three clocks; deadlines move only through meaningful progress or an approved change.
  - Sources: T16 Q53, T08 Q90, Spec §6, T06:34; later decisions supersede Q46 (Spec header).
  - Both panels agree; my lead marked this as needing the owner, which is corrected.
- **Correction vs. historical breach: settled by the docs.**
  - The view as of the report cutoff stays. A human correction produces a labelled corrected restatement (T16 Q49; GLOSSARY:32 separates correction from business change; T12 Q58 makes human corrections authoritative). The "not erased" rules in §6 concern business operations, not corrections.
  - Both panels agree. Fable also notes that my citation of T13 Q27 was wrong; Q58 is the right one.
- **`Summarise` (the Q49 rate rule: decidable denominator, unknown shown separately, no rate when the denominator is zero) is a pure function next to `Evaluate`.** Dashboard/insights consume it.
- **C4: MailSync exposes `SyncCoverage(source, event-time interval, knownAt)`.**
  - It returns segments marked observed-and-reconciled, observed, gap or outside-boundary, with reasons and scope epoch. Folders stay internal.
  - It is named *sync coverage*, which is distinct from GLOSSARY Observation Boundary and SLA Coverage.
- **Claim 4.3 refuted: sync coverage is necessary, not sufficient, to decide whether an obligation is met.**
  - Other inputs are private replies outside the boundary, untriaged or pending-content replies, late delivery and scope changes.
  - Evidence: GPT 5-world SQL oracle; fable E1/E2; T01:50 and T05:57 "私下回覆不可見".
  - "Can this obligation be decided" is composed where the timeline is built: sync coverage, a processing watermark, pending link/role review and anchor certainty. It is passed to the evaluator as data.
- **M1 schema (cannot be retrofitted; Spec:29 keeps the POC data model):**
  - append-only `sync_round` and `scope_version`, not a single mutable checkpoint row;
  - case events and email–case links carry event time and recorded time;
  - reply role per (email, case) link with a pending state;
  - corrections append.

  Evidence: fable E2 showed a current-checkpoint-only schema cannot answer any earlier "known at". Both panels list these for M1.
- **The calendar is part of the immutable policy version.** Adding a holiday later must not move past due times (GLOSSARY:91, Spec §6:102).

## Escalated (needs owner) — needed by start of M4, not blocking M1

**E2. When may the UI say "breached"?**
- The POC boundary excludes private replies by construction (T01:50, T05:57).
- The accurate state is "no effective reply observed within a fully observed boundary".
- Options:
  - (a) Label it "breached (observed boundary)" and show coverage alongside.
  - (b) Use a distinct state such as "no observed reply — overdue", and reserve "breached" for cases where the reply path is known to be observable.
- Fable raises the question; GPT says to preserve uncertainty "when paths… are insufficient".
- **Recommended default: (b)** until the M1 reply-visibility probe (below) shows most replies are observable.

**E3. Batch of SLA semantics left open by the docs** (fable 3.5 and the E1 findings; GPT agrees reminder-under-pause is open):
1. Does a pause suppress reminders, and what happens at its review date? Recommended: suppress routine reminders and send one review-date reminder.
2. Reopen follow-up anchor: the reopen operation time or the triggering mail's event time? Recommended: the triggering mail's event time when it exists, otherwise the operation time.
3. What happens to the source case's open obligation at merge? Recommended: close it as "merged" with no breach erasure; the surviving case keeps its own obligations.
4. Is a priority change a correction or a deadline change? Recommended: a correction if it fixes initial misclassification, otherwise an approved deadline change.
5. Does non-mail progress count as meaningful progress? Recommended: yes, if recorded by a human with a reason.
6. Do follow-ups continue in "resolved pending closure"? Recommended: no follow-up obligation; reminders only for closure.
7. First response on a case closed unanswered. Recommended: record as "closed without response", neither met nor breached.

## Dissent and unknowns

- GPT's evaluator signature carries `effectiveAsOf` and `knowledgeCutoff` separately; fable's uses `asOf` plus a knownAt coverage. These are compatible; take both times explicitly.
- Untested:
  - personal-mailbox volume (assumed small enough to re-evaluate all open cases each tick);
  - whether the operator's own DL-CC'd replies appear only in Sent;
  - whether a message filed out of a selected folder between polls is lost from that folder's delta.

## Experiments run

- GPT: `go test -v sla_test.go` (§6, holiday/weekend/DST, correction flip by knowledge cutoff); `coverage.sql` (merge lineage loss; 5-world coverage oracle; rebaseline retaining old gaps).
- Fable: E1 Go evaluator (12 tests, 6 injected bugs caught, 4 properties × 20k); E2 `coverage.sql` with append-only rounds and scope versions.
- Lead: none additional. Both panels independently reached the union-merge refutation and the 4.3 refutation by different methods (Go vs SQL), and the doc citations on pause were checked in the earlier grep (T06:34, T16:40).

## Next experiment (live, M1, <1h)

- For about 20 real cases, record whether the owner's reply is visible in the mailbox, which folder holds it, and the lag from sending to sync. The result decides E2.
