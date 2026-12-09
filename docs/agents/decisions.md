# Owner decisions

Each entry: date, decision, scope, condition for reopening.

## 2026-12-09 — Architecture council escalations E1–E5 (owner: "as recommended")

Source: [architecture council](https://github.com/cyljacky02/fumeki/issues/19); per-group decisions under `council/arch-*/decision.md` on branch `arch-council`.

- **E1 Codex runner isolation.**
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
