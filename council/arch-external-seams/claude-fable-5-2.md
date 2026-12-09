# External seams (candidates 5, 6) — panelist report `claude-fable-5-2`

Scratch: `/tmp/explore-arch-external-seams-fable/`. No Graph call, no login, no model call. Local tools: `go1.27.5`, `codex-cli 0.172.0`, `sqlite3`.

## Bottom line

- **C5: adopt-modified.** Keep the transport + token-source seam (it is real and cheap), but do not merge all of Evidence into MailSync. Cut along the identity layers of tickets/05 Q71: MailSync owns the *Mailbox Item* layer, Evidence keeps the *Logical Email*/content layer. The page transaction then spans MailSync + Jobs only.
- **C6: adopt-modified.** One provider-neutral interface is right; a second *Go* adapter for faults is not needed. Put the fault seam at the process boundary (binary path). The bigger finding is that the isolation requirement cannot be met by `codex exec` flags the proposal assumes.

## Experiments run

| # | What | Path | Result |
|---|---|---|---|
| E1 | Fault `RoundTripper` under plain `net/http` vs under kiota default middleware; failing `azcore.TokenCredential` | `sdk/main.go` | see below |
| E2 | Page tx (items + membership + jobs + checkpoint) aborted by a per-connection `TEMP TRIGGER` | `tx/run.sh` | see below |
| E3 | One Runner, stub executable as fault injector | `runner/main.go`, `runner/fakecodex` | see below |
| E4 | Real `codex sandbox` (no model): can a sandboxed command read a canary outside cwd? | `sbx/` | see below |
| E5 | `codex debug prompt-input` (no model): what precedes the mail in the prompt? | `sbx/pi.json` | see below |

```
E1 (a) plain net/http + fault RT : status=429 Retry-After="2" elapsed=0s upstreamHits=0
   (b) kiota middleware over fault RT: status=200 elapsed=2s layerSeen=2 upstreamHits=1   <- caller never saw 429
       Prefer headers that reached upstream: [odata.maxpagesize=50 IdType="ImmutableId"]
   (d) injected credential error="...refresh token expired; interaction required" credCalls=1 httpHits=0
E2 [abort injected at job insert ] items=0 memberships=0 jobs=0 checkpoint=PAGE1/pages=0
   [abort injected at checkpoint ] items=0 memberships=0 jobs=0 checkpoint=PAGE1/pages=0
   [clean run                    ] items=2 memberships=2 jobs=2 checkpoint=PAGE2/pages=1
   [replay of same page (PAGE1)  ] items=2 memberships=2 jobs=2 checkpoint=PAGE2/pages=1
E3 ok->ok | malformed->malformed | injected->rejected (SYS-999 not in per-request candidate set)
   tooluse->tainted-tool | crash->unavailable | hang->timeout 2s | orphan->timeout 2s
   orphan (no group kill) -> Run() STILL BLOCKED 4s after the 2s deadline
E4 default / :read-only profile : "CANARY mail body + tokens" (read OK); write and network denied
   deny-root profile via -c      : cat: .../datadir/mailops.db: Operation not permitted; workspace input still readable
E5 developer 25933 + 6509 (skills) + 3882 + 1056 + 2400 + 271 chars, user <environment_context> 496 chars, then the prompt
```

The upstream in E1 is a local `httptest` stand-in, not Graph.

---

## Candidate 5 — MailSync absorbs Evidence; seam at HTTP transport + token source

### Claim checks

**5.1 — partly.** The transaction does span three concerns (Spec §4 line 58; tickets/05 Q73 line 54; tickets/07 Q80 line 53). The dichotomy is false on two counts:
- E2 shows the abort is injectable at the transaction itself, whatever the module cut. A `TEMP TRIGGER … RAISE(ABORT)` is per-connection and needs no schema change or Go seam.
- Jobs must join other modules' transactions anyway. Q80 requires analysis results to commit with "冪等鍵、交易與目前證據/案件/政策版本檢查". So an `EnqueueTx(tx, …)` entry point exists regardless, and merging Evidence removes one of two foreign participants, not the cross-module transaction.
- It would hold fully only if Jobs were MailSync-private; Q80 lists content fetch, analysis, SLA and evaluation jobs.

**5.2 — partly.** Compliant: yes. "Enough" and "deterministically": no.
- *Compliance.* Spec §1 line 18 says "No **mandatory** … mocked Graph", which is not a prohibition. tickets/05 line 40 says not to delay for a "完整 Mock Graph" and allows "必要的故障注入"; Q76 (line 57) names 429, 410 and transaction abort. Spec §5 line 71 forbids only passing LIVE by mock. `_common.md`'s "no mocked Graph" is stricter than the primary text; a 30-line canned upstream for TARGETED tests would also comply.
- *SDK allows it.* `khttp.NewCustomTransportWithParentTransport` (kiota-http-go v1.7.2 `pipeline.go:83`), `…AndHttpClient` adapter constructor (`nethttp_request_adapter.go:69`), `msgraphgocore.GetDefaultClient(options, middleware...)` (v1.4.1 `graph_client_factory.go:26`). The auth provider takes any `azcore.TokenCredential` (kiota-authentication-azure-go v1.3.1 `azure_identity_access_token_provider.go:45`). Plain `net/http` trivially allows it.
- *SDK retry hides the fault.* In E1(b) kiota's `RetryHandler` (`retry_handler.go:41-44`: 3 retries, 3 s base, 180 s cap, on 429/503/504) slept and retried. MailSync "owns retry/backoff" (Spec line 57) and durable `retry_wait` (Q80) would never see `Retry-After`.
- *Token expiry is not a transport event.* In E1(d) the credential error surfaced with zero HTTP requests. A transport 401 against a still-valid cached token passes trivially on retry. kiota retries a 401 once, only when `WWW-Authenticate` carries claims (`nethttp_request_adapter.go:192-208`). Adapter 2 as described is transport-only; it needs a fault at the token source too.
- *"Abort mid-transaction" is not an HTTP fault.* It belongs to storage (E2).
- *410 fidelity is unknown.* The delta overview says expired Outlook tokens return "a 40X-series error with error codes such as `syncStateNotFound`"; `410 Gone` + `Location` is described for sync reset. The Graph errors page lists no `syncStateNotFound`. The injected status and body are our guess.
- *Not hermetic.* A wrapper over live Graph needs an interactive login and a changing mailbox, so it cannot run in the "最小 CI" of Q84 (tickets/07 line 57).
- *A03's data cases are out of reach.* "Collision/missing Message-ID, irrelevant metadata revision, delayed original" (Spec line 79) cannot be produced at the transport without rewriting response bodies, which is a mocked Graph in disguise.

**5.3 — false as stated.** Merging loses the separate interface that most callers use.
- Readers that have nothing to do with sync: Decision (Q75 "Codex 只取必要證據"), Case links (R05), UI rendering of sanitised HTML (R03), SLA event times (Q75), Evaluation's decision-time replay (tickets/12 Q56), scope-checked and audited body/attachment reads (tickets/16 Q51–Q52).
- Writers other than sync: content-fetch jobs (Q80), on-demand attachments (R03), human review of identity collisions (Q71 "保留分開、待確認").
- Evidence Ready is defined per judgement (GLOSSARY line 71), so it depends on Decision's needs, not on sync.
- The A03 identity cases are value-level behaviour. With a separate Evidence interface they are plain tests on constructed inputs ("safe isolated inputs", Spec line 69). Merged, they are reachable only through Graph.
- What does hold: the *Mailbox Item* layer (immutable ID, folder membership, change detection) is sync-shaped.

**5.4 — holds, for the Mailbox Item layer only.** The message-delta reference says `@removed` has `"reason": "deleted"` "when an item is deleted **or moved** from the folder". A folder delta therefore cannot tell move from delete; resolving it needs a mailbox-wide lookup by immutable ID plus the other folders' checkpoints (Q74 line 55). The immutable-ID page confirms IDs survive folder moves and that delta links work with both ID formats. None of this needs Logical Email or content inside MailSync.

### Recommendation — adopt-modified

- **MailSync** owns the Graph gateway, Mailbox Item + folder membership + the metadata source record, checkpoints, gaps and reconciliation. A page transaction is MailSync tables plus `jobs.EnqueueTx`.
- **Evidence** owns Logical Email dedup, content/headers/attachments, sanitisation, provenance and as-of reads. It is updated by idempotent jobs keyed on (item, fingerprint), outside the page transaction. It exposes availability facts; "Evidence Ready" is computed where the judgement's needs are known.
- **Seam:** an `http.RoundTripper` chain plus a token source, on plain `net/http` rather than msgraph-sdk-go. The fault layer composes over any base.
- **When:** the schema keys must be fixed at M1 (Mailbox Item PK on tenant + mailbox + case-sensitive immutable ID, separate folder-membership table, per-folder checkpoint, job idempotency key). They are identical under every cut. The package boundary can wait until M2 starts; M1 needs only a list read (Spec line 114 vs 115).

### Alternatives considered

- **Keep §4.** Evidence's write side can be one deep function (apply a page of changes), but the transaction then passes through three modules and reconciliation needs extra queries into Evidence.
- **Full merge (the candidate).** Best locality for the page transaction. Worst interface width: sync control, evidence reads, collision review and content fetch in one interface, and six readers depend on the sync package.
- **Layer cut (recommended).** Transaction spans two modules; Evidence stays testable by value; costs one job hop between page commit and Logical Email dedup.

### Cheapest settling experiment

E1 and E2 are run. Remaining, under one hour at M1 against the real tenant: one read-only GET with a corrupted `$deltatoken` and one with a revoked session, to capture real error bodies; and whether `changeKey` changes on read/unread.

### Confidence — medium

Depends most on: tickets/05 Q73's "必要來源記錄" being satisfied by metadata-only Mailbox Item rows plus jobs, so that Logical Email dedup may lag the page commit by one job.

---

## Candidate 6 — one Codex Runner seam with two adapters

### Claim checks

**6.1 — partly.** Both seams are hypothetical for MVP: one adapter each (tickets/11 Q23–Q24 lines 41–42; Spec line 59). "Fits neither" is overstated. tickets/11 line 48 lists "結構化分類、規則生成及決策" as three uses under the "原 Provider 契約", and tickets/14 line 23 describes rule generation as structured generation. The original split is about output semantics (self-reported confidence versus a dedicated model's probability, tickets/11 "Proposed design"), which survives as a result field, not a second interface.

**6.2 — false on "inconsistent", false on "exactly one".** The wording narrows monotonically over time:
- MAP line 22: "通用 LLM API + Mock".
- tickets/11 line 42: "Mock 僅作必要輔助（非 MVP 前置）"; line 48: no large effort on a Mock adapter.
- tickets/02 line 39: "Mock 僅供必要故障測試"; line 61: "少量…故障注入…必要替代 provider 能力".
- tickets/08 line 85: "不開發不必要的 API/Mock adapter".

The Spec header says later decisions supersede. Together they permit *at most what is necessary*. E3 shows zero Go mock adapters suffice.

**6.3 — partly.** R04, R09, R13, A05 and A07 need no second interface. The proposal as written still loses or misses:
- tickets/07 Q82 "保留通用 provider seam" and the Spec line 121 deliverable "decision-provider … contract documentation". A type named after Codex, or one that exposes JSONL events or sandbox flags, breaks this.
- A scripted adapter that replaces the whole Runner bypasses the timeout, kill and validation code that the tests are meant to cover. E3's last line shows such a bug: without process-group kill, the call blocks past its deadline.
- "Validated output" conflates structural validation with reference validation (Spec line 59 "enum/IDs/types/references").
- Concurrency and backoff are also Jobs' responsibility (Q80).
- R01's probe and Q84's status/version/pause are not expressible as "task → output".
- A05 needs an error taxonomy (timeout, unavailable, malformed, rejected).

### Recommendation — adopt-modified, decide at M1

M1 builds the Runner and needs a provider-call provenance table.
- One consumer-side interface in Decision: `Run(ctx, Task) (Result, error)` and `Probe`. Provider-neutral name; task kinds cover extract, decide and rule candidate.
- One real adapter. The fault seam is the executable path; the stub is ~20 lines of shell.
- Structural validation inside; registry and current-state checks stay in the Policy Gate. Durable retry and priority live in Jobs.
- Run timeout and prompt-injection tests against real Codex as well; the stub says nothing about the model or sandbox.

### Alternatives considered

- **Keep §4's two interfaces.** "Without unnecessary duplicate calls" forces one call to satisfy both, so the split is interface without behaviour.
- **Second Go adapter (the candidate).** Simple for Decision's tests; leaves the real adapter's failure handling untested.
- **Loopback model provider.** Point the real binary at a local Responses endpoint (technique described by a maintainer in openai/codex#58662). Heavier, but also audits exactly what leaves the machine.

### Cheapest settling experiment

E3 and E4 are run. Remaining, under one hour at M1: a real `codex exec` with the deny-root profile, a per-request enum schema, a canary file and an injected instruction; inspect the JSONL for any non-message item.

### Confidence — medium-high on interface shape, low on isolation flags

Depends most on: `codex exec` honouring a `-c`-supplied permission profile the way `codex sandbox` did in E4. Profiles are documented as beta.

---

## Hidden problems

1. **The isolation requirement is not met by default flags.** Spec line 59 requires "no … arbitrary command execution". A maintainer states `codex exec` has no supported tool-free configuration under ChatGPT sign-in (openai/codex#58662, closed not planned; #63447 open). E4 shows the default read-only sandbox lets a command read a file outside cwd. A prompt-injected mail could have the model read the MailOps database into its context, which is egress even if the output is schema-bound (A10). The deny-root profile blocked it, but the permissions page says passing `--sandbox` makes Codex ignore profiles.
2. **MailOps does not control the whole prompt.** E5 shows about 40 KB of agent, skills and multi-agent context before the mail. The CLI version is part of the prompt version for REPLAY. Without `--ephemeral`, session files containing mail bodies persist under `CODEX_HOME`, outside MailOps' retention and backup (tickets/02 Q66).
3. **Immutable-ID header is per request.** The immutable-ID page says it "only applies to the request it is included with". One call path that forgets it silently corrupts identity. Stamp it in the transport (E1 shows it merging with `odata.maxpagesize`); redact delta links for logs (Spec line 61) in the same chain.
4. **Keychain token cache needs cgo on macOS** (azidentity v1.15.0 `TOKEN_CACHING.MD` line 28). This couples to the SQLite driver choice and A12's reproducible build.
5. **Shared concurrency of 1.** Live analysis, rule generation and the AI-only replay of tickets/12 Q59 compete for one slot; a replay can starve intake analysis unless Jobs has priorities.
6. **Continuing after an in-transaction rollback.** My first E2 run used `RAISE(ROLLBACK)` without stopping at the first error: the checkpoint advanced to `PAGE2` with `items=0`. The page-commit test must assert rows and checkpoint together.
7. **Interactions.** Candidate 4's coverage query fits the MailSync cut above. Candidate 2's Decision Basis is the natural home for Evidence Ready.

## Opportunities (information value ÷ cost)

1. Put `codex sandbox` (canary read) and `codex debug prompt-input` into `mailops doctor`: credential-free, no inference, about 10 minutes.
2. Per-request enum of candidate and evidence IDs in the output schema, so structural validation covers ID validity (E3 "injected → rejected").
3. Capture real Graph error bodies once and keep them, redacted, as TARGETED inputs.
4. An operator command that runs the fault transport over live Graph, to produce A05 evidence labelled TARGETED-on-LIVE.
5. Loopback provider egress audit (half a day).

## What I could not check

- Any live Graph behaviour: real 401/410 bodies, `nextLink` lifetime, `changeKey` on read/unread.
- Any real `codex exec` run: whether `--output-schema` enforces the strict schema subset (secondary sources only), whether `-c` profiles apply in `exec`, usage-limit errors.
- The full `msgraph-sdk-go` module (only core, kiota-http and the Azure auth provider were read); Windows and Linux sandboxes.
- I did not append to `.discovery/ledger.jsonl`, because the task limits writes under the repo to this file.
