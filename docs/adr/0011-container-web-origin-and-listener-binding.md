# Decouple web listener binding from canonical `PublicOrigin` for container networking

MailOps defaults to loopback-only local serving (`127.0.0.1:10971`), but container deployments must bind a non-loopback interface (`0.0.0.0:10971`) while the host browser connects to a published loopback port (`http://127.0.0.1:10971`) or a TLS reverse proxy (`https://mailops.internal`). We replace `web.New(db, host)` with `web.New(db, web.Config{BoundAddr, PublicOrigin, LoginKey})` and enforce:

- **Zero-config loopback default:** When `BoundAddr` is loopback (`127.0.0.1` or `::1`) and `PublicOrigin` is omitted, `PublicOrigin` defaults to `"http://" + BoundAddr` with an ephemeral random login key printed to stdout.
- **Explicit public origin on non-loopback bind:** Binding any non-loopback address (`-listen` / `MAILOPS_LISTEN_ADDR`) fails closed unless a single exact canonical `-public-origin` / `MAILOPS_PUBLIC_ORIGIN` (`scheme://host[:port]`, no wildcards, no path/query/fragment/userinfo) is configured.
- **TLS required off-loopback:** Plaintext `http://` is permitted only for loopback hostnames (`127.0.0.1`, `localhost`, `::1`). Any non-loopback `PublicOrigin` must use `https://`, and `web.Server` sets `Cookie.Secure = true` on both login and logout when the scheme is `https`.
- **Zero trust in forwarding headers:** `ServeHTTP` validates `r.Host` (normalizing only the scheme's default port `:443`/`:80`), `Origin`, and `Sec-Fetch-Site` strictly against the configured `PublicOrigin`, ignoring `X-Forwarded-Host` and `X-Forwarded-Proto`.
- **Container login-key confidentiality:** `-login-key-file` / `MAILOPS_LOGIN_KEY_FILE` (auto-probing `$CREDENTIALS_DIRECTORY/mailops_login_key` and `/run/secrets/mailops_login_key` on Linux) loads a high-entropy key (≥ 24 printable non-whitespace chars) and suppresses printing it to stdout. Non-loopback listeners without a key file fail closed unless `-print-login-key` is explicitly passed. `POST /api/v1/session` applies a bounded failure rate throttle (429).

## Considered Options

- **Trusting `X-Forwarded-Host` / `X-Forwarded-Proto`:** Rejected. Any direct client on the container network could spoof the host or downgrade `Cookie.Secure`.
- **Allowing multiple `PublicOrigins` or wildcard patterns:** Rejected. Multiple origins complicate strict `Host`↔`Origin` pairing and make `Cookie.Secure` ambiguous if schemes differ; each MailOps deployment has one canonical browser origin.
- **Always printing the login key to stdout in containers:** Rejected. Container runtimes ship stdout to persistent log aggregators (`docker logs`, Kubernetes node logs).

## Consequences

- `mailops serve` prints the canonical `PublicOrigin` URL rather than `http://0.0.0.0:...` (which Windows browsers reject with `ERR_ADDRESS_INVALID`).
- Reverse proxies forwarding TLS traffic to a container must preserve the public `Host` header (`proxy_set_header Host $http_host;`); mismatched hosts fail closed with `403` and an aggregated denial audit.
