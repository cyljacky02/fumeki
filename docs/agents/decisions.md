# Owner decisions

Each entry: date, decision, scope, condition for reopening.

## 2026-12-09 — Architecture council escalations E1–E5 (owner: "as recommended")

Source: [architecture council](https://github.com/cyljacky02/fumeki/issues/19); per-group decisions under `council/arch-*/decision.md` on branch `arch-council`.

- **E1 Codex runner isolation.** *Superseded on 2026-12-09 by "E1 deferred to the Formal Release gate" below. Kept for history.*
  - **Decision:** "isolated runner" (Spec §4) is satisfied by OS-enforced isolation:
    - Codex runs as a separate OS user with no read access to the MailOps data directory or credentials. The fallback is Codex's own deny-root permission profile.
    - Each request gets an empty working directory, a dedicated `CODEX_HOME` and `--ephemeral`.
    - A doctor canary check must report "denied" before any analysis starts, and the system fails closed otherwise.
    - The owner accepts the residual risk that the model can invoke tools inside the empty sandbox.
  - **Scope:** POC/MVP local runtime.
  - **Reopen if:**
    - the canary check cannot be made to fail closed on the target OS; or
    - Codex ships a supported tool-free mode; or
    - the Production gate requires stronger isolation.
- **E2 Breach wording.**
  - **Decision:** the UI shows "逾期未觀測回覆" (overdue, no observed reply) rather than "SLA 違約" until the M1 reply-visibility probe shows that most replies are observable within the observation boundary.
  - **Scope:** UI, reports and reminders.
  - **Reopen:** after the M1 probe result, or when a dedicated tracking mailbox exists.
- **E3 SLA semantics.** Recommended defaults are adopted:
  1. A pause suppresses routine reminders and sends one reminder at the review date.
  2. On reopen, the follow-up is anchored at the triggering mail's event time if one exists, otherwise at the operation time.
  3. On merge, the source case's open obligations close as "merged" without erasing breaches.
  4. A priority change that fixes an initial misclassification is a correction; otherwise it is an approved deadline change.
  5. Non-mail progress recorded by a human with a reason counts as meaningful progress.
  6. In "resolved pending closure" there is no follow-up obligation, only closure reminders.
  7. A case closed without any response is recorded as "closed without response": neither met nor breached.
  - **Scope:** the M4 Trial SLA Policy.
  - **Reopen if:** live use or a formal SLA policy contradicts any item.
- **E4 MVP reply-link automation.**
  - **Decision:** a unique match from validated reply headers/references may be applied as a provisional judgement (暫定判斷: source=rule, unconfirmed). It is shown in the review queue and the human can confirm or undo it. All other links stay review-only.
  - **Scope:** M3+ Live MVP. The schema columns are reserved in M1.
  - **Reopen if:** live review shows wrong provisional links, or there is any automation-qualification decision.
- **E5 GLOSSARY Shadow wording.**
  - **Decision:**
    - "正式" means Production / formal external effects.
    - New terms: 影子規則集 (Shadow Rule Set), 擬自動處置 (Would-auto Disposition), 暫定判斷 (Provisional Judgement), 決策基準 (Decision Basis), 逾期未觀測回覆.
    - The 追蹤暫停 (Tracking Pause) definition is sharpened.
  - **Scope:** GLOSSARY.md.
  - **Reopen if:** new usage conflicts with these terms.

## 2026-12-09 — E1 deferred to the Formal Release gate (supersedes E1)

Source: owner decision update "E1 Deferral and Implementation Scope Override", 2026-12-09, given after the M1 engineering review of PR #21.

- **Decision:**
  - Mandatory platform-specific Codex runner isolation (E1: separate OS user, deny-root fallback, fail-closed canary) is deferred to the Formal Release gate. The final hosting environment is undecided (Windows, Linux, containers or managed hosting). macOS is only the development environment.
  - Until Formal Release, the runner uses best-effort, least-privilege execution: an empty private working directory, ephemeral execution, minimised input over stdin, a scrubbed environment, Codex's read-only sandbox, disabled out-of-sandbox tool features, and timeout, cancellation and failure handling.
  - Actual isolation limits are reported as documented residual risks, never as a pass and never as a development blocker on their own.
  - The owner accepts the documented residual isolation risk during development and authorised internal evaluation. Complete isolation is not guaranteed.
  - Do not build macOS-specific isolation beyond what local development needs. Do not build Windows, Linux or container isolation adapters yet.
  - This decision does not authorise unrelated data access or override organisational data-handling policy.
- **Consequences:**
  - M1 acceptance (A01, POC restart) validates the product workflow: real Outlook mail → durable evidence → real Codex analysis → human review → Mail Case → Verified Annotation → Observed Reply → durable restart. Incomplete isolation alone does not block it.
  - E1-related review findings and tests are reclassified as **DEFERRED — Formal Release Gate**. See ADR 0009 and `docs/m1-review.md`.
- **Scope:** all milestones before the Formal Release gate.
- **Reopen:**
  - when the hosting environment is chosen; or
  - at the Formal Release gate, where the isolation design and its mandatory verification must be decided; or
  - if a data-handling policy requires stronger isolation for a specific use.

## 2026-12-09 — Cross-platform deployment targets: Windows, Linux and containers (partly supersedes E1 deferral scope)

Source: owner requirement stated 2026-12-09 (captured in the cross-platform architecture review handoff).

- **Decision:**
  - macOS is the development environment only; it remains supported for local development.
  - Test environments will be Windows or Linux.
  - Deployment must support **Windows, Linux and containerised** environments at the same time from the same product codebase.
  - All macOS/Unix-only product mechanisms (instance lock, private data directory and file hardening, Graph credential storage, Codex runner process control/environment, web listener/origin binding, and cross-platform tests) must be redesigned behind clean seams with real adapters for Windows, Linux and containers, without weakening security invariants.
  - Partly supersedes the 2026-12-09 E1 deferral's "hosting environment is undecided" premise for product portability.
  - **Codex isolation stays deferred (owner confirmed 2026-12-09):** E1 (OS/container Codex runner isolation) remains deferred to the Formal Release gate. Keep ADR 0009's best-effort, least-privilege controls and make them cross-platform across Windows, Linux, containers, and macOS dev.
  - **LIVE A01 test OS (owner confirmed 2026-12-09):** Windows will run LIVE A01 acceptance (not macOS).
- **Scope:** all product code, tests, build/packaging instructions, CI/verification evidence, and M1+ milestones.
- **Reopen if:**
  - a target platform is formally dropped or a new target platform is added; or
  - organisational hosting standards constrain the supported runtime (e.g., managed cloud only or mandatory container-only deployment).

## 2026-12-11 — Windows Classic Outlook COM read-only mail source for Local POC (complements Graph)

Source: owner live verification and approval on 2026-12-11, following `research/outlook-without-custom-entra-app.md` (`24adb31`).

- **Live observations (non-sensitive):**
  - `Connect-MgGraph -Scopes 'Mail.Read'` (Microsoft Graph Command Line Tools) was **BLOCKED** by tenant Admin Consent ("Need admin approval"). Candidate B (PowerShell Graph SDK adapter) is therefore not built, and no client ID spoofing or token scraping is used.
  - Windows Classic Outlook COM read-only spike **PASSED** without triggering Object Model Guard: 1 Store / 1 Account, `BodyReadOk=True` and `SenderReadOk=True` in both Inbox and Sent Items, `HasMsgId=True` and `HasHeaders=True` in both Inbox and Sent Items, and `HasInReplyTo`/`HasReferences` present in Inbox.
- **Decision:**
  - Add a Windows-only, strictly read-only **Classic Outlook COM** adapter behind a narrow `mailsync.MailSource` seam (`mailops setup -source outlook-com`), coexisting with the existing Graph OAuth/`net/http` adapter (`-source graph`, ADR 0005).
  - Do **not** remove or weaken the Graph adapter; Linux, containers, and future IT-approved Graph deployments continue to use Graph.
  - Do **not** introduce Power Automate cloud infrastructure in M1.
  - **Acceptance honesty:** Evidence collected through Classic Outlook COM is recorded as **Local Classic Outlook POC**; original Spec #2 Live Graph acceptance remains **BLOCKED** until an IT-approved `Mail.Read` Graph app is available.
- **Scope:** M1+ Windows local POC/MVP runtime (`internal/mailsync`, `internal/app`, `cmd/mailops`, `ui/src/setup.tsx`).
- **Reopen if:**
  - IT approves a delegated `Mail.Read` Entra public client app (making Graph usable on Windows too); or
  - Classic Outlook is retired/disabled in favour of New Outlook for Windows (which does not support OOM/COM); or
  - organisational policy restricts desktop COM automation.

## 2026-12-15 — M2 P04b body-only edit detection (owner: "as recommended" — option 2)

Source: M2 acceptance review on PR #23 (`docs/m2-evidence.md`, P04b).

- **Decision:** Adopt option 2 (cheap content-change proxies) in the `Mailbox Item` business fingerprint:
  - **Microsoft Graph:** include the SHA-256 hash of `bodyPreview` (never storing raw `bodyPreview` text in SQLite).
  - **Classic Outlook COM:** include `MailItem.Size` (`size`).
  - Both exclude volatile read/unread flags and raw `changeKey`, preserving Story 19 (no redundant Evidence/analysis on read/unread) while detecting body/attachment edits (Stories 20/23) without daily bulk body re-downloads.
- **Residual limit:** An edit strictly after the 255-character `bodyPreview` window on Graph, or a same-byte-length edit on Classic Outlook COM, can still go undetected; accepted as an explicit trade-off against bulk body downloads.
- **Scope:** M2+ `internal/mailsync` business fingerprinting.
- **Reopen if:** Live operation observes missed body edits that matter to cases, or spurious re-fetches from `bodyPreview`/`Size` noise.
