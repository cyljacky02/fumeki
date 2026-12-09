# Council brief: external seams — Graph sync and AI provider (candidates 5, 6)

Read `/Users/bread/orca/fumeki/council/_common.md` first.

## Decisions to evaluate
Each candidate is a proposed re-cut of IMPLEMENTATION-SPEC §4. Treat every numbered claim as a hypothesis to falsify.

### Candidate 5 — MailSync absorbs Evidence; test seam at HTTP transport + token source
Proposal: merge Evidence (Mailbox Item / Logical Email identity, provenance, revision) into MailSync so one sync page (records + jobs + next checkpoint, tickets/05 Q73) commits inside one module. Put the testing seam at the HTTP transport and token source: adapter 1 = real Graph over net/http; adapter 2 = a fault-injecting transport wrapping the real Graph (429/Retry-After, 410/syncStateNotFound, 401, 403, abort mid-transaction). This is claimed to satisfy Spec §1 "no mocked Graph" while enabling §5 TARGETED tests.
Claims:
5.1 As planned, the atomic page transaction spans MailSync (checkpoint), Evidence (records) and Jobs (tasks), so there is no single place to inject an abort and storage either passes a shared *sql.Tx everywhere (shallow) or must know every table.
5.2 A fault-injecting transport wrapping real Graph is compliant with Spec §1 / tickets/02 Q65 / tickets/05 Q76 and is enough to produce A03/A05 behaviours deterministically. (Falsify: can 410 / syncStateNotFound, token expiry, and Retry-After be meaningfully injected at the transport without a fake Graph? Does the Go Graph SDK (msgraph-sdk-go / kiota) or plain net/http allow a custom transport and token credential? Check actual SDK source/docs.)
5.3 Evidence is not separately deep enough to justify its own module; merging loses nothing. (Falsify: Evidence Ready depends on Decision's field needs; attachment on-demand fetch; Logical Email dedup across folders; is there a reason Evidence must be a separate module — e.g. consumed by Decision/Case/UI with a different interface than sync?)
5.4 Folder move/removal handling (tickets/05 Q74) needs mailbox-wide immutable IDs and per-folder checkpoints together, which is easier in one module.

### Candidate 6 — one Codex Runner seam with two adapters
Proposal: replace GenerativeProvider + DecisionProvider (+ "optional future API seam") with one interface: task + output schema + untrusted input → validated output + provenance (timeouts, cancel, concurrency=1, isolation, schema validation inside). Two adapters: real Codex CLI, and a scripted fault runner for targeted tests (timeout, malformed output, prompt-injection). Rule-candidate generation is just another task type.
Claims:
6.1 GenerativeProvider and DecisionProvider are hypothetical seams: both are served by the same Codex call (tickets/11 Q23, Spec §4), and rule-candidate generation (tickets/14) fits neither.
6.2 The mock wording across MAP Round 6, tickets/11 Q24, tickets/02 Q65, tickets/08 Round 15 and Spec §1 is inconsistent, and read together it permits exactly one fault-testing adapter.
6.3 Collapsing to one Runner loses nothing required by R04, R09, R13, A05, A07, A10 or tickets/07 Q82 ("保留通用 provider seam").
(Also worth checking: how the actual Codex CLI can be invoked non-interactively with structured/JSON output, sandboxing, and whether its behaviour constrains the Runner interface — e.g. `codex exec`, output schema flags, working-directory isolation. Use web/docs lookups.)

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
