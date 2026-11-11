# double-subscription

Private, self-hosted Go subscription transformer for Happ/Xray. Standard library
only. No traffic proxy runs on this server: it fetches and transforms subscription
documents; the resulting clients carry the actual VPN traffic.

## Subscription URL

```text
https://double.freemerightnow.com/netherlands/https://provider.example/subscription/token?key=value
https://double.freemerightnow.com/netherlands/provider.example/subscription/token?key=value
```

Append the original subscription **as-is**, not URL-encoded as a whole. Preserve
its existing `%` escapes and query string. Do not append a fragment (`#...`): HTTP
clients never send fragments. Only `netherlands` is supported. Import this URL
once into Happ and refresh normally; every successful refresh fetches the current
upstream list and transforms **every** connection. There is no shared device cache.

### Routing

- Originally proxied **YouTube and Telegram** traffic exits through the connection's
  original paid relay or balancer. Telegram includes IPv4/IPv6 MTProto ranges.
- Other originally proxied traffic takes **paid relay → Netherlands → internet**.
- Original direct/block rules, order, conditions, outbounds, fallback behaviour,
  balancers, DNS, FakeDNS and observatories are preserved. Classification happens
  **after** the original policy selects a paid path; exceptions cannot override an
  explicit original bypass/block.
- Happ's virtual DNS `240.1.1.1:53` is intercepted locally by Xray's DNS outbound.
- Each output entry is a full Xray JSON configuration. Happ passes these through
  to Xray; app-level routing UI settings do not override the generated JSON.

### Device-bound subscriptions

Enable **Send HWID** in Happ if your paid provider requires it. The incoming
`User-Agent`, `X-Hwid`, `X-Device-Os`, `X-Ver-Os`, `X-Device-Model`, and
`X-Client-Version` headers are forwarded unchanged. No device identifier is
fabricated, copied between devices, registered by the converter, logged, or cached.
Provider device limits remain in effect. A generic `curl` without HWID can receive
HTTP 422 because the provider returns an unusable placeholder node; that is not a
successful conversion of the actual subscription. Do not guess an HWID to test it.

## Supported inputs and deliberate failures

- Full Xray JSON object or array, including multiple original outbounds/balancers.
- Plain/base64 VLESS URI lists: TCP/RAW, WebSocket, HTTPUpgrade, gRPC, XHTTP;
  TLS/REALITY. Unknown URI settings fail rather than being silently removed.
- Output is **always a JSON array**, including a one-entry subscription.
- Any bad/unsupported entry fails the **whole response**; no nodes are skipped and
  no partial subscription is published. Maximum 512 connections, 8 MiB upstream.
- Raw links with separate Happ routing metadata are rejected: export full Xray
  JSON so the existing provider rules are not silently lost. For full JSON,
  provider routing/geofile metadata is returned unchanged.
- Lua routing, mixed proxy/bypass balancers, already-transformed configs, and
  encrypted `happ://crypt...` imports are rejected. There is no third-party converter.
- Domain matching cannot recognize arbitrary third-party Telegram MTProxy servers
  outside Telegram's published networks/domains. Existing streams need reconnecting
  before a routing change applies.

## Security and privacy

This endpoint returns credentials, including the Netherlands exit credential.
Treat its full URL like a password. HTTPS protects it in transit, **not** from
clipboard history, screenshots, browser history or the devices it is imported on.
The VPS operator necessarily handles the provider token and device headers in memory.

Production requires an **exact source-URL SHA-256 allowlist** and an exact upstream
hostname allowlist. Arbitrary subscriptions are not accepted, so the endpoint is
not an open fetch proxy or public distributor of the private exit credential.
Changing the upstream token/query requires an allowlist update. The hash itself
is not a bearer credential; it does not replace secrecy of the source URL.

Upstream fetching permits HTTPS/443 only, validates every DNS answer, blocks
private/special addresses, dials the validated IP (no DNS-rebinding second lookup),
and blocks cross-origin redirects. It never inherits shell proxy variables. TLS
certificates are verified. Timeouts, size/node limits, four concurrent fetches and
a global 60/minute rate limit with burst 10 bound resource use.

Neither application nor Nginx logs request targets, bodies, client IPs or HWIDs.
There is no disk/shared response cache; HTTP responses are `no-store`. Only safe
subscription metadata is returned; upstream cookies/authentication headers are
not relayed. Errors never quote input or transport diagnostics. Secrets live in
root-only files and are supplied to an unprivileged sandboxed systemd process
through `LoadCredential`. No credentials belong in this repository.

## Build and test

Requires the Go version in `go.mod`.

```sh
make check test build
```

`deploy/github-actions-test.yml` is an optional GitHub Actions workflow template.
The provisioning GitHub token has no `workflow` scope, so it is intentionally not
installed under `.github/workflows/`; tests are run locally before releases. To
enable hosted CI, install that template using an account/token with workflow access.

Offline conversion, useful for validating an authorized export without fetching or
starting a VPN (input/output and exit file contain credentials):

```sh
umask 077
bin/double -transform -exit private/netherlands.json < private/provider.json > private/result.json
```

Validate each output entry using the Xray version embedded in Happ, not a different
core. Unit/HTTP tests cover routing, bypass/block precedence, native Telegram IPs,
multi-entry subscriptions, implicit fallback, HWID isolation, raw URL/query handling,
atomic failure, SSRF/DNS rebinding, redirects, rate/concurrency limits and privacy.
Tests use synthetic credentials only. HTTP/fetch tests use internal test seams;
only a real provider refresh and client traffic test prove live compatibility.

## Operations

See [deploy/README.md](deploy/README.md) for installation, allowlist updates,
versioned releases, TLS renewal and rollback. `/healthz` is a public, secret-free
liveness response; it does **not** fetch or prove the paid subscription works.

### Bundled rule data

Snapshot: 2026-11-11. YouTube: 178 explicit patterns from
[v2fly/domain-list-community](https://github.com/v2fly/domain-list-community/blob/master/data/youtube).
Telegram messaging domains come from its
[telegram list](https://github.com/v2fly/domain-list-community/blob/master/data/telegram),
excluding the separate Fragment/TON marketplace/blockchain domains. Telegram IP
networks come from [Telegram's official list](https://core.telegram.org/resources/cidr.txt).
These lists are embedded at build time; review updates and deploy a new release
when they change. No runtime geosite dependency is introduced by the exceptions.

Relevant Happ documentation: [JSON passthrough and subscriptions](https://www.happ.su/main/dev-docs/examples-of-links-and-parameters),
[subscription routing metadata](https://www.happ.su/main/dev-docs/routing).
