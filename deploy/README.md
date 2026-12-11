# Deploy

The converter serves HTTP and returns Xray JSON. The client carries VPN traffic.
Choose Docker or Linux with systemd; both examples start on port 8090. The VPN
subscription URL is supplied in each request, not in the server configuration.

## Prepare the exit

From the repository root:

```sh
umask 077
mkdir -p private
cp deploy/exits.example.json private/exits.json
```

Edit `private/exits.json`: replace the example SOCKS address, port, username and
password. Its `home-socks` slug is the name to use in `HOP2`. For a full
`socks://...` HOP2 URL, set the file to `{"exits":[]}` instead. Keep real
credentials in `private/`, which Git and Docker ignore.

Both examples bind to localhost. If clients connect from another device,
choose the [network setting](#network-access) before starting.

## Docker

```sh
cp deploy/service.container.example.json private/service.json
docker build -t double-subscription .
docker run -d --name double-subscription --restart unless-stopped \
  --user "$(id -u):$(id -g)" \
  -p 127.0.0.1:8090:8090 \
  --mount type=bind,src="$(pwd)/private/service.json",dst=/run/secrets/service.json,readonly \
  --mount type=bind,src="$(pwd)/private/exits.json",dst=/run/secrets/exits.json,readonly \
  double-subscription
docker exec double-subscription wget -qO- http://127.0.0.1:8090/healthz
```

The host port is available only on localhost. The container uses your user ID
so it can read the private bind-mounted files. Check `/healthz` *inside* the
container; the endpoint accepts loopback callers only. Use
`docker logs double-subscription` if startup fails.

To update the binary or configuration, rebuild the image if needed, remove the
container with `docker rm -f double-subscription`, and repeat `docker run`.

## Linux with systemd

Use a Linux host with systemd, Go, `make` and `curl`. The sample unit expects
the paths below. Build on that host:

```sh
cp deploy/service.example.json private/service.json
make build
sudo install -d -m 700 /etc/double
sudo install -m 600 private/service.json /etc/double/service.json
sudo install -m 600 private/exits.json /etc/double/exits.json
sudo install -d -m 755 /opt/double/releases/initial
sudo install -m 755 bin/double /opt/double/releases/initial/double
sudo ln -sfn releases/initial /opt/double/current
sudo install -m 644 deploy/double.service /etc/systemd/system/double.service
sudo /opt/double/current/double -check -config /etc/double/service.json -exits /etc/double/exits.json
sudo systemctl daemon-reload
sudo systemctl enable --now double
curl -fsS --noproxy '*' http://127.0.0.1:8090/healthz
```

The unit reads the two private files through systemd credentials and runs as an
unprivileged user. After changing either JSON file, install the new copy under
`/etc/double/` and run `sudo systemctl restart double`. Check failures with
`sudo journalctl -u double -n 50 --no-pager`.

For later binary updates, repeat the binary install using a new release name,
repoint `/opt/double/current`, and restart the unit. To roll back, point the
symlink at the previous release and restart. If you have root SSH access, the
optional `release.sh` does the build, upload, restart, health check and binary
rollback:

```sh
bash deploy/release.sh root@HOST RELEASE /etc/double/exits.json
```

It assumes this unit and directory layout. Set `DOUBLE_GOARCH=arm64` for Linux
arm64; amd64 is the default.

## Network access

Both examples expose only localhost. For plain HTTP on a trusted LAN, change
the Docker `-p` host address to the host's LAN IP, or set `listen` to that IP and
`allow_public_listen` to `true` in the systemd service JSON before installing
it. The converter's upstream `HOP1` subscription must still use public HTTPS
on port 443.

For an Internet-facing deployment, keep the Go listener on loopback and use
your preferred TLS reverse proxy. It must preserve the original request target
and avoid logging it because subscription URLs can contain credentials. The
optional `nginx.conf` and `nginx-bootstrap.conf` templates require your domain
and certificate paths. Do not expose `/healthz` or `/internal/status` through
the proxy.

A successful `/healthz` response checks the process only. See the
[README](../README.md) for the subscription URL format and
[protocol reference](../docs/PROTOCOL.md) for input limits.
