#!/usr/bin/env bash
# Upload a versioned binary, retain the previous release and roll back if health
# fails. Provision the private credentials, systemd and nginx once per README.
set -euo pipefail

if (( $# < 2 || $# > 4 )); then
  echo "Usage: deploy/release.sh root@server release-name [remote-exits-manifest [loopback-health-url]]" >&2
  exit 2
fi
target=$1
release=$2
manifest=${3:--}
health=${4:-http://127.0.0.1:8090/healthz}
arch=${DOUBLE_GOARCH:-amd64}
[[ $release =~ ^[a-zA-Z0-9._-]+$ ]] || { echo 'Invalid release name' >&2; exit 2; }
[[ $manifest == - || $manifest =~ ^/[a-zA-Z0-9_./-]+$ ]] || { echo 'Invalid manifest path' >&2; exit 2; }
[[ $health =~ ^http://127\.0\.0\.1:[0-9]+/healthz$ ]] || { echo 'Health URL must be loopback HTTP' >&2; exit 2; }
[[ $arch == amd64 || $arch == arm64 ]] || { echo 'DOUBLE_GOARCH must be amd64 or arm64' >&2; exit 2; }
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$root/bin"
cd "$root"
go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
  -ldflags "-s -w -X main.version=$release" -o "bin/double-linux-$arch" ./cmd/double
ssh "$target" "test ! -e /opt/double/releases/$release && install -d -m 755 /opt/double/releases/$release"
scp -q "bin/double-linux-$arch" "$target:/opt/double/releases/$release/double"
ssh "$target" bash -s -- "$release" "$manifest" "$health" <<'REMOTE'
set -euo pipefail
release=$1
manifest=$2
health=$3
binary=/opt/double/releases/$release/double
chmod 755 "$binary"
check_args=(-check -config /etc/double/service.json)
if [[ $manifest != - ]]; then
  check_args+=(-exits "$manifest")
else
  # Existing installations can keep the original flag/credential layout.
  check_args+=(-exit /etc/double/netherlands.json)
  if [[ -f /etc/double/netherlands-socks.json ]]; then
    check_args+=(-exit-socks /etc/double/netherlands-socks.json)
  fi
  if [[ -f /etc/double/netherlands-timeweb-socks.json ]]; then
    check_args+=(-exit-timeweb-socks /etc/double/netherlands-timeweb-socks.json)
  fi
fi
"$binary" "${check_args[@]}"
previous=$(readlink /opt/double/current || true)
ln -sfn "releases/$release" /opt/double/current
started=false
if systemctl restart double; then
  started=true
fi
healthy=false
for attempt in {1..10}; do
  if [[ $started == true ]] && curl --fail --silent --noproxy '*' "$health" >/dev/null; then
    healthy=true
    break
  fi
  sleep 1
done
if [[ $healthy != true ]]; then
  if [[ -n $previous ]]; then
    ln -sfn "$previous" /opt/double/current
    systemctl restart double
  fi
  echo 'New release failed health check; previous binary restored when available' >&2
  exit 1
fi
printf 'Release healthy: %s\n' "$release"
REMOTE
