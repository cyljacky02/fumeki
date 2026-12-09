# Decision — external seams (candidates 5, 6)

Panel: `gpt-6.2-sol.md`, `claude-fable-5-2.md`. Lead: `lead.md` (written before reading).

## Decided (with evidence)

- **C5: keep the transport + token-source seam; plain `net/http` rather than msgraph-sdk-go for sync.**
  - Both panelists ran Go probes with kiota v1.7.2. Kiota's RetryHandler silently retried an injected 429, so the caller never saw `Retry-After` (fable E1b; GPT saw the same with middleware on). That conflicts with MailSync owning backoff and durable `retry_wait` (Spec §4, T07 Q80).
  - There is one retry owner: MailSync/Jobs.
- **Token faults go through a separate token-source seam (`azcore.TokenCredential`-shaped).**
  - A token-acquisition failure produced zero HTTP requests (fable E1d, GPT probe), so the transport cannot simulate expiry.
- **Transaction abort is a storage failpoint, not an HTTP fault.**
  - A per-connection `TEMP TRIGGER … RAISE(ABORT)` aborts the page transaction with no schema or Go seam (fable E2).
  - Tests must assert rows and checkpoint together: `RAISE(ROLLBACK)` without stopping let the checkpoint advance with zero items (fable hidden problem 6).
- **C5 merge of Evidence: rejected. Use the layer cut.**
  - Both panelists rate claim 5.3 false: Evidence has 6+ non-sync readers (Decision, Case links, UI sanitised HTML, SLA times, Evaluation replay, audited body reads) and non-sync writers (content-fetch jobs, attachments, collision review).
  - Decision:
    - **MailSync** owns the Graph gateway, Mailbox Item + folder membership + metadata source record, checkpoints, gaps and reconciliation.
    - The **page transaction** is MailSync tables + `jobs.EnqueueTx`.
    - **Evidence** owns Logical Email dedup, content, headers and attachments, sanitisation, provenance and as-of reads. Idempotent jobs keyed (item, fingerprint) update it.
  - The layer cut is consistent with T05 Q73: the page transaction holds "必要來源記錄／變更／收錄或待補抓任務"; Evidence Ready is not set until content is present. I checked the Q73 text at T05:54.
- **M1 schema keys (identical under every cut):**
  - Mailbox Item PK = tenant + mailbox + case-sensitive immutable ID;
  - a separate folder-membership table;
  - per-folder checkpoint plus a generation counter (GPT `page.py`: an old writer after rebaseline was rejected);
  - a job idempotency key.
- **The transport stamps `Prefer: IdType="ImmutableId"` on every request and redacts delta links in logs.**
  - The header applies only to its own request (Graph immutable-ID doc, cited by both).
- **The "no mocked Graph" premise was overstated (my brief's error).**
  - Spec §1:18 reads "No **mandatory** … mocked Graph". T05 allows "必要的故障注入". Verified at IMPLEMENTATION-SPEC.md:18.
  - So a small canned upstream for TARGETED A03 identity cases (collision/missing Message-ID, delayed original) is compliant. It must be labelled TARGETED and never counted as LIVE.
- **C6: no separate Generative/Decision provider interfaces.**
  - Decision/EDE expose typed task functions: extract+classify, decide, rule-candidate.
  - These are backed by one provider-neutral private Runner. It handles process execution, timeout with process-group kill, structural schema validation, provenance and a Probe.
  - Semantic and reference validation stays in the Go Policy Gate; durable retry and priority stay in Jobs.
  - The two panelists differ on the public shape (GPT: keep typed capability contracts; fable: one `Run(ctx, Task)`). Typed per-task functions over one runner satisfy T11 Q23 "two capabilities, one call" and T07 Q82 "保留通用 provider seam".
- **The C6 fault seam is the executable path (a stub binary), not a second Go adapter.**
  - Both reports: a Go fake above the runner bypasses the timeout, kill and parse code under test.
  - Fable E3: without process-group kill, `Run()` blocked 4 s past its deadline.
- **Per-request enum of allowed candidate/evidence IDs in the `--output-schema`.** Structural validation then rejects injected IDs (fable E3, GPT runner.py).
- **The Codex CLI version is part of prompt provenance; always use `--ephemeral` and a dedicated `CODEX_HOME`.**
  - About 40 KB of agent context precedes the mail (fable E5).
  - Session files would otherwise persist mail bodies outside MailOps retention (T02 Q66).
- **Mail scheduling: Jobs gets priorities.** Replay and rule generation must not starve intake analysis at concurrency 1 (fable hidden problem 5).

## Escalated (needs owner)

**E1. The Codex runner cannot be made tool-free; how should the isolation guardrail be read?**
- **Fact, independently verified:** openai/codex#58662 was closed NOT_PLANNED on 2026-11-07. The maintainer states `codex exec` with ChatGPT sign-in has *no supported configuration* that guarantees an empty tool list and no tool execution; `apply_patch` stays advertised even with shell tools disabled. I fetched the issue myself.
- Fable E4: the default read-only sandbox let a sandboxed command read a canary file outside cwd. A deny-root permission profile passed via `-c` blocked it. Profiles are beta, and `--sandbox` makes Codex ignore profiles.
- **Conflict:** Spec §4 says "Isolate runner, no DB/Graph credentials or **arbitrary command execution**". A prompt-injected mail could make the model read local files into context.
- **Options:**
  - (a) Define "isolated runner" as OS-enforced isolation: a deny-root profile, or a separate OS user / `sandbox-exec`; an empty per-request workdir; no network for tools; a dedicated `CODEX_HOME`; `--ephemeral`. A `doctor` canary check (`codex sandbox` read of a planted file must fail) gates every start. Residual risk: the model can still invoke tools inside an empty sandbox.
  - (b) A loopback provider that strips tools. **Rejected:** forwarding ChatGPT auth through a local proxy approaches the "unauthorized API proxy" prohibited in Spec §4.
  - (c) Block M1 until upstream offers a tool-free mode. This is not planned upstream.
- **Positions:** fable flags this as the top hidden problem; GPT recommends "actual filesystem and credential isolation and disable command execution". Neither proposes (b) or (c).
- **Recommended default: (a)**, recorded as an accepted residual risk with the canary check as a hard M1 gate.


### E1 follow-up (lead, after council)
- **Verified locally (codex-cli 0.172.0, macOS arm64):**
  - `codex sandbox cat <outside-cwd file>` prints the canary, so the default sandbox can read outside cwd.
  - Wrapping codex in an outer `sandbox-exec` profile blocks the canary for plain processes. It also makes Codex's own sandbox fail: `sandbox-exec: sandbox_apply: Operation not permitted`, because nested seatbelt is not allowed.
  - So "outer seatbelt around Codex" cannot be combined with Codex's own sandbox. Under it, tool commands would fail. That may be acceptable fail-closed behaviour, but it is unverified.
- **Not verifiable here:** `codex exec` returned 401 because Codex is not logged in on this machine. Logging in is an owner action.
- **Revised recommendation for E1(a), in order:**
  1. Run Codex as a separate OS user that has no read permission on the MailOps data directory and credentials. File permissions don't depend on seatbelt nesting.
  2. Alternatively, use Codex's own deny-root permission profile via `-c`. It is beta, and it is unverified whether `exec` honours it.
- **M1 gate:** one authenticated `codex exec` with a synthetic canary prompt (no mail) must report "permission denied" for the data directory. Cost: one model call.

## Dissent and unknowns

- GPT would allow Evidence writes inside the page transaction via transaction-scoped writers. Fable puts Logical Email dedup one job later. Both satisfy Q73. Decided for the layer cut (smaller page transaction, Evidence testable by value); reversible.
- The real 410 / `syncStateNotFound` body shapes are undocumented. Capture them once from the live tenant at M1–M2 and keep them redacted as TARGETED inputs.
- Not verified:
  - whether `-c` permission profiles apply under `codex exec` (only under `codex sandbox`);
  - whether `--output-schema` enforces the strict subset;
  - Windows and Linux sandbox behaviour;
  - azidentity keychain cache needing cgo on macOS (couples to SQLite driver choice and A12).

## Experiments run

- GPT: `page.py`, `move.py` (SQLite WAL), `go test TestGraphTransportSeam` (kiota 1.7.2, azure auth 1.3.1, msgraph core 1.4.1, SDK 1.108.0), `runner.py` shim, `codex exec --help` (0.172.0).
- Fable: E1 fault RoundTripper vs kiota middleware, E2 TEMP TRIGGER abort, E3 runner stub incl. orphan process, E4 `codex sandbox` canary, E5 `codex debug prompt-input`.
- Lead:
  - fetched openai/codex#58662 (confirmed NOT_PLANNED + maintainer statement);
  - `codex exec --help` (confirmed `--output-schema`, `--ephemeral`, `--ignore-user-config`, `-p` profile, `-s`);
  - grep of T05 Q73 and Spec:18.
