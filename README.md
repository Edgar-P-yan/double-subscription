# double-subscription

Self-hosted Go subscription transformer for Happ/Xray. Standard library
only. No traffic proxy runs on this server: it fetches and transforms subscription
documents; the resulting clients carry the actual VPN traffic.

## Subscription URL

```text
https://double.freemerightnow.com/netherlands/https://provider.example/subscription/token?key=value
https://double.freemerightnow.com/netherlands/provider.example/subscription/token?key=value
https://double.freemerightnow.com/netherlands-socks/provider.example/subscription/token?key=value
https://double.freemerightnow.com/netherlands-timeweb-socks/provider.example/subscription/token?key=value
```

Append the original subscription **as-is**, not URL-encoded as a whole. Preserve
its existing `%` escapes and query string. Do not append a fragment (`#...`): HTTP
clients never send fragments. Available exit selectors:

| Selector | Second hop for other originally proxied traffic |
| --- | --- |
| `netherlands` | Netherlands VLESS/REALITY on the main VPS |
| `netherlands-socks` | Main VPS's existing authenticated Mixed/SOCKS inbound |
| `netherlands-timeweb-socks` | Independent authenticated Timeweb 3proxy on TCP 5434, directly after the paid relay |

The Timeweb option does **not** traverse the main VPS or use Amnezia's TCP 5433.
The independent 5434 relay accepts any source IP with its existing username/password;
its former source-IP whitelist was removed at the owner's request on 2026-11-12.
All selectors accept public HTTPS subscriptions without subscription authorization
and preserve paid exits for YouTube/Telegram. A selector is available only when
its private exit is configured.
Import the selected URL
once into Happ and refresh normally; every successful refresh fetches the current
upstream list and transforms **every** connection. There is no shared device cache.

Subscription titles and per-connection remarks preserve the original name and add
` + <selected exit> · YouTube/Telegram paid`. The `Profile-Title` header is UTF-8
base64-encoded, supporting original plain/base64 and Unicode names. The fallback
name is `Subscription`, never a bearer URL. Client UI length limits may truncate
the displayed title, but the returned title identifies the selected exit/routing.

The root and unknown routes return generic 404 responses with no route examples;
health and admin endpoints are not publicly accessible. Knowing a route is not
authentication: subscription authorization is deliberately disabled. The public
fetch safety controls below do not protect the configured exit credential from
someone who knows a route and supplies a supported public subscription.

### Versioned hop URLs and connection filters

The `/v1/` format is an alternative to the existing URLs above; legacy URLs keep
their existing behaviour. HOP1 is an upstream subscription and HOP2 is **one
configured personal exit slug**, not a proxy URI, another subscription, or a list
of hops. Available slugs are `netherlands`, `netherlands-socks` and
`netherlands-timeweb-socks`, when their private exits are configured.

```text
https://double.freemerightnow.com/v1/HOP2/netherlands-socks/HOP1/https://provider.example/sub/token?format=xray&key=demo

https://double.freemerightnow.com/v1/select=EU*/HOP2/netherlands-socks/HOP1/https://provider.example/sub/token?format=xray&key=demo

https://double.freemerightnow.com/v1/select=EU*/HOP1/https://provider.example/sub/token?format=xray&key=demo/HOP2/netherlands-socks

https://double.freemerightnow.com/v1/deselect=US*/HOP2/netherlands-socks/HOP1/https://provider.example/sub/token?format=xray&key=demo

https://double.freemerightnow.com/v1/select=EU*/deselect=*West/HOP2/netherlands-socks/HOP1/https://provider.example/sub/token?format=xray&key=demo

https://double.freemerightnow.com/v1/socksinbound=21080/httpinbound=21081/HOP2/netherlands-socks/HOP1/https://provider.example/sub/token?format=xray&key=demo
```

The provider domains/tokens in these examples are placeholders. Syntax:

```text
/v1/[select=<pattern>/][deselect=<pattern>/][socksinbound=<port>/][httpinbound=<port>/]HOP2/<exit-slug>/HOP1/<subscription-url>
/v1/[select=<pattern>/][deselect=<pattern>/][socksinbound=<port>/][httpinbound=<port>/]HOP1/<subscription-url>/HOP2/<exit-slug>
```

- Options are slash-separated segments **before the first hop marker**. `select`,
  `deselect`, `socksinbound` and `httpinbound` are optional and may be combined
  in any order, each at most once. Omit all of them to transform all entries with
  provider inbound ports. Unknown, repeated or empty options are rejected.
- Both case-sensitive `/HOP1/` and `/HOP2/` markers must occur exactly once, in
  either order. Each payload ends at the next hop marker or the end of the raw
  request target, **even after `?`**. No outer query parameters are parsed.
- All literal `/HOP<number>/` sequences are reserved delimiters, including those
  inside a provider path/query. Extra/unsupported hops are rejected for now.
  Existing escaped sequences such as `%2FHOP2%2F` remain untouched source data.
  Do not rewrite a signed provider URL to work around a delimiter collision.
- The source retains its own `?`, `&`, `+` and `%XX` sequences without encoding
  the whole URL. As in legacy routes, `https://` may be omitted. HTTPS/443,
  certificate verification, SSRF protection and all fetch limits still apply.
- Both filters match the original connection name: `remarks` for a full JSON entry,
  or the decoded `#name` of a supported proxy link. Matching is case-sensitive, over the
  **whole name**, before the generated exit suffix is added.
- `select` includes matching entries; `deselect` excludes matching entries.
  When both are present, keep entries matching `select` but not `deselect`:
  **exclusion wins**, independent of option order. For example,
  `select=EU*/deselect=*West` keeps `EU East`, not `EU West` or `USA`.
  A `deselect` pattern matching nothing leaves the included entries unchanged.
- Only `*` is special: it matches zero or more characters, including `/`.
  `select=EU` is exact; `select=EU*` is a prefix; `select=*EU*` is a substring.
  `?`, brackets and regexp syntax are literal, not additional wildcards.
- Percent-decode the pattern **once**; `+` stays `+`. Use `%20` for a space,
  `%2F` for a slash in the pattern and `%23` for a literal `#`. A raw `#` starts
  the outer URL fragment and is never sent to the server. Patterns are limited to
  1024 UTF-8 bytes; invalid UTF-8 and control characters are rejected.
- Keep source order and all matching entries, including duplicate names. A full
  profile with multiple provider outbounds/balancers stays one entry: selection
  does not filter its internal outbounds. If no entries remain after both filters,
  return 422, never an empty subscription or an automatic fallback to unfiltered output.
- The entire input is parsed and checked against input/count limits first;
  malformed or unsupported URI entries still fail the response even if they
  would not match. Only selected full JSON entries are composed; any conversion
  failure among those entries fails the whole response.
- `socksinbound=<port>` and `httpinbound=<port>` override the listen port of
  every application inbound with protocol `socks`/`http` in the transformed
  output, in every returned entry. The value must be plain decimal digits
  1–65535, unescaped. Entries with **no matching inbound are left unchanged**;
  the option never creates an inbound, and other inbound protocols, generated
  internal loopback hops, listen addresses and routing are untouched. Omit an
  option to keep the provider port. Both options may be combined with each other
  and with `select`/`deselect` in any order. Clients must listen on the chosen
  ports after import; this only rewrites configuration values.

These options control connection selection and application inbound ports. Existing direct/block rules,
YouTube/Telegram paid exits, second-hop routing and DNS adaptation are unchanged.
It does not add arbitrary protocol/URI parsing or merge two subscription policies.
Subscription URLs contain secrets; the new format does not make them public-safe.

### Routing

- Originally proxied **YouTube and Telegram** traffic exits through the connection's
  original paid relay or balancer. Telegram includes IPv4/IPv6 MTProto ranges.
- Other originally proxied traffic takes **paid relay → selected exit → internet**.
- Original direct/block rules, order, conditions, outbounds, fallback behaviour,
  balancers, DNS, FakeDNS and observatories are preserved. Classification happens
  **after** the original policy selects a paid path; exceptions cannot override an
  explicit original bypass/block.
- Happ's virtual DNS `240.1.1.1:53` is intercepted locally by Xray's DNS outbound.
- When the provider's unrestricted paid catch-all is scoped to a SOCKS/HTTP
  inbound, otherwise-untagged internal DNS reenters that application's original
  policy through a unique internal tag and loopback outbound. This retains the
  original balancer and earlier direct/block rules rather than falling back to the
  first outbound. Resolver identities are unchanged. Explicit global/per-resolver
  DNS tags, scripts and DNS redirects are not overridden; restricted rules are not
  used to infer a DNS policy. The DNS tag must not equal the actual application
  inbound tag: that triggers Xray's DNS self-loop prevention.
- Each output entry is a full Xray JSON configuration. Happ passes these through
  to Xray; app-level routing UI settings do not override the generated JSON.

### TCP-compatible SOCKS profiles

The main Mixed/SOCKS inbound is TCP-only. The generated SOCKS profiles retain
TCP-compatible DNS settings: ordinary UDP
resolver addresses become routed `tcp://` addresses using the **same resolver IPs,
ports, matching conditions and FakeDNS settings**. Existing DoH/TCP/local-mode
resolvers remain unchanged. Originally proxied UDP/53 is handled by the client DNS
adapter; explicit original DNS bypass/block decisions still win. YouTube/Telegram
UDP still follows the original paid route. The independent Timeweb 3proxy itself
supports authenticated TCP and UDP, verified from both the main VPS and another
VPS; this does not establish arbitrary end-to-end UDP support for every generated
paid-relay chain. The existing TCP-compatible profile behaviour is retained.

Standard SOCKS5 is **not encrypted** between the paid relay and the SOCKS endpoint,
including SOCKS authentication. The paid first hop is encrypted, but does not make
this next leg TLS. Destination HTTPS still protects application content. Use the
REALITY option when encryption of that second leg is required.

### Provider compatibility: Quattro

Offline Xray validation alone does not prove traffic delivery. In isolated tests
of the supplied Quattro export, the paid relays redirected TLS destinations by
SNI even when an IP was explicitly requested. The nested Netherlands REALITY
connection therefore received the SNI site's real certificate instead of reaching
the exit; direct Netherlands REALITY worked with exactly the same credentials.
The `/netherlands/` selector remains REALITY and is **not** silently replaced with
SOCKS. Do not change REALITY credentials or disable certificate verification to
work around this path behaviour.

Both `/netherlands-socks/` and `/netherlands-timeweb-socks/` passed isolated HTTPS,
paid-only YouTube/Telegram-equivalent exit checks and real DNS checks with the
provider's original balancer intact, after the internal DNS policy fix above.
Use one of those selectors for this Quattro export, accepting the unencrypted
SOCKS-leg limitation. This does not prove compatibility with every provider relay
or a refreshed subscription; refresh/import remains a separate client check.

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
  TLS/REALITY. TLS `pcs` certificate SHA-256 pins (hex/OpenSSL colon format,
  optionally comma-separated) and `vcn` certificate verification names are
  preserved in Xray TLS settings. Malformed pins and repeated parameters fail.
- Plain/base64 `hysteria2://` / `hy2://` URI lists, including mixed VLESS/Hysteria2
  inputs: preserve authentication, endpoint, SNI, ALPN, verification flags and
  certificate pins (`pcs` / `pinSHA256`). Unsupported obfuscation, port hopping or
  other parameters fail rather than being silently removed.
- Output is **always a JSON array**, including a one-entry subscription.
- Without filters, every entry must convert; no nodes are silently skipped.
  With explicit selection, the parsing/selected-entry atomicity rules above apply.
  No partial conversion is published. Maximum 512 input connections, 8 MiB upstream.
- Raw links with separate Happ routing metadata are rejected: export full Xray
  JSON so the existing provider rules are not silently lost. For full JSON,
  provider routing/geofile metadata is returned unchanged.
- Lua routing, mixed proxy/bypass balancers, already-transformed configs, and
  encrypted `happ://crypt...` imports are rejected. There is no third-party converter.
- Domain matching cannot recognize arbitrary third-party Telegram MTProxy servers
  outside Telegram's published networks/domains. Existing streams need reconnecting
  before a routing change applies.

Output remains full **Xray JSON**, not native sing-box/Hiddify configuration.
Removing an input-format error does not verify a client's import, routing or
two-hop behaviour. Hiddify import preservation is not established by this change.
Upstream entries explicitly requiring insecure TLS without a pin are retained
as supplied; recent Xray cores may reject that removed setting. They are not
silently dropped, assigned an invented certificate pin or rewritten to bypass
verification differently.

## Security and privacy

This endpoint returns credentials, including the selected exit credential.
**There is no subscription URL/host allowlist or authentication.** Anyone knowing
a valid route can supply a supported public subscription and obtain the configured
exit credential. This is the owner's explicitly requested public access policy;
a hidden home page is not access control.

Treat provider subscription URLs like passwords. HTTPS protects them in transit, **not** from
clipboard history, screenshots, browser history or the devices it is imported on.
The VPS operator necessarily handles the provider token and device headers in memory.

Any public HTTPS subscription can be transformed without registration or
configuration changes. Legacy `allowed_hosts` and `allowed_source_sha256` config
fields are accepted but **ignored** for upgrade compatibility; remove them from
old files to avoid implying restrictions that no longer exist.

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

bin/double -transform -exit private/netherlands.json \
  -exit-socks private/netherlands-socks.json -node netherlands-socks \
  < private/provider.json > private/result-socks.json
```

Validate each output entry using the Xray version embedded in Happ, not a different
core. Unit/HTTP tests cover routing, bypass/block precedence, native Telegram IPs,
multi-entry subscriptions, implicit fallback, HWID isolation, raw URL/query handling,
atomic failure, SSRF/DNS rebinding, redirects, rate/concurrency limits and privacy.
Tests use synthetic credentials only. HTTP/fetch tests use internal test seams;
only a real provider refresh and client traffic test prove live compatibility.
Authorization-removal tests use mocked origins and synthetic subscription data;
they do not fetch a user's subscription.

## Operations

See [deploy/README.md](deploy/README.md) for installation, allowlist updates,
versioned releases, TLS renewal and rollback. `/healthz` is a **loopback-only**
liveness response, blocked by public Nginx; it does not fetch or prove the paid
subscription works. There is no public service information/home page.

### Structured logging

Configure `logging` in the private service JSON, then restart the process:

```json
{
  "listen": "127.0.0.1:8090",
  "logging": {
    "output": "file",
    "level": "debug",
    "file": "/var/log/double/service.jsonl",
    "max_size_mb": 10,
    "max_backups": 5,
    "max_age_days": 7
  }
}
```

- `output`: `stdout` (default) or `file`. Both emit one structured JSON event per
  line, including timestamp and severity. For stdout, omit `file`.
- `level`: `debug`, `info` (default), `warn` or `error`.
- File rotation happens before a write would exceed `max_size_mb` (default 10,
  range 1–1024). Whole records stay intact; oversized records are rejected.
- `max_backups`: 1–100, default 5. Archives are `<file>.1` (newest) through
  `<file>.N`; active file plus archives use at most `(N+1) * max_size_mb` for files
  created within these limits. `max_age_days`: 0–3650, default 0 (no age pruning).
  Expired archives and excess backups are pruned at startup and size rotation.
- Existing logs are appended, not truncated on restart. Files are mode 0600.
  Pre-create a private writable parent directory: the application does not create
  parent directories. The supplied systemd unit uses `LogsDirectory=double`,
  mode 0700, compatible with its `DynamicUser`/read-only filesystem sandbox.
- Use a single process per file; do not also run external logrotate on that path.
  Stdout is **not** rotated by the application: configure journald/container
  retention instead. No machine-wide journal settings are changed by this project.
- Invalid logging configuration or an inaccessible file fails startup. Runtime
  write failures emit a one-time static warning to stderr, not the failed entry.

Info logs record request completion; debug also records request start, upstream
completion and successful transformation. Successful health/status checks are
debug-only. Failures include the precise static conversion reason or safe
upstream failure category, upstream HTTP status, processing stage and timings.
For example, upstream HTTP 429 is distinguishable from local rate limiting and
from a converter 422. Each request gets a new `X-Request-Id` response header,
correlated across its events; supplied request IDs are not trusted.

Logs include API version, configured exit slug, method, heuristic client family
(`hiddify`, `happ`, etc.), HWID **presence only**, filter-presence flags, byte/count
totals and durations. **They never include URLs/paths, subscription tokens,
source/client IPs, raw User-Agent or other headers, HWIDs, connection names,
filter patterns, request/response bodies, raw network errors or panic values.**
Conversion reasons come only from the transformer's fixed, input-free errors.
Keep log directories/backups private even with these restrictions.

For file mode, follow `sudo tail -F /var/log/double/service.jsonl`. For stdout
under systemd, use `sudo journalctl -u double -f -o cat`. Configuration is loaded
at startup, not hot-reloaded. `-check` validates settings without opening a sink;
`-transform` keeps stdout exclusively for the generated subscription.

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
