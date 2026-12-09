# Shared context for all architecture councils (MailOps / fumeki)

## Goal (owner's terms)
Build MailOps: an independent, local, personal product that continuously reads the operator's existing company Outlook (delegated read-only Graph), turns mail into independent Mail Cases (an issue, not a message/thread), recommends a primary owner, tracks observed replies and SLA, lets a human organise/close cases, and learns via human-verified annotations and a governed rule engine (EDE). Live-first: real mailbox + real Codex CLI from the first slice; no mocked Graph, no large synthetic fixtures; minimal targeted tests for safety/failure. Go modular monolith + SQLite + embedded React UI. **No code exists yet.** The first milestone (M1) creates the SQLite schema and a live vertical slice. The question is how to cut the module structure *before* M1 so that later change is cheap, tests are natural, and invariants live in one place.

## Constraints and standing decisions (do not re-litigate)
- All planning decisions are closed and approved: `/Users/bread/orca/fumeki/IMPLEMENTATION-SPEC.md` (start here; §1 guardrails, §3 requirements R01–R14, §4 planned modules, §5 acceptance A01–A12, §6 SLA/EDE, §7 milestones M1–M6).
- Domain vocabulary: `/Users/bread/orca/fumeki/GLOSSARY.md` (Traditional Chinese). Index: `/Users/bread/orca/fumeki/MAP.md`. Decision records: `/Users/bread/orca/fumeki/tickets/*.md`. Research: `/Users/bread/orca/fumeki/research/*.md`.
- Spec §4 explicitly says: "Candidate package names may be merged; do not build a generic abstraction platform." Module names in §4 are suggestions, so re-cutting them is in scope; changing product behaviour, requirements, or acceptance criteria is NOT.
- No ADR directory and no `docs/agents/decisions.md` exist.
- Architecture vocabulary (use exactly): **module** (anything with an interface + implementation), **interface** (everything a caller must know: types, invariants, ordering, error modes, config), **depth** (behaviour per unit of interface; deep = small interface/lots of behaviour, shallow = interface ≈ implementation), **seam** (where an interface lives; where behaviour can be altered without editing in place), **adapter** (concrete thing satisfying an interface at a seam), **leverage** (what callers gain), **locality** (change/bugs/verification concentrate in one place). Principles: *deletion test* (delete the module — does complexity vanish (it was a pass-through) or reappear across N callers (it earned its keep)?); *the interface is the test surface*; *one adapter = hypothetical seam, two adapters = real seam*.

## Rules for you
- Read the primary docs yourself; do not rely on the claims' framing. Cite file + section/line for every factual point.
- You may run cheap, read-only experiments (e.g. a throwaway Go or SQLite prototype, `go doc`, reading SDK source, web lookups) under `/tmp/explore-<slug>/` only. Do not modify anything under `/Users/bread/orca/fumeki` except your own report file. No git operations, no tracker changes.
- You may launch `Explore` subagents (model `sub2api-claude/claude-haiku-5-5`) for reading legwork.
- Label speculation as speculation. Agreement with the claims is not a goal; finding where they are wrong, overstated, premature (YAGNI), or where a better cut exists is the goal.
