# Chaos and soak harness

Breaks what the bridge depends on and checks that it recovers by itself.

```
./test/chaos/run.sh              # every scenario once (about 10 minutes)
./test/chaos/run.sh -soak 2h     # random scenarios for two hours
KEEP=1 ./test/chaos/run.sh       # leave the containers up afterwards
```

Needs Docker with Compose, nothing else. Results are in `out/report.json`,
with the bridge's and the relay's logs beside it.

## What runs

- **mssql**: SQL Server 2022 (`MSSQL_TAG` to change), with `init.sql`'s
  `chaosdb`: 50 vessels and 200,000 work orders with Greek text, and the
  login the bridge uses, allowed to read both tables.
- **fakerelay**: a stand-in for Ask Chief's relay (enrollment, the tunnel,
  token rotation), with a control API the runner drives: forward a tool
  call, rotate the token, drop the tunnel, report heartbeats.
- **toxiproxy**: between the bridge and both of them, to add latency, loss,
  resets and outages.
- **bridge**: the bridge built from this tree, in Toxiproxy's network, with
  its debug endpoint (`ASKCHIEF_BRIDGE_DEBUG_ADDR`: expvar with goroutines
  and memory, and pprof) on port 6060.

## Scenarios

Latency and jitter, packet loss, connection resets and a 30-second outage on
the relay link; a relay restart and a dropped tunnel; an outage, latency and
a restart of SQL Server; the bridge token rotated under load; 50 concurrent
queries; an oversized result (capped at 5,000 rows); answers checked never
to cross between calls; a password rotation interrupted half way (the bridge
killed between the database's change and the config's); a bridge restart.
After each, the bridge must answer a query correctly again on its own.

The soak repeats random scenarios and fails if the bridge's goroutines grow
by more than 40 or its heap by more than three times plus 64 MB.

Not covered: a full disk and clock jumps (neither can be done to one
container without privileges the CI runner doesn't give).

## In CI

`.github/workflows/chaos.yml`: every scenario once on pull requests touching
`internal/relay`, `internal/db`, `cmd/askchief-bridge` or this directory; a
4-hour soak every Sunday; either on demand (`soak` input).
