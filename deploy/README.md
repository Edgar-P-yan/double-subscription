# Operations

## Initial deployment

Use a dedicated, inspected Ubuntu 24.04 x86-64 host with no existing applications
on 80/443. Do not run these instructions over an unrelated VPN/server installation.
The initial host and DNS records are tracked in the owner's private infrastructure
inventory, not hardcoded into this repository.

1. Test actual data delivery from Russian networks, not only TCP connection success.
   Check SSH before deployment and an expected generic HTTPS 404 after certificate
   issuance; `/healthz` is deliberately private.
2. Point **only** `double.freemerightnow.com` at the selected host. Keep a DNS
   before-state snapshot. Publish AAAA only after verifying IPv6 end-to-end.
3. Install Ubuntu `nginx`, `certbot`, `curl` and CA certificates. Create
   `/var/www/double-acme`. Install `nginx-bootstrap.conf` under
   `/etc/nginx/sites-available/double`, enable it, test Nginx and reload.
   Keep all access/error request logging disabled for this vhost.
4. Issue a certificate using Certbot HTTP-01 webroot for that hostname. Replace
   the bootstrap vhost with `nginx.conf`, test and reload. The template uses
   Ubuntu 24.04 / Nginx 1.24-compatible HTTP/2 syntax.
5. Store the **unchained Netherlands Direct** VLESS outbound in
   `/etc/double/netherlands.json`, root-owned mode 0600, parent directory 0700.
   It is not an existing chained, Latvia, Timeweb, or YouTube-only profile.
   Store the existing authenticated SOCKS outbounds in
   `/etc/double/netherlands-socks.json` and
   `/etc/double/netherlands-timeweb-socks.json`, also root-owned 0600. Each uses
   `protocol: socks`, `settings.servers` with `address`, `port`, and the existing
   `users` credentials. Do not commit these files or change existing listeners/ACLs.
   The supplied unit loads all three; omit the optional credential/flag pairs for
   deployments that intentionally enable only the default route.
   Production `netherlands-timeweb-socks` uses the **independent Timeweb 3proxy
   on 5434**, not Amnezia's 5433. Its former source-IP restriction has been removed;
   strong authentication remains mandatory. Keep the existing independent account
   credentials in the private outbound file, not the separate Amnezia account.
6. Copy `service.example.json` to `/etc/double/service.json`, also 0600. Add the
   loopback listen address only. There is no subscription authorization or host/
   source registration: any supported public HTTPS subscription is accepted.
   Anyone knowing a route can consequently obtain the selected exit credential.
   Legacy allowlist fields are tolerated but ignored; remove them during upgrades.
7. Install `double.service` in `/etc/systemd/system/`, run `systemctl daemon-reload`
   and `systemctl enable double`. The release script installs/starts the binary:

   ```sh
   bash deploy/release.sh root@server release-name
   ```

8. Ensure `certbot.timer` is enabled and install a deploy hook that runs
   `nginx -t` followed by `systemctl reload nginx`. Validate renewal configuration
   with `certbot renew --dry-run` (staging CA) after the live issuance.
9. Check public root/health/unknown-node 404 responses,
   loopback health, absence of bearer
   paths in logs, external inaccessibility of 8090, and raw URL integrity through
   Nginx. Then add the real converter URL to **the existing authorized Happ device**,
   with Send HWID enabled. Verify the actual number of converted connections and
   both exits on that device; do not fabricate device identities for testing.

The process is `DynamicUser`, loopback-only, read-only filesystem, no capabilities,
bounded memory/tasks/FDs. No Docker, Go compiler, registrar API key, provider
password, Python runtime dependency, or traffic-forwarding service is needed on it.

## Updating exit credentials

Back up only the current private configuration into a root-only timestamped
directory. Update the relevant private exit file. There are no source digests or
host allowlists to maintain. Run:

```sh
/opt/double/current/double -check -config /etc/double/service.json \
  -exit /etc/double/netherlands.json \
  -exit-socks /etc/double/netherlands-socks.json \
  -exit-timeweb-socks /etc/double/netherlands-timeweb-socks.json
systemctl restart double
curl --fail --silent http://127.0.0.1:8090/healthz
```

systemd snapshots credentials at process start; a restart is required. Keep the
old files for narrow rollback, and do not restore an unrelated server/panel backup.
Changing the exit credential requires clients to refresh the transformed subscription.
An endpoint change is a runtime credential-file update, not a Go code change.
Clients must refresh and reconnect to stop using a previously cached endpoint.

## Release / rollback

`release.sh` retains binaries in `/opt/double/releases/<release>` and changes only
`/opt/double/current`. A failed health check restores the previous binary when one
exists. Do not reuse a release name for different code. The script does not update
private credentials, Nginx or the unit file during ordinary binary releases.
When changing the unit's CLI flags or credential layout, back up and roll back
the unit/credentials together with the binary: an older binary may not accept
new flags. Validate all configured exits before restarting.

To roll back, repoint `current` to the known previous release and restart `double`.
If a configuration change accompanied it, restore **only** that before-state.
For initial-install rollback: stop/disable `double`, disable this Nginx vhost and
remove only the newly added `double` DNS record. Do not change master/Timeweb/VPN
services or restore old whole-host snapshots. Retain recovery material privately.

## Logging

The sample configuration defaults to JSON logs on stdout (systemd journal). For
rotating files, configure `logging.output=file`, an absolute `logging.file` under
`/var/log/double/`, and the level/rotation/retention fields described in the main
README. The updated unit supplies `LogsDirectory=double`, mode 0700; log files are
0600. An existing installation may add a narrowly scoped systemd drop-in with:

```ini
[Service]
LogsDirectory=double
LogsDirectoryMode=0700
StandardOutput=journal
StandardError=journal
```

Back up the service JSON, previous release and any existing drop-in before making
this change. Validate the new config with the new binary, daemon-reload and
restart only `double`. A code rollback to an older binary that does not accept
`logging` must also restore the previous config/drop-in. Do not relax the sandbox
or enable raw Nginx access/error logs. Stdout retention belongs to journald, not
the application's file rotator; do not change global journal retention silently.

## Troubleshooting

- `/healthz` is loopback-only liveness, not a subscription/paid-path test. Nginx
  returns 404 for public health, root and admin paths and hides version numbers.
- Over SSH, `curl http://127.0.0.1:8090/internal/status` reports aggregate refresh
  counts, last successful connection count and timestamp, never tokens or HWIDs.
  Nginx blocks this route externally. Counters reset on a process restart.
- 404: wrong/unconfigured selector, missing source, or a deliberately private path.
  Public errors give no route examples. Available selectors are documented privately
  in this repository, not on the home page.
- The converter no longer returns source-authorization 403s; neither the host nor
  the full source URL must be registered. Keep bearer URLs out of logs/tickets.
- 422 + HWID message: the provider returned a placeholder. Enable HWID in Happ on
  the already-authorized device. A generic curl cannot prove full compatibility.
- Other 422: unsupported/ambiguous source data; no partial output is returned.
  Use an authorized full Xray JSON export or add a tested parser for the format.
- `/v1/select=.../HOP2/<exit>/HOP1/<source>` filters original connection names.
  Optional `deselect=...` excludes matching names and can be combined with
  `select` in either order; exclusion wins. `socksinbound=<port>` and
  `httpinbound=<port>` override transformed socks/http application inbound
  listen ports; no matching inbound means no change. No remaining entries returns 422,
  without falling back to all nodes. Both hop orders work; options
  precede the first marker. Read the original request target without URI rewrites:
  in HOP1-first form the HOP2 marker may be inside the outer query string.
  Literal `/HOP<number>/` strings in source URLs are reserved. No new credentials
  or service flags are required: HOP2 uses the existing configured exit slugs.
- 502: origin fetch failed/refused. Check provider access and public DNS from the
  converter host. Transport diagnostics are deliberately suppressed in public errors.
- 429/503: wait, then refresh again. No per-device response cache exists.
- Never enable Nginx/debug access logs to investigate a bearer URL. Reproduce with
  synthetic fixture inputs and report only status/count/timing, not contents.
- A successful import or Xray `-test` is not proof of working traffic. With the
  supplied Quattro export, SNI destination rewriting breaks nested REALITY even
  though the same exit works directly. Use an explicitly selected SOCKS variant
  if its plaintext second leg is acceptable; never silently change `/netherlands/`.
  Otherwise-untagged internal DNS now reenters a safely inferred SOCKS/HTTP inbound
  policy, retaining its balancer. Explicit provider DNS policies remain untouched.
