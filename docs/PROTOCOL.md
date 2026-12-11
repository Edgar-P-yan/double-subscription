# Subscription format and behavior

This document describes the HTTP routes and transformation rules. For installation,
see the [README](../README.md) and [deployment guide](../deploy/README.md).

## Routes

The legacy route is `/<exit-slug>/<upstream-subscription-url>`. New deployments
should use `/v1/`, which supports options and either hop order:

```text
/v1/[options/]HOP2/<exit-slug-or-socks-url>/HOP1/<upstream-subscription-url>
/v1/[options/]HOP1/<upstream-subscription-url>/HOP2/<exit-slug-or-socks-url>
```

`HOP1` is one upstream subscription. `HOP2` is either a configured exit slug or a
complete `socks://[user:password@]host:port` URL. The SOCKS URL accepts a DNS
name, IPv4 address, or bracketed IPv6 address and requires port 1–65535.
It rejects paths, queries, and fragments. For example:

```text
http://127.0.0.1:8090/v1/HOP2/my-exit/HOP1/https://provider.example/sub/token?format=xray
http://127.0.0.1:8090/v1/HOP2/socks://user:pass@proxy.example:1080/HOP1/https://provider.example/sub/token
http://127.0.0.1:8090/v1/select=EU*/append-title=via%20my%20exit/HOP2/my-exit/HOP1/https://provider.example/sub/token
```

These are illustrative hostnames and credentials. Use the actual slug configured on
your service or a SOCKS endpoint you control. A `socks://` HOP2 URL may contain
credentials in the request path; protect it like a password. Standard SOCKS5 does
not encrypt the second hop.

Append the upstream URL **as-is**. Preserve its `%` escapes, `+`, `?`, and query
string; do not URL-encode the entire URL. A fragment (`#...`) cannot be part of
the source because an HTTP client never sends it. The upstream fetch accepts
HTTPS on port 443 only, with certificate validation and public-address checks.
This is independent of whether the converter itself is served over HTTP or HTTPS.

Both case-sensitive `/HOP1/` and `/HOP2/` markers must appear exactly once.
Every literal `/HOP<number>/` sequence is reserved as a delimiter, including one
inside an upstream path or query. Escaped text such as `%2FHOP2%2F` remains
upstream data. No outer query parameters are parsed. In the HOP1-first form, a
HOP2 marker can therefore follow the upstream query string.

### Options

Options are slash-separated segments before the first hop marker. They may occur
in any order, each at most once:

| Option | Effect |
| --- | --- |
| `select=<pattern>` | Include original connection names matching the pattern. |
| `deselect=<pattern>` | Exclude original connection names matching the pattern. |
| `socksinbound=<port>` | Set the port on every existing application SOCKS inbound. |
| `httpinbound=<port>` | Set the port on every existing application HTTP inbound. |
| `append-title=<text>` | Replace the suffix added to subscription titles and connection remarks. An empty value removes it. |

Patterns match the **whole original name**, before a suffix is added. Only `*`
is special; it matches any number of characters, including `/`. For example,
`select=EU*` includes `EU East` and `EU West`; adding `deselect=*West` leaves
`EU East`. Exclusion wins regardless of option order. Matching is case-sensitive.
`?`, brackets, and regular-expression syntax are literal. A pattern is decoded
once as URL path text, so `+` stays `+`. Encode spaces as `%20`, slashes as `%2F`,
and literal `#` as `%23`. Invalid UTF-8, control characters, empty patterns, and
patterns longer than 1024 UTF-8 bytes are rejected.

The inbound port options accept decimal integers from 1 to 65535. They update
every matching existing inbound in every returned entry. They do not create an
inbound, change its listen address or other settings, or alter internal loopback
hops. If there is no matching inbound, the option has no effect.

`append-title` is decoded once as path text; `+` stays `+`. A nonempty value
is added as ` + <suffix>` to both subscription title and connection remarks.
With no option, the built-in exit suffix is used; for a direct SOCKS URL this
is `SOCKS · YouTube/Telegram paid` and never includes endpoint or credentials.
The option changes labels only, not routing. Its decoded value is limited to
256 UTF-8 bytes; invalid UTF-8 and control characters are rejected. The
`Profile-Title` response header uses UTF-8 base64 for the full resulting title.

Input limits and format checks run before filtering. Selected JSON entries must
all compose successfully; malformed URI entries fail the whole response even if
they would be filtered out. Source order and duplicate names are retained. A
filter that leaves zero entries returns 422; it never falls back to all entries.

## Routing

- Originally proxied YouTube and Telegram traffic keeps the upstream paid exit
  or balancer. Telegram includes its published IPv4 and IPv6 MTProto networks.
- Other originally proxied traffic uses the upstream paid relay and then HOP2.
- The upstream configuration's direct and block rules, order, conditions,
  balancers, DNS, FakeDNS, and observatories remain in force. The YouTube and
  Telegram exceptions apply after the original policy selects a paid route, so
  they cannot override an explicit original bypass or block decision.
- Happ's virtual DNS `240.1.1.1:53` is intercepted locally by Xray's DNS
  outbound. For certain inbound-scoped provider policies, otherwise-untagged
  internal DNS reenters the original application policy through a unique tag
  and loopback outbound. Explicit provider DNS tags and redirects are retained.

Each returned entry is a complete Xray JSON configuration. The output is always
a JSON array, including for one input entry. There is no shared device cache;
each successful refresh fetches the current upstream subscription.

For SOCKS second hops, ordinary UDP resolver addresses in generated profiles
become routed `tcp://` addresses with the same resolver IPs, ports, conditions,
and FakeDNS settings. Existing DoH, TCP, and local-mode resolvers remain as
provided. This does not guarantee UDP delivery through every upstream and SOCKS
chain. The SOCKS connection and authentication are unencrypted between the paid
relay and SOCKS endpoint; use an encrypted exit protocol if that leg needs
confidentiality.

## Supported sources and failure behavior

- Full Xray JSON object or array, including multiple outbounds and balancers.
- Plain or base64 VLESS URI lists with supported TCP/RAW, WebSocket,
  HTTPUpgrade, gRPC, and XHTTP transports, and TLS or REALITY settings.
- Plain or base64 `hysteria2://` and `hy2://` lists, including mixed
  VLESS/Hysteria2 lists. Unsupported obfuscation, port hopping, and unknown
  parameters fail instead of being silently dropped.
- TLS certificate SHA-256 pins (`pcs`, and `pinSHA256` for Hysteria2) and
  verification names (`vcn`) are retained where supported.

Up to 512 input connections and 8 MiB of upstream data are accepted. Without
filters, every entry must convert; no partial output is published. Raw links
with separate Happ routing metadata are rejected: use a full Xray JSON export
so those rules are not silently lost. Lua routing, mixed proxy/bypass balancers,
already-transformed configurations, and encrypted `happ://crypt...` imports
are unsupported. The converter emits Xray JSON, not native sing-box or Hiddify
configuration. Client import and real traffic must be tested separately.

If the provider binds subscriptions to a device, the service forwards incoming
`User-Agent`, `X-Hwid`, `X-Device-Os`, `X-Ver-Os`, `X-Device-Model`, and
`X-Client-Version` headers unchanged. It does not invent or log an identifier.
Enable the corresponding client setting on an authorized device if required.
