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

For Codex, provision a distinct, non-root local runner account with a private, dedicated `CODEX_HOME`. Install Codex in a location executable by that account, sign in to Codex normally as that account, and configure an administrator-approved non-interactive launcher. `setup` accepts `-codex-path`, `-codex-home`, `-runner-user`, and `-runner-uid`. The app uses `/usr/bin/sudo -n -u` for that launcher. Run `doctor` to verify credentials and the isolation canary before analyzing real mail. Analysis stays blocked if the runner cannot demonstrate isolation. Obtain applicable authorization for the real mail you select for Codex.

Your own Codex sign-in (`~/.codex`) is never used by MailOps: it is one of the paths the runner must be unable to read. The isolation canary also requires that the runner cannot read or search your whole OS home, your per-user `TMPDIR`, or the MailOps data directory. Requirements for the runner, all of which need an administrator:

- **Account:** a standard, non-admin account whose primary group is not your group. New macOS users join `staff`, and macOS homes are `drwxr-x---` for `staff`, so a runner in `staff` can traverse your home and Doctor reports BLOCKED. Check with `sudo -u <runner> /bin/ls ~<you>`, which must fail with `Permission denied`.
- **Codex CLI:** installed by an administrator where both accounts can reach it but outside either private home, for example `/usr/local/lib/codex-runner/codex`. MailOps checks the file as your account before launching it as the runner. The default `codex` on your `PATH` usually resolves into `~/.codex/packages` and is rejected. Codex also reads system and managed configuration such as `/etc/codex/config.toml` despite `--ignore-user-config`; make sure none adds MCP servers or tools.
- **`CODEX_HOME`:** a directory owned by the runner with mode `0700`, outside both your home and the MailOps data directory. Sign in as the runner with file-based credentials: `sudo -u <runner> /usr/bin/env HOME=<codex-home> CODEX_HOME=<codex-home> <codex-path> -c 'cli_auth_credentials_store="file"' login --device-auth`.
- **Launcher:** a sudoers rule that lets your account run `/usr/bin/env` as the runner without a password, for example `<you> ALL=(<runner>) NOPASSWD:NOLOG_INPUT:NOLOG_OUTPUT: /usr/bin/env`. `NOLOG_INPUT`/`NOLOG_OUTPUT` keep sudo I/O logging, if enabled by policy, from recording prompts that contain mail. MailOps starts the launcher in its own session, without your terminal, so sudo's default `use_pty` should not apply. If Doctor still reports `launcher could not prove runner identity, data isolation and process group`, add `Defaults!/usr/bin/env !use_pty` for that rule.

Before analyzing real mail, run `mailops doctor -codex-preflight`. It sends one synthetic message through the real launcher, canary, signed-in `codex exec` flags, output schema and parser, and reads no mail. Analysis disables Codex apps, plugins, browser and computer use, hooks, image generation, agent spawning and image viewing. Any item other than reasoning and the final answer, including a tool call, defers the result. The Codex deny-root permission-profile fallback stays disabled (Doctor reports `fallback: disabled`).

From Setup & Doctor, run bounded intake and wait for it to finish. In Mail Inbox, select an actionable candidate and request analysis. In Review, confirm or correct each proposed issue, explicitly mark a Verified Annotation, and create the Mail Case. Open the case and confirm a matching reply if it addresses that issue. Restart MailOps, sign in again, and reopen the case to verify the saved evidence and history.

The implementation and acceptance status are tracked in issue [#20](https://github.com/cyljacky02/fumeki/issues/20) and [the M1 evidence record](docs/m1-evidence.md).
