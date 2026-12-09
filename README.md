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

Status: planning complete; implementation has not started (M1 is next, see spec §7).
