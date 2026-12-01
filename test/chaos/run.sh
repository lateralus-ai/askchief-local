#!/usr/bin/env bash
# Runs the chaos harness: every scenario once, or `./run.sh --soak 24h`.
# Needs Docker (with Compose) and nothing else. Results: ./out/report.json.
set -euo pipefail
cd "$(dirname "$0")"
compose="docker compose -f docker-compose.yml"
mkdir -p out

$compose down -v --remove-orphans >/dev/null 2>&1 || true
$compose build
$compose up -d mssql fakerelay
$compose up mssql-init config-init
# Creating the bridge also (re)creates Toxiproxy, whose network it shares;
# the runner starts the bridge once Toxiproxy's proxies exist.
$compose create bridge
$compose start toxiproxy

# The runner: built static, run on the harness's network with the Docker
# socket (to restart the relay, SQL Server and the bridge).
docker run --rm -v "$PWD/../..":/src -w /src -e CGO_ENABLED=0 golang:1.25 \
  go build -o test/chaos/out/runner ./test/chaos/runner
docker pull -q busybox:1.36 >/dev/null
status=0
docker run --rm --network askchief-chaos_default \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$PWD/out":/out \
  busybox:1.36 /out/runner -report /out/report.json "$@" || status=$?

$compose logs --no-color bridge > out/bridge.log 2>&1 || true
$compose logs --no-color fakerelay > out/relay.log 2>&1 || true
[ "${KEEP:-}" = 1 ] || $compose down -v --remove-orphans >/dev/null 2>&1 || true
exit $status
