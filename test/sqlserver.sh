#!/usr/bin/env bash
# The tests that need a real SQL Server (TESTING.md), against one in Docker.
#   test/sqlserver.sh            # SQL Server 2022: the guard oracle fuzz,
#                                # grants round trip, the read limits (one
#                                # core, READ UNCOMMITTED), files end to end
#   test/sqlserver.sh matrix     # 2017, 2019, 2022 x collation x encryption
# FUZZTIME (default 60s) is how long the oracle fuzzes.
set -euo pipefail
cd "$(dirname "$0")/.."
pw='Local-Test-Pass-1!Aa'
port=14339
name=askchief-test-mssql

start() { # VERSION
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" --platform linux/amd64 -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD="$pw" \
    -p 127.0.0.1:$port:1433 "mcr.microsoft.com/mssql/server:$1-latest" >/dev/null
  for _ in $(seq 1 90); do
    docker logs "$name" 2>&1 | grep -q "Recovery is complete" && sleep 5 && return 0
    sleep 2
  done
  echo "SQL Server $1 did not start" >&2; return 1
}
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT
sqlurl="sqlserver://sa:$pw@localhost:$port?encrypt=true&TrustServerCertificate=true"

if [ "${1:-}" = matrix ]; then
  status=0
  for v in 2017 2019 2022; do
    start $v
    for coll in "" Greek_CI_AS; do
      for enc in true false disable; do
        trust=1; [ $enc = disable ] && trust=
        if ASKCHIEF_COMPAT_SERVER=localhost:$port ASKCHIEF_COMPAT_SA_PASSWORD="$pw" ASKCHIEF_COMPAT_ENCRYPT=$enc \
          ASKCHIEF_COMPAT_TRUST=$trust ASKCHIEF_COMPAT_COLLATION=$coll \
          go test -count=1 -run TestCompatibility ./internal/db >/tmp/askchief-matrix.log 2>&1; then r=PASS; else r=FAIL; status=1; cat /tmp/askchief-matrix.log; fi
        echo "$v ${coll:-default} encrypt=$enc: $r"
      done
      ASKCHIEF_FUZZ_SQL="$sqlurl" ASKCHIEF_FUZZ_COLLATION=$coll go test -count=1 -run TestGrantsRoundTripOnSQLServer ./internal/db \
        >/dev/null && echo "$v ${coll:-default} grants round trip: PASS" || { echo "$v ${coll:-default} grants round trip: FAIL"; status=1; }
    done
  done
  exit $status
fi

start 2022
export ASKCHIEF_FUZZ_SQL="$sqlurl"
go test -count=1 -run=FuzzCheck ./internal/sqlguard
go test -run='^$' -fuzz='^FuzzCheck$' -fuzztime="${FUZZTIME:-60s}" -parallel=1 ./internal/sqlguard
go test -count=1 -run=TestGrantsRoundTripOnSQLServer ./internal/db
go test -count=1 -run=TestReadLimitsOnSQLServer ./internal/db
ASKCHIEF_FUZZ_COLLATION=Greek_CI_AS go test -count=1 -run=TestGrantsRoundTripOnSQLServer ./internal/db
ASKCHIEF_FILES_IT=1 ASKCHIEF_IT_SERVER=localhost:$port ASKCHIEF_IT_SA_PASSWORD="$pw" \
  go test -count=1 -timeout 5m -run TestFilesInAnotherDatabaseIT ./internal/configure
echo "SQL Server tests: OK"
