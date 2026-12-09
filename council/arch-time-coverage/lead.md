# Lead position (before reading panel reports) — candidates 3, 4

## C3 SLA pure evaluator — adopt; implement in M4 but shape case events in M1/M3 so it is possible. Confidence: high on shape, medium on semantics.
- 3.2 holds if events carry: kind (actionable arrival, effective reply, meaningful progress, ack, pause/resume, approved deadline change, close/reopen, merge/split), event time, known time, case id, policy version.
- 3.4(a) Pause: docs partially reconcile (06 line 34: Q46's pausable timer is not a 4th SLA; pause doesn't stop first-response/follow-up). Remaining gap: what pause stops = reminders/escalation only? Needs owner confirmation.
- 3.4(b) correction vs breach: bitemporal answers it ("as known at cutoff" vs "as corrected") — owner should confirm that corrected view is the default display.
- 3.5 merge/split: evaluator needs per-issue evidence lineage; holds if split events carry which evidence goes where.
- Settling experiment: Go table test of §6 example against a pure function (≤1h).

## C4 Coverage — adopt; M2. Confidence: medium.
- 4.3 is the weakest: per-folder coverage only says "we would have seen it if it was in these folders". Replies sent by others not CC'ing the DL, or from other mailboxes, are outside the boundary regardless — so SLA "unknown" must also come from the observation boundary definition (which participants/folders are expected to carry replies), not only sync gaps. Coverage answer needs two parts: sync completeness (gap) and boundary (could a reply have been observed at all).
