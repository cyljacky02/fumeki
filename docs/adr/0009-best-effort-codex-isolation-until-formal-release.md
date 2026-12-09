# Best-effort Codex isolation until the Formal Release gate

Status: accepted 2026-12-09. Supersedes the isolation part of ADR 0003 and owner decision E1 (see `docs/agents/decisions.md`).

The hosting environment for Formal Release is undecided (Windows, Linux, containers or managed hosting). macOS is only the development environment. The E1 mechanism (a separate OS user behind `sudo`, a fail-closed canary, and a deny-root profile fallback) depended on one platform and would have blocked M1 on machine administration rather than on the product workflow.

Until Formal Release, the Codex runner runs the CLI directly as the MailOps OS user with platform-independent, least-privilege controls:

- a private per-run directory with an empty working directory, deleted afterwards;
- mail sent only over stdin, with only the content the analysis needs;
- a scrubbed environment (`PATH`, `LANG`, `HOME`, a per-run `TMPDIR`, and an optional dedicated `CODEX_HOME`);
- `codex exec --sandbox read-only --ephemeral --ignore-user-config --ignore-rules`, with web search and out-of-sandbox tool features disabled;
- an allowlist of output events (reasoning and the final answer only), structural schema and ID validation, and the Go Policy Gate;
- its own session and process group, with a kill on timeout or cancellation, and bounded output.

Doctor reports `mechanism: best-effort`, `isolation: false` and the residual risks:

- Codex can read whatever the MailOps OS user can read, including the data directory.
- Model tools inside the read-only sandbox remain available.
- Detached Codex helpers survive a timeout kill.

Analysis is gated on a usable, signed-in CLI, not on isolation. `doctor -codex-preflight` exercises the real path with synthetic input.

## Consequences

- The `sudo` launcher, UID checks, canary trampoline, protected-path list and launcher signalling were removed. They remain in Git history (`6197272` and earlier) and in the M1 review as deferred work.
- Formal Release must choose an isolation design for the actual host and verify it mandatorily before real use beyond development and authorised internal evaluation.

## Considered Options

- **Keep the separate OS user as optional.** Rejected for now: it is Unix- and `sudo`-specific, needs administrator setup, and would add a code path no deployment target has chosen.
- **Codex deny-root permission profile.** Rejected: on macOS it admitted a readable shared-temp canary (M1 ledger, 2026-12-09), and it is a platform-specific seatbelt configuration.
