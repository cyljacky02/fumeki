# Graph sync over plain net/http with transport and token-source seams

MailSync talks to Graph over plain `net/http`, not msgraph-sdk-go/kiota. Kiota's default retry middleware silently retried an injected 429, so the caller never saw `Retry-After`. That would hide backoff from MailSync and break durable `retry_wait`.

There are two seams:

- **The HTTP transport.** It stamps `Prefer: IdType="ImmutableId"` on every request, redacts delta links from logs, and enforces the read-only egress guard. The fault-injection layer wraps the real transport.
- **The token source.** Token failures never reach the transport.

Transaction aborts are injected at storage (a per-connection TEMP TRIGGER). A small canned upstream for TARGETED identity cases is allowed: Spec §1 says no *mandatory* mocked Graph. Such cases are never counted as LIVE.

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-external-seams/).
