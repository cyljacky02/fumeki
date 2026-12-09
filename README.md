# fumeki — MailOps

A standalone, local, Live-first MailOps product. It reads the operator's existing Outlook mailbox through delegated read-only Graph access. Mail is turned into independent Mail Cases, which are assigned to owners. Replies and SLA are tracked. The system learns from human-verified annotations through a governed decision engine (EDE).

## Where things live

| What | Where |
|---|---|
| Implementation specification (approved v1.0) | Issue [#2](https://github.com/cyljacky02/fumeki/issues/2) (pinned) |
| Wayfinder map and decision tickets | Issue [#1](https://github.com/cyljacky02/fumeki/issues/1) → #3–#18 (label `wayfinder:*`) |
| Architecture council (2026-12-09) | Issue [#19](https://github.com/cyljacky02/fumeki/issues/19); panel reports on branch `arch-council` |
| Domain vocabulary | [GLOSSARY.md](GLOSSARY.md) |
| Architecture decisions | [docs/adr/](docs/adr/) |
| Owner decisions | [docs/agents/decisions.md](docs/agents/decisions.md) |
| Research notes | [research/](research/) |

## Build and run M1

The verified target is macOS arm64. Use Go 1.25 or newer, the macOS command-line tools for Keychain access, and Node 22.12+ for rebuilding the embedded UI.

```sh
npm --prefix ui ci
npm --prefix ui run typecheck
npm --prefix ui run build
CGO_ENABLED=1 go build -o /tmp/mailops ./cmd/mailops
/tmp/mailops doctor
/tmp/mailops serve
```

Open the loopback URL printed by `serve` and enter the local sign-in key from that terminal. Start a new process with the same data directory to verify restart persistence. The default on macOS is `~/Library/Application Support/MailOps`. To use a separate location, pass `-data-dir` on every command. The location must be private and outside a Git repository.

### Connect Graph and Codex

Stop `serve` before running `setup`. Use your tenant-approved Entra public client with delegated `Mail.Read` and device-code sign-in. Sign in as the intended mailbox owner. Setup asks which folders and recent window to observe and can import a JSON System Registry. The Registry page documents the JSON format and supports importing a new revision.

```sh
/tmp/mailops setup -tenant <tenant-id> -client-id <public-client-id>
```

For Codex, install the Codex CLI and sign in normally (`codex login`). MailOps runs the CLI as your OS user. `setup` accepts `-codex-path` (the default is the `codex` found on `PATH`) and an optional `-codex-home` for a dedicated Codex home. A dedicated home keeps your personal Codex configuration, skills and history out of the analysis; sign in there with `CODEX_HOME=<dir> codex login`. Obtain applicable authorization for the real mail you select for Codex.

Codex isolation is **best-effort** until the Formal Release gate (owner decision 2026-12-09, [ADR 0009](docs/adr/0009-best-effort-codex-isolation-until-formal-release.md)). Each analysis gets an empty private working directory, a scrubbed environment, `codex exec --sandbox read-only --ephemeral --ignore-user-config --ignore-rules`, and the mail over stdin. Doctor reports `isolation: false` and lists the residual risks, the main one being that Codex can read files your OS user can read, including the MailOps data directory. Codex also reads system or managed configuration such as `/etc/codex/config.toml`; make sure none adds MCP servers or tools.
Before analyzing real mail, run `mailops doctor -codex-preflight`. It sends one synthetic message through the signed-in `codex exec` path, output schema and parser, and reads no mail. Analysis disables Codex apps, plugins, browser and computer use, hooks, image generation, agent spawning and image viewing. Any item other than reasoning and the final answer, including a tool call, defers the result.

From Setup & Doctor, run bounded intake and wait for it to finish. In Mail Inbox, select an actionable candidate and request analysis. In Review, confirm or correct each proposed issue, explicitly mark a Verified Annotation, and create the Mail Case. Open the case and confirm a matching reply if it addresses that issue. Restart MailOps, sign in again, and reopen the case to verify the saved evidence and history.

The implementation and acceptance status are tracked in issue [#20](https://github.com/cyljacky02/fumeki/issues/20) and [the M1 evidence record](docs/m1-evidence.md).
