# Codex runner: one private runner, OS-user isolation, stub-executable fault seam

> **Status (2026-12-09):** the OS-user isolation part is superseded by [ADR 0009](0009-best-effort-codex-isolation-until-formal-release.md), following the owner decision that defers E1 to the Formal Release gate. The single private runner, typed task functions, process-group kill, structural schema validation and stub-executable fault seam still apply.

`codex exec` has no supported tool-free mode under ChatGPT sign-in (openai/codex#58662, closed NOT_PLANNED). Its default read-only sandbox can read files outside the working directory. An outer macOS `sandbox-exec` around Codex breaks Codex's own sandbox (`sandbox_apply: Operation not permitted`).

Therefore Codex runs as a separate OS user with no access to MailOps data or credentials. Each request gets an empty working directory, a dedicated `CODEX_HOME` and `--ephemeral`, behind a fail-closed doctor canary check (owner decision E1, 2026-12-09).

Decision and EDE expose typed task functions (extract/classify, decide, rule-candidate) over one provider-neutral private runner. The runner owns process execution, process-group kill on timeout, structural schema validation with a per-request ID enum, and provenance, including the CLI version. Semantic validation stays in the Go Policy Gate.

## Considered Options

- **Separate GenerativeProvider and DecisionProvider interfaces.** Rejected: one call serves both, so these were hypothetical seams.
- **A Go fake provider for fault tests.** Rejected: it bypasses the timeout, kill and parse code under test. Faults are injected with a stub executable instead.
- **A loopback provider that strips tools.** Rejected: it approaches the "unauthorized API proxy" that Spec §4 prohibits.

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-external-seams/).
