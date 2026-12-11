# double-subscription

Go tool that combines a paid Xray subscription with a second exit. It returns
complete Xray JSON for Happ or another client that imports Xray JSON. Run it
once on an exported subscription, or host it to fetch and transform subscription
URLs on refresh. VPN traffic runs through the client, not this tool.

```text
client ──refresh──> double-subscription ──fetch──> paid subscription
client ──VPN traffic──> paid relay ──> chosen exit ──> internet
```

The transformation preserves the provider's direct and block rules. Traffic
that the provider originally proxied to YouTube and Telegram keeps its paid
exit; other originally proxied traffic uses the chosen second exit. See
[protocol details](docs/PROTOCOL.md) for precise routing and input limits.

## Before you start

- A VPN subscription URL, usually a paid VPN configuration URL such as
  `https://vpnservice.com/...`.
- A SOCKS second exit, supplied as a `socks://` URL or a configured Xray
  outbound. Existing code also accepts VLESS exit JSON, but nested VLESS
  delivery depends on the paid relay and needs a real client test.
- Go from [go.mod](go.mod), or Docker if you plan to host the converter.

## Subscription URL

The `/v1/` format accepts either hop order:

```text
/v1/[options/]HOP2/<exit>/HOP1/<subscription-url>
/v1/[options/]HOP1/<subscription-url>/HOP2/<exit>
```

`HOP1` is the VPN subscription URL. `HOP2` is a configured exit slug or a full
`socks://[user:password@]host:port` URL. Options go before the first hop marker,
in any order, each at most once:

| Option | Effect |
| --- | --- |
| `select=<pattern>` | Include connections whose original names match. |
| `deselect=<pattern>` | Exclude connections whose original names match. |
| `socksinbound=<port>` | Set the port on existing SOCKS inbounds. |
| `httpinbound=<port>` | Set the port on existing HTTP inbounds. |
| `append-title=<text>` | Append ` + <text>` to connection names and the subscription title; an empty value removes the suffix. |

`select` and `deselect` use case-sensitive `*` wildcards; exclusion wins.
Omitting `append-title` uses the default suffix. Encode spaces in option values
as `%20`; `+` stays a plus. Append the subscription URL as-is, without encoding
it as a whole. Literal `/HOP1/` and `/HOP2/` sequences in that URL conflict
with the markers. See the [protocol reference](docs/PROTOCOL.md) for the full
grammar and limits.

For example:

```text
http://127.0.0.1:8090/v1/select=EU*/append-title=via%20my%20exit/HOP2/socks://user:pass@proxy.example:1080/HOP1/https://vpnservice.com/subscription
```

## One-time JSON generation

Copy [the exit example](deploy/exits.example.json) to `private/exits.json`,
replace its placeholders, and put your subscription export in
`private/input.json`. Then generate JSON without hosting:

```sh
make build
umask 077
./bin/double -transform -exits private/exits.json -node home-socks \
  < private/input.json > private/output.json
```

The [deployment guide](deploy/README.md) covers hosting and exit configuration.

## Deployment choices

| Environment | Setup |
| --- | --- |
| Personal machine or trusted LAN | Bind to loopback or a private interface; HTTP is sufficient if every link is trusted. |
| Public host with an existing reverse proxy | Keep the Go listener private and forward the original request target without URI rewriting; disable request-target logging. |
| Public host with no proxy | Put TLS and access control in front through your preferred ingress, or restrict network access to trusted clients. |
| Container | Use the included Dockerfile, mount private config/exit files as read-only secrets, and publish only to the intended interface. |

The included Nginx and systemd templates are examples, not runtime
requirements. Choose your own host, domain, paid subscription, and exit
provider. The [deployment guide](deploy/README.md) describes the configuration
and operational checks.

## Build, tests, and diagnostics

```sh
make check test build
```

Tests use synthetic data and mocked origins; they do not fetch your paid
subscription. The service emits structured JSON events on stdout by default.
Configure `logging` in the private service JSON to change level or use a
bounded rotating file; see [operations](deploy/README.md). `/healthz` reports
liveness and `/internal/status` reports aggregate conversion counters. Keep
both private on a public deployment. Errors intentionally omit source URLs and
raw transport diagnostics.

The embedded YouTube domains come from
[v2fly/domain-list-community](https://github.com/v2fly/domain-list-community/blob/master/data/youtube),
Telegram domains from its
[telegram list](https://github.com/v2fly/domain-list-community/blob/master/data/telegram),
and Telegram networks from [Telegram's list](https://core.telegram.org/resources/cidr.txt).
Review and rebuild to update these snapshots.

Licensed under [MIT](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.md)
for bundled domain data.
