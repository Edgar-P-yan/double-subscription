# Deployment

The converter is a small HTTP server. It fetches subscription documents and
returns transformed Xray JSON; it does not carry VPN traffic. You can run it on
any host that can reach your upstream subscription over HTTPS. Docker, systemd,
Nginx and TLS are optional. The examples below use port 8090.

## Private configuration

Copy `service.example.json` and `exits.example.json` into a private directory,
then replace the example values. Keep the directory mode 0700 and its JSON files
0600. The exits manifest contains credentials. Never commit it, put it in a
Docker image, or expose it through a web server.

The service file controls the listen address and structured logging. It does
not identify a subscription provider: each incoming `HOP1` URL supplies its
own HTTPS source. Any supported public subscription can be transformed. A
configured exit can be a single unchained SOCKS outbound from an authorized
export. The existing validator also accepts VLESS outbound JSON, but a paid
relay may not deliver a nested VLESS connection; verify real client traffic
before relying on it. `exits.example.json` shows a placeholder SOCKS outbound.

Each exit entry has a unique lowercase `slug`, a display `name`, and one of:

- `outbound`: the VLESS or SOCKS outbound object itself, as in the example.
- `file`: an absolute path to a separate private outbound JSON file.

The `outbound` form is simplest for containers and systemd credentials. Use a
`file` entry only when that path is readable by the service process. SOCKS exits
use TCP-compatible DNS adaptation. You may set `"exits": []` or omit `-exits`
when using only a full `socks://` URL in HOP2. Legacy `-exit`, `-exit-socks` and
`-exit-timeweb-socks` flags remain available for existing installations; they
provide the original fixed slugs.

Validate before starting:

```sh
./bin/double -check -config private/service.json -exits private/exits.json
```

For a direct SOCKS HOP2 with no manifest:

```sh
./bin/double -check -config private/service.json
./bin/double -config private/service.json
```

## Docker

Copy `service.container.example.json` to `private/service.json` and
`exits.example.json` to `private/exits.json`, edit them, then build and run:

```sh
docker build -t double-subscription .
docker run --rm --name double-subscription \
  --user "$(id -u):$(id -g)" \
  -p 127.0.0.1:8090:8090 \
  --mount type=bind,src="$(pwd)/private/service.json",dst=/run/secrets/service.json,readonly \
  --mount type=bind,src="$(pwd)/private/exits.json",dst=/run/secrets/exits.json,readonly \
  double-subscription
```

The command runs as the host file owner so mode 0600 bind mounts remain readable.
Without `--user`, the image runs as UID 65532; arrange readable Docker secrets
or a dedicated read-only volume for that UID. The image contains no exit files
or provider credentials. The
published port is loopback-only on the host. For a trusted private network,
change the host-side bind address deliberately. The container's service config
uses `allow_public_listen: true` because Docker needs a listener on its network
interface; this does not publish the host port by itself.

For direct SOCKS HOP2 only, mount an exits manifest containing `{"exits":[]}`.

## systemd

Build with `make build`. Install `bin/double` under
`/opt/double/releases/<release>/double` and set `/opt/double/current` to that
release. Copy the edited private files to `/etc/double/service.json` and
`/etc/double/exits.json`, owned by root, mode 0600, in a mode 0700 directory.
Install `double.service` in `/etc/systemd/system/`, then:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now double
curl --fail --silent --show-error --noproxy '*' http://127.0.0.1:8090/healthz
```

The unit loads the two files as private systemd credentials and runs with a
dynamic unprivileged user. To add exits, edit the private manifest and restart
the service. If a separate `file` entry is used, arrange a corresponding
`LoadCredential` entry and point `file` at its `/run/credentials/double.service/`
path. For a renamed unit, update that path too. The sample service listens on
loopback, so an optional reverse proxy can serve it.

## Reverse proxy or direct HTTP

Use any reverse proxy that preserves the raw request target, including the
source URL's `?`, `&`, `+` and `%XX` sequences. It must not rewrite or decode the
path/query, and it should pass device headers unchanged when the upstream
provider requires them. Disable request-target, query, header and body logging:
subscription URLs and the generated response contain credentials. Do not
cache responses. Block `/healthz` and `/internal/status` publicly.

`nginx-bootstrap.conf` and `nginx.conf` are optional templates. Replace every
`example.com` and the certificate paths before enabling them. The Nginx
configuration uses `proxy_pass` without a URI to retain the original request
target. The bootstrap template is only for ACME certificate issuance. Another
proxy or a managed hosting ingress can provide the same behavior.

For no reverse proxy, use `service.container.example.json` (or its listen and
`allow_public_listen` fields) and expose the port you choose. Plain HTTP sends
the subscription bearer URL and returned exit credentials across the network
without transport encryption. Keep that setup on a trusted local network or
host loopback if those credentials need protection.

`/healthz` only checks process liveness. It does not fetch a subscription or
verify client traffic. `/internal/status` reports aggregate counters, not
credentials. Neither endpoint should be public through a reverse proxy.

## Versioned binary release

After the unit and private files are installed, `release.sh` tests, builds,
uploads a Linux binary, validates the configuration on the target, restarts
`double`, checks loopback health, and restores the previous symlink if health
fails. It changes no Nginx or credential files.

```sh
bash deploy/release.sh root@server release-name /etc/double/exits.json
```

Set `DOUBLE_GOARCH=arm64` for Linux arm64; amd64 is the default. Pass a fourth
argument such as `http://127.0.0.1:8091/healthz` for a changed loopback port.
The two-argument form keeps the legacy named-exit credential layout for an
existing installation. Record the previous release before updating; do not
reuse a release name for different code. If a binary and config change happen
together, retain and restore both before-states on rollback.

For manual rollback, repoint `/opt/double/current` to the verified prior
release, restart `double`, and check loopback health. Clients must refresh and
reconnect after an exit endpoint or credential change.

## Troubleshooting

- A 404 generally means a bad or unconfigured exit slug, missing source, or a
  private endpoint through the proxy.
- A 422 means the upstream format or conversion failed. If the provider needs a
  device identifier, configure it in the authorized client; the converter does
  not invent one.
- A 502 means the upstream fetch failed. Only HTTPS on port 443 to a public
  origin is permitted; certificates are verified.
- A 429 or 503 means a rate or concurrency limit was reached. Retry later.

Use synthetic subscriptions when debugging. Do not paste bearer URLs, exit
credentials, raw response bodies, or device identifiers into logs or tickets.
