#!/usr/bin/env bash
# Every fuzz target in turn, FUZZTIME each (default 30s). A failing input is
# written under the package's testdata/fuzz: commit it, it is then a test.
set -uo pipefail
cd "$(dirname "$0")/.."
status=0
while read -r pkg target; do
  echo "== $target"
  go test -run='^$' -fuzz="^$target\$" -fuzztime="${FUZZTIME:-30s}" "$pkg" || status=1
done <<'TARGETS'
./internal/sqlguard FuzzCheck
./internal/mcp FuzzHandle
./internal/catalog FuzzParse
./internal/catalog FuzzOpenTampered
./internal/catalog FuzzEnvelopeJSON
./internal/grants FuzzQuote
./internal/grants FuzzScript
./internal/config FuzzLoad
TARGETS
exit $status
