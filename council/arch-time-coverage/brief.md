# Council brief: SLA evaluation and observation coverage (candidates 3, 4)

Read `/Users/bread/orca/fumeki/council/_common.md` first.

## Decisions to evaluate
Each candidate is a proposed re-cut of IMPLEMENTATION-SPEC §4. Treat every numbered claim as a hypothesis to falsify.

### Candidate 3 — SLA as a pure evaluator
Proposal: SLA becomes a pure function: input = a case's event history (from the case event log), the applicable SLA Policy Version + business calendar, observation coverage, and an as-of time; output = obligations (due times, satisfied, breached, unknown, with reasons). No storage access. Reminders (dedup/cooldown/escalation) are a small separate stateful module driven by that output.
Claims:
3.1 As planned, SLA must read Case tables, links, priority, lifecycle, merge/split, pause, policy versions, sync health and jobs — its interface is nearly as wide as its implementation.
3.2 The §6 worked example (09:00 → 13:00 / 17:00; ack; effective request; meaningful progress; pause after breach; two cases one reply; re-import; business calendar/holiday) can be expressed as table tests against the pure function with no DB and no fixtures, and covers A06.
3.3 Reminders have no owner in Spec §4.
3.4 Two semantic gaps must be resolved before implementation: (a) what a Tracking Pause actually stops, given tickets/06 Q46, tickets/06 line ~34, tickets/16 Q53 and Spec §6; (b) whether a human correction of whether a reply was "effective" can retroactively create/remove a historical breach, given Spec §6 "historical breach not reset" vs tickets/13 Q27 "human corrections authoritative". A bitemporal model ("as known then" vs "as corrected") resolves (b).
3.5 Merge/split/reopen can be handled inside the pure evaluator given the event history, without the evaluator knowing Case storage.

### Candidate 4 — Observation Coverage answered by MailSync
Proposal: MailSync exposes one query: for a mailbox, folder set and time interval → observed / gap / outside-boundary, including history of scope changes and re-baselines. SLA, Dashboard, Evaluation and Decision use only this query; nobody else reads sync tables.
Claims:
4.1 "Unknown is neither negative nor success" (Spec §5, GLOSSARY 觀測邊界/同步缺口/SLA 資料涵蓋率, tickets/15 Q41, tickets/05 Q70/Q74, tickets/06 Q44, tickets/16 Q49, tickets/12 Q55) would otherwise be re-implemented in ≥3 modules.
4.2 No planned module currently owns "was this folder set fully observed in this interval", including scope-change history.
4.3 A folder/interval coverage answer is sufficient for SLA to distinguish "breached" from "unknown". (Falsify: are there cases where per-folder coverage is not the right granularity — e.g. replies sent from other mailboxes, CC'd DLs, Sent folder not selected, mail outside observation boundary, delayed delivery?)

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
