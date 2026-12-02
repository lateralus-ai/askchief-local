# Testing

CI runs only the fast checks: `go test -race ./...`, `go vet` and `gofmt` on
Linux, the unit tests on Windows, and the cross-builds. Everything slower runs
by hand, before a release or after a change to the code it covers:

| Command | What | Needs | Time |
|---|---|---|---|
| `make test` | unit tests | Go | 1 min |
| `make fuzz` | every fuzz target (`FUZZTIME=30s` each): the query guard, relay messages, catalog parsing and signatures, grant scripts, config loading | Go | 4 min |
| `make sqlserver` | against SQL Server 2022: every query the guard accepts runs as sysadmin in a transaction and must change nothing (`FUZZTIME=60s`); grant scripts over odd names in two collations leave exactly the selection; every query shape the MAXDOP rewrite produces runs, a query asking for a parallel plan runs with DOP 1, and queries and files read past an uncommitted writer's lock at once; files in another database end to end | Go, Docker | 3 min |
| `make matrix` | `TestCompatibility` (setup's steps, then the bridge as its login: Greek text, column grants, the row cap, a refused write, the self-check) on SQL Server 2017, 2019 and 2022 × default and Greek_CI_AS × encryption true, false and disable | Go, Docker | 15 min |
| `make chaos` | the chaos harness (`test/chaos/README.md`): network faults, restarts, token and password rotation, load; the bridge must recover by itself | Docker | 10 min |
| `make compat-old` | `TestCompatibility` on SQL Server 2012, 2014 and 2016 Express (Windows Server 2016 VMs on GCP, `PROJECT=… ZONE=…`), as installed and with Windows' TLS 1.1 and 1.2 off; its own network, IAP only, everything deleted after (`scripts/compat-gcp.sh`) | gcloud, Docker | 1 h, ~$1 |
| `make soak` | random chaos scenarios for `SOAK=2h`, failing on goroutine or memory growth | Docker | as set |

Fuzzing writes a failing input under the package's `testdata/fuzz`; commit
it and it is a regression test in `go test`.

## Install end to end

`internal/install/it` installs the bridge as a service (Windows: `NT
SERVICE\askchief-bridge`; Linux: systemd) and runs setup, a repair and an
uninstall against a real SQL Server. As administrator or root, on a
throwaway machine:

```
go build -o askchief-bridge ./cmd/askchief-bridge
ASKCHIEF_INSTALL_IT=1 ASKCHIEF_IT_SERVER=localhost ASKCHIEF_IT_SA_PASSWORD=... \
  ASKCHIEF_BRIDGE_EXE=$PWD/askchief-bridge go test -v -timeout 15m ./internal/install/it
```

On Windows, `.github/scripts/sqlexpress.ps1` installs SQL Server Express
with the password in `ASKCHIEF_IT_SA_PASSWORD`; the server is then
`localhost\SQLEXPRESS`.
