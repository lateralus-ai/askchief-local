# Integration tests (run by hand)

The bridge installed as a real service, end to end. They change the machine
(a service, its account and files, SQL Server logins and a database), take a
few minutes, and never run in CI: run them on a throwaway VM before a release
or after changing installation, updates or the service. Pull requests run the
unit tests, which cover the same logic with fakes.

| Test | What it does |
|---|---|
| `TestInstallAsAService` | the setup (as an administrator), install as the service (on Windows: its Apps entry runs the copy under Program Files), queries through it (a SQL-login and, on Windows, a Windows-authentication connection), a repair, `uninstall --database` |
| `TestUpdatesAndRemoteCare` | a release key made by the test and a local release server: v1 installed, updated to v2 (healthy), diagnostics and a restart through a fake relay, then a v3 that crashes at start rolled back to v2 and refused afterwards (about a minute: the test's configuration sets the waits to seconds) |

Both need Go (the version in `go.mod`) and, on Linux, systemd and `sudo`
without a password prompt (or a root shell).

## Linux

```sh
# The update test needs nothing else:
ASKCHIEF_UPDATE_IT=1 go test -count=1 -v -run TestUpdatesAndRemoteCare ./internal/install/it

# The install test needs a SQL Server, e.g. in a container:
docker run -d --name it-mssql -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD='It-Linux-Pass-1!Aa' \
  -p 1433:1433 mcr.microsoft.com/mssql/server:2022-latest
CGO_ENABLED=0 go build -o /tmp/askchief-bridge ./cmd/askchief-bridge
ASKCHIEF_INSTALL_IT=1 ASKCHIEF_BRIDGE_EXE=/tmp/askchief-bridge \
  ASKCHIEF_IT_SERVER=localhost ASKCHIEF_IT_SA_PASSWORD='It-Linux-Pass-1!Aa' \
  go test -count=1 -v -run TestInstallAsAService ./internal/install/it
```

## Windows (PowerShell as Administrator)

```powershell
# The update test:
$env:ASKCHIEF_UPDATE_IT = "1"
go test -count=1 -v -run TestUpdatesAndRemoteCare ./internal/install/it

# The install test, with SQL Server Express (.github/scripts/sqlexpress.ps1
# installs it with the sa password in $env:ASKCHIEF_IT_SA_PASSWORD):
$env:ASKCHIEF_IT_SA_PASSWORD = "It-" + [guid]::NewGuid().ToString("N") + "!Aa1"
./.github/scripts/sqlexpress.ps1
go build -o "$env:TEMP\askchief-bridge.exe" ./cmd/askchief-bridge
$env:ASKCHIEF_INSTALL_IT = "1"
$env:ASKCHIEF_BRIDGE_EXE = "$env:TEMP\askchief-bridge.exe"
$env:ASKCHIEF_IT_SERVER = "localhost\SQLEXPRESS"
go test -count=1 -v -run TestInstallAsAService ./internal/install/it
```

Each test uninstalls the service when it ends, passed or not.
