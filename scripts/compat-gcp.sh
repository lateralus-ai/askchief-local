#!/usr/bin/env bash
# The compatibility check (internal/db TestCompatibility) against SQL Server
# 2012, 2014 and 2016, which no CI runner has: one Windows Server 2016 VM per
# version on GCP, SQL Server Express installed from Microsoft's downloads
# (Google's own images of these versions are obsolete), each tested twice:
# as installed, and with Windows' TLS 1.1 and 1.2 turned off, as on an
# unpatched server that speaks only TLS 1.0. Run by hand:
#
#   PROJECT=my-project ZONE=europe-west1-b scripts/compat-gcp.sh
#
# Everything is created in a network of its own (a subnet, Cloud NAT for the
# downloads, a firewall rule letting only IAP reach port 1433; no public
# address, no RDP) and all of it is deleted at the end, also on failure.
# Needs gcloud and Docker. Cost: about $0.20 per VM-hour (e2-standard-2 with
# the Windows licence) plus NAT; a run takes about an hour, roughly $1.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${PROJECT:?}" "${ZONE:?}"
region=${ZONE%-*}
run=askchief-compat-$(date +%s)
net=$run; nat=$run
pw="Compat-$(openssl rand -hex 8)!Aa"
# SQL Server Express installers on download.microsoft.com.
names=(2012 2014 2016)
urls=(
  https://download.microsoft.com/download/B/D/E/BDE8FAD6-33E5-44F6-B714-348F73E602B6/SQLEXPR_x64_ENU.exe
  https://download.microsoft.com/download/3/9/F/39F968FA-DEBB-4960-8F9E-0E7BB3035959/SQLEXPR_x64_ENU.exe
  https://download.microsoft.com/download/f7e95fb9-9a5a-4039-be84-631043b6a310/SQLServer2016-SSEI-Expr.exe
)
gc() { gcloud --project="$PROJECT" --quiet "$@"; }
log() { echo "[$(date +%H:%M:%S)] $*" >&2; }

cleanup() {
  set +e
  jobs -p | xargs kill 2>/dev/null
  pkill -f "start-iap-tunnel $run-" 2>/dev/null
  log "deleting everything created"
  for n in "${names[@]}"; do gc compute instances delete "$run-$n" --zone="$ZONE" >/dev/null 2>&1 & done; wait
  gc compute routers delete "$nat" --region="$region" >/dev/null 2>&1
  gc compute firewall-rules delete "$run-iap" >/dev/null 2>&1
  gc compute networks subnets delete "$run" --region="$region" >/dev/null 2>&1
  gc compute networks delete "$net" >/dev/null 2>&1
  left=$(gcloud --project="$PROJECT" compute instances list --filter="name~^$run" --format="value(name)"; gcloud --project="$PROJECT" compute networks list --filter="name=$net" --format="value(name)")
  [ -z "$left" ] && log "all deleted" || log "STILL PRESENT: $left"
}
trap cleanup EXIT

log "network $net"
gc compute networks create "$net" --subnet-mode=custom >/dev/null
gc compute networks subnets create "$run" --network="$net" --region="$region" --range=10.250.0.0/24 >/dev/null
gc compute firewall-rules create "$run-iap" --network="$net" --direction=INGRESS \
  --source-ranges=35.235.240.0/20 --allow=tcp:1433 >/dev/null
gc compute routers create "$nat" --network="$net" --region="$region" >/dev/null
gc compute routers nats create "$nat" --router="$nat" --region="$region" \
  --auto-allocate-nat-external-ips --nat-all-subnet-ip-ranges >/dev/null

vm() {
  local i=$1
  gc compute instances create "$run-${names[$i]}" --zone="$ZONE" --machine-type=e2-standard-2 \
    --subnet="$run" --no-address --image-family=windows-2016 --image-project=windows-cloud \
    --boot-disk-size=50GB --labels=purpose=bridge-compat,temporary=true \
    --metadata=sa-password="$pw",sql-url="${urls[$i]}",tls=modern \
    --metadata-from-file=windows-startup-script-ps1=scripts/compat-gcp-startup.ps1 >/dev/null
}
for i in "${!names[@]}"; do vm "$i" & done
wait

# waitready VM TLS: the serial port's READY line for that TLS mode.
waitready() {
  for _ in $(seq 1 160); do
    out=$(gcloud --project="$PROJECT" compute instances get-serial-port-output "$1" --zone="$ZONE" 2>/dev/null | grep -a 'ASKCHIEF' || true)
    if line=$(grep -a "ASKCHIEF READY $2" <<<"$out" | tail -1) && [ -n "$line" ]; then echo "${line#*READY }"; return 0; fi
    sleep 15
  done
  grep -a ASKCHIEF <<<"$out" | tail -20 >&2
  return 1
}

# check NAME PORT TLS: TestCompatibility through an IAP tunnel, each
# encryption mode.
status=0
check() {
  local n=$1 port=$2 tls=$3
  gc compute start-iap-tunnel "$run-$n" 1433 --local-host-port="localhost:$port" --zone="$ZONE" >/dev/null 2>&1 &
  local tunnel=$!
  for _ in $(seq 1 30); do nc -z localhost "$port" 2>/dev/null && break; sleep 1; done
  sleep 2
  for mode in "true 1" "false 1" "disable 0"; do
    set -- $mode
    out=$(docker run --rm -v "$(pwd -P)":/src -v gomod:/go/pkg/mod -v gocache:/root/.cache/go-build -w /src \
      -e ASKCHIEF_COMPAT_SERVER="host.docker.internal:$port" -e ASKCHIEF_COMPAT_SA_PASSWORD="$pw" \
      -e ASKCHIEF_COMPAT_ENCRYPT="$1" -e ASKCHIEF_COMPAT_TRUST="$2" ${GO_ENV:-} \
      golang:1.25 go test -count=1 -v -run TestCompatibility ./internal/db 2>&1 || true)
    if grep -q -- '--- PASS' <<<"$out"; then r=PASS; else r=FAIL; status=1; fi
    echo "RESULT $n tls=$tls encrypt=$1: $r | $(grep -aoE 'compat_test.go:[0-9]+: .*' <<<"$out" | tail -1 | cut -c1-260)"
  done
  kill $tunnel 2>/dev/null || true
  # gcloud leaves the tunnel's Python process listening after the wrapper
  # dies: a later run's tunnel on the same port would then fail to bind.
  pkill -f "start-iap-tunnel $run-$n " 2>/dev/null || true
}

for tls in modern old; do
  for i in "${!names[@]}"; do
    n=${names[$i]}
    if [ $tls = old ]; then
      gc compute instances add-metadata "$run-$n" --zone="$ZONE" --metadata=tls=old >/dev/null
      gc compute instances reset "$run-$n" --zone="$ZONE" >/dev/null
    fi
  done
  for i in "${!names[@]}"; do
    n=${names[$i]}
    log "$n ($tls): waiting for SQL Server"
    if v=$(waitready "$run-$n" $tls); then
      log "$n: $v"
      check "$n" $((14330 + i)) $tls
    else
      echo "RESULT $n tls=$tls: NOT READY"; status=1
    fi
  done
done
exit $status
