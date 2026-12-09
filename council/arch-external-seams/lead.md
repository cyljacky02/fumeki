# Lead position (before reading panel reports) — candidates 5, 6

## C5 MailSync(+Evidence) + transport seam — adopt transport seam (M1/M2); merge Evidence: adopt-modified. Confidence: medium.
- Transport seam: Go http.Client is injectable; msgraph-sdk-go (kiota) accepts a custom http.Client — believed true, needs check. Token: azcore TokenCredential interface is injectable. 410 syncStateNotFound can be injected by rewriting response — semantics of the subsequent re-baseline still hit real Graph, which is the point.
- Evidence merge: write side (identity, dedup, provenance) belongs with sync; read side (Evidence Ready, content/attachment on-demand fetch, sanitized HTML) is consumed by Decision/UI — maybe Evidence stays a module for reads, written only via MailSync. Uncertain.
- Settling experiment: read msgraph-sdk-go / kiota http source for custom client option; check delta 410 docs.

## C6 Codex Runner — adopt; M1. Confidence: high.
- Need to confirm `codex exec` supports JSON-schema output (`--output-schema`?) and sandbox flags; that determines whether schema validation lives in runner or post-hoc.
