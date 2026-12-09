# Lead position (written before reading panel reports) — candidates 1, 2, 8

## C1 Case Ledger — adopt; decide before M1 schema. Confidence: medium-high.
- 1.1 holds (Spec §4 Storage puts version check under Jobs/storage; 07 Q80 "證據/案件/政策"; 12 Q58 adds registry/owner, ruleset/calibration).
- 1.2 partly: Case Event and Audit Record can share a row for case-scoped operations, but audit also covers non-case operations (policy approval, rule release, login/denial, export) — so Audit needs a broader log; case events are a subset. AI Prediction / Classification Record stay separate (they exist without cases).
- 1.3 holds if "known time" is recorded per event and corrections are new events referencing what they correct; need to verify Q49 cutoff semantics against it.
- 1.4 holds as a split: well-formedness in Decision, applicability in Ledger.
- Main assumption: SQLite single-writer + short transactions make one write path cheap enough; Decision must not need to hold a tx across Codex calls (it doesn't — basis versions checked at commit).
- Settling experiment: 1-hour Go+SQLite prototype: case_events table with event_time/known_time, Apply(cmd, basis) rejecting stale basis; test the §6 sequence "job reads v1 → human edits → job commits → rejected", plus cutoff query.

## C2 Decision Basis — adopt; schema slot in M1. Confidence: medium.
- 2.3 is the uncertain bit: maybe AI-only baseline can simply be "call Codex on frozen evidence at evaluation time" and label it non-deterministic; storing full AI outputs on a sample costs extra Codex calls in live operation (conflicts with "no unnecessary duplicate calls"). Lean: store full-field AI output whenever the model is called anyway; sample only for rule-answered fields.
- Risk: frozen basis size (candidate open cases list) — store IDs + versions, not content.

## C8 Effect mode — adopt-modified, low urgency (M3/M5). Confidence: medium.
- 8.1 holds (12 Q58 supports Spec §1). GLOSSARY should be corrected.
- 8.3 holds for MVP; but reminders are "local" not external, so nothing needs an outbox.
- Restore-readonly runtime mode is real (07 Q83) and should exist by M6.
