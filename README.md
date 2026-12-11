# double-subscription

Self-hosted Go service that combines a paid Xray subscription with a second
exit. It fetches an upstream subscription and returns complete Xray JSON
configurations for Happ or another client that imports Xray JSON. The service
does **not** carry VPN traffic; the client connects through the original paid
relay and then the chosen exit. You can host the converter on any machine that
can reach the subscription provider. Go's standard library is its only build
dependency.

```text
client ──refresh──> double-subscription ──fetch──> paid subscription
client ──VPN traffic──> paid relay ──> chosen exit ──> internet
```

The transformation preserves the provider's direct and block rules. Traffic
that the provider originally proxied to YouTube and Telegram keeps its paid
exit; other originally proxied traffic uses the chosen second exit. See
[protocol details](docs/PROTOCOL.md) for precise routing and input limits.

## Before you start

- Go version from [go.mod](go.mod), or Docker for a container deployment.
- An upstream HTTPS subscription in a supported Xray JSON or proxy-link format.
- A second exit: a configured SOCKS outbound or a full `socks://` URL in a
  `/v1/` request. Existing code also accepts a configured VLESS outbound, but
  nested VLESS delivery depends on the paid relay and needs a real client test.
  Use only credentials and subscriptions you are authorized to use.

The service has **no built-in authentication**. A response contains working
exit credentials. Anyone who can reach the converter and knows a valid route
can obtain a configured exit's credentials by supplying a supported public
subscription. A `socks://user:password@...` HOP2 URL also places credentials
in the request target. Keep the listener private, or add access control at
your ingress before exposing it. Use HTTPS between clients and a public
converter; plain HTTP is suitable only on localhost or a trusted network.
Upstream fetching still requires HTTPS/443 in either deployment.

## Run locally

Build and verify:

```sh
make check test build
```

Create private configuration files; do not commit real credentials. The
service config controls the listener and safe structured logging:

```sh
mkdir -p private
chmod 700 private
cp deploy/service.example.json private/service.json
```

Set `listen` in `private/service.json` to an address appropriate for your
deployment. The default example listens on loopback. A non-loopback address
also requires `"allow_public_listen": true`; apply network access controls
before enabling it. Create `private/exits.json` with one unchained Xray
outbound per named exit. For
example, replace all placeholder values in this private file:

```json
{
  "exits": [
    {
      "slug": "my-exit",
      "name": "My SOCKS",
      "outbound": {
        "protocol": "socks",
        "settings": {
          "servers": [{
            "address": "proxy.example",
            "port": 1080,
            "users": [{"user": "replace-me", "pass": "replace-me"}]
          }]
        }
      }
    }
  ]
}
```

An exit can instead use an absolute `"file"` path to a separate outbound
JSON object. The manifest supports multiple exits with distinct slugs.
See the [deployment guide](deploy/README.md) for container and systemd
examples. Validate and start:

```sh
./bin/double -check -config private/service.json -exits private/exits.json
./bin/double -config private/service.json -exits private/exits.json
```

`/healthz` is a liveness check; it does not fetch a subscription or prove that
a client can use the generated chain. Stop the foreground server with Ctrl-C.
You can also run the service through systemd or Docker; the
[deployment guide](deploy/README.md) covers both and explains how to use it
without a reverse proxy. Nginx is one optional ingress. Any reverse proxy
must preserve the original request target and avoid logging bearer URLs.

### Create a subscription URL

For a configured exit whose manifest slug is `my-exit`:

```text
http://127.0.0.1:8090/v1/HOP2/my-exit/HOP1/https://provider.example/sub/token?format=xray
```

For a direct SOCKS second hop, no configured exit is needed for HOP2:

```text
http://127.0.0.1:8090/v1/HOP2/socks://user:pass@proxy.example:1080/HOP1/https://provider.example/sub/token
```

A service used only with direct SOCKS URLs may omit `-exits` entirely.

To select names and set the suffix on connection names and the subscription
title:

```text
http://127.0.0.1:8090/v1/select=EU*/append-title=via%20my%20exit/HOP2/my-exit/HOP1/https://provider.example/sub/token
```

`append-title=` with an empty value removes the added suffix; omitting the
option uses the built-in suffix. A nonempty suffix is added as ` + <suffix>`.
`+` in the option is a literal plus, so encode a space as `%20`. Append the
original subscription URL as-is; do not encode the entire URL. If its path
or query contains a literal `/HOP1/` or `/HOP2/`, those
sequences conflict with the route markers. Details and all options are in the
[protocol reference](docs/PROTOCOL.md).

Import the converter URL once into the client and refresh normally. If the
provider binds a subscription to a device, the client must send its authorized
device headers. This service forwards those headers unchanged; it does not
create a device identity. A successful response is an Xray JSON array, even
when it contains one connection.

### Offline conversion

Use a local synthetic or authorized export to test transformation without
network access or a running server:

```sh
umask 077
./bin/double -transform -exits private/exits.json -node my-exit \
  < private/input.json > private/output.json
```

The input, output, manifest, and outbound files can all contain secrets.
Keep them in `private/` (ignored by Git). Validate resulting entries with the
same Xray core version used by your client, then test actual client traffic:
configuration validation alone cannot prove a two-hop path works.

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

## Security and privacy

Subscription URLs often contain bearer tokens. Avoid putting them in shell
history, screenshots, support tickets, access logs, or analytics. This service
does not log request targets, source or client IPs, raw headers, device IDs,
connection names, filter patterns, bodies, or transport errors. HTTP responses
are `no-store`; there is no shared device cache. Reverse proxies and hosting
platforms need their **own** log settings. Do not rely on an unlisted URL as
access control.

Upstream fetching accepts public HTTPS/443 only, validates DNS answers,
rejects private and special addresses, dials the validated address, and blocks
cross-origin redirects. TLS certificates are verified. It does not use proxy
environment variables. Fetch timeouts, an 8 MiB input limit, a 512 connection
limit, four concurrent fetches, and a global rate limit bound resource use.
Legacy `allowed_hosts` and `allowed_source_sha256` config fields are accepted
but ignored; remove them from old configs.

Standard SOCKS5 is not encrypted between the paid relay and SOCKS exit,
including its authentication. If that leg needs confidentiality, use an
encrypted exit protocol. HTTPS to final websites still protects application
content. A paid provider can also interfere with the nested exit protocol;
verify a real client connection before relying on a given combination.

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
