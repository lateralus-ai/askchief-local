# Ask Chief bridge

The Ask Chief bridge lets [Ask Chief](https://askchief.ai) read data from a
system installed in your own offices, for example your ERP's SQL Server
database, without opening any port to the internet.

You install it on a server that can reach the database. It makes **one
outbound connection** to Ask Chief's relay (`relay.askchief.ai`, port 443) and
answers read-only queries on **only the tables you granted** to its database
login. This repository is the complete source code of what you install, so
your IT team can read exactly what it does.

> Status: early development (pilot). The configuration screen is here; the
> installers are not yet.

## What it does

- Connects out to the relay with its own credential and keeps that connection
  open (reconnecting if it drops). Honours `HTTPS_PROXY`.
- Offers Ask Chief four tools on each configured database connection:
  - `list_tables`: the tables, views and functions its login can read.
  - `describe`: the readable columns of a table.
  - `query`: one read-only `SELECT` query (details below).
  - `execute`: writes. **Always refused** in this version.
- Sends a heartbeat every 30 seconds: its version, and for each connection its
  name, type, database name, the product recognised, a fingerprint of what the
  login can read, the objects you approved, and the result of its daily
  permission check.

## What it can't do

- **Accept connections.** It never listens on the network.
- **Read more than you granted.** It uses a database login you control; SQL
  Server enforces that login's permissions. The bridge has no other access.
- **Write.** Every query is checked and refused unless it is a single
  `SELECT` (or `WITH … SELECT`) with no write, procedure call, session change
  or external data access in it; it then runs inside a transaction that is
  always rolled back. See [`internal/sqlguard`](internal/sqlguard) and
  [`internal/db`](internal/db).
- **Run anything else.** There is no remote shell, no file access and no
  command execution.

## What leaves your server

Only the results of the queries Ask Chief asks for (at most 5,000 rows and
about 8 MB per query), the table and column names the login can read, and the
heartbeat above. **The database password never leaves your server.**

## Limits on every query

- 30-second timeout, and a 10-second lock timeout (so it never waits long
  behind your users' work).
- At most 5,000 rows and about 8 MB; larger results are cut and marked.
- Exclusive locking hints are refused.

## Choosing what Ask Chief may read

Run the configuration screen on the server, as someone allowed to manage
logins on the database server:

```sh
askchief-bridge configure
```

It opens a page in the server's browser (only reachable from that machine,
behind a one-time link; `-no-browser` prints the address, `-port` fixes the
port). For each connection:

1. **Where:** server, database, encryption.
2. **Which login:** let the screen **create a dedicated login** (`askchief`
   by default, with a random password you never see) using an administrator
   login that is used once and never saved, or use **a login your DBA made**.
3. **What:** the screen lists the database's tables and functions. If it
   recognises the product (an ERP, for example) it ticks the tables Ask Chief
   uses, shows sensitive ones unticked with the reason, and proposes column
   by column for tables that mix needed and personal data. Change anything.
   The exact `GRANT` / `REVOKE` statements are shown before they run.
4. **Apply:** the login gets exactly what you ticked and nothing else:
   `SELECT` per table or column, `INSERT` and `UPDATE` only where you tick
   Write (never `DELETE`), `EXECUTE` only on ticked functions, no roles, no
   views, no database-wide permissions. The screen then signs in as the login
   and checks it can read exactly that.

Run it again any time to change the selection. Objects a newer catalog
proposes appear marked **new**, never ticked for you. For scripted installs,
`askchief-bridge configure -selection file.json` applies the same choices
unattended (administrator passwords come only from environment variables).
How products are recognised: [docs/catalog.md](docs/catalog.md).

While running, the bridge re-checks its login's actual permissions every day
and reports any difference (a role added, an extra grant) to Ask Chief. For a
login the screen created, it changes the password itself every 30 days.

## Running it

Configuration (see [`examples/config.json`](examples/config.json)):

| Field | Meaning |
|---|---|
| `relay_url` | `https://relay.askchief.ai` |
| `enrollment_token` | The one-time token from your download. On first connection the bridge exchanges it for a permanent bridge token and removes it from the file. |
| `connections` | Written by the configuration screen: each local database's `name`, `type` (`mssql`), `server`, `port`, `database`, `auth` (`sql` or `windows`), `user`, its password (protected with DPAPI on Windows), `encrypt`, `trust_server_certificate`, and the `selection` you approved. |

The bridge rewrites the file (readable by its owner only) when it enrolls or
when its token is rotated, so the file must be writable by the bridge.

### Installing with Docker (Linux)

Ask Chief's Connectors page gives you a folder for your bridge: its
`config/config.json` (the relay's address and a one-time token), the
[`docker-compose.yml`](deploy/docker/docker-compose.yml) and
[`install.sh`](deploy/docker/install.sh) from this repository. On a server
that can reach your database:

```sh
./install.sh
```

It checks Docker, gives `./config` to the bridge's own unprivileged user
(65532), downloads the bridge's signed release image (named by its digest in
`docker-compose.yml`), then opens the **configuration screen**:
served on the server's `127.0.0.1` only, at an address with a one-time token
that it prints. There you add your database, choose what Ask Chief may read and
apply it. It then starts the bridge and waits until it is connected
(`askchief-bridge status`).

- **A server without a desktop:** forward the port from your computer and open
  the printed address there: `ssh -L 8765:127.0.0.1:8765 you@server`
  (`ASKCHIEF_CONFIGURE_PORT` changes the port).
- **Unattended:** `./install.sh --selection selection.json` applies a selection
  file instead of the screen (administrator passwords come from environment
  variables the file names; see `askchief-bridge configure -h`).
- **Changing what Ask Chief may read later:** run `./install.sh` again (the
  screen shows your saved choices), or `docker compose run --rm --service-ports
  configure`.
- **A database on the same server:** use `host.docker.internal` as its address.

Is it connected?

```sh
docker compose exec askchief-bridge /askchief-bridge status --config /config/config.json
```

### Installing on Windows

For a Windows server, usually the one running SQL Server: create the bridge
on Ask Chief's Connectors page (it shows a one-time setup code), download
`install.ps1` from this repository's latest release and, in an elevated
PowerShell, run:

```powershell
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

It:

1. downloads the bridge's release for this machine (x64 or ARM64) and checks
   its SHA-256 against the value pinned in the script;
2. installs it in `C:\Program Files\AskChief\Bridge` and registers the
   Windows service **askchief-bridge**: automatic (delayed) start, restarted
   on failure, running as its own virtual account
   **`NT SERVICE\askchief-bridge`**, never LocalSystem;
3. keeps its configuration in `C:\ProgramData\AskChief\Bridge`, readable only
   by SYSTEM, Administrators and that account; a SQL login's password in it is
   encrypted with Windows DPAPI;
4. runs the configuration: it asks for the setup code (or `-Code`), then
   shows the screen. With **Windows authentication**, the login
   it grants the tables to is `NT SERVICE\askchief-bridge` (created from the
   service's account); with a SQL login, as on Linux;
5. starts the service and waits until it is connected.

Running it again keeps the configuration and repairs or updates the rest
(`-SkipConfigure` skips the screen; `-Selection FILE` applies a selection file
instead). Logs: `C:\ProgramData\AskChief\Bridge\bridge.log` and the Windows
Event Log (source `askchief-bridge`). The server must accept TCP connections
(SQL Server Configuration Manager → protocols → TCP/IP); a named instance is
written `SERVER\INSTANCE`.

To remove it: `.\uninstall.ps1` (add `-RemoveData` to delete the
configuration too), then drop the SQL Server login and revoke the bridge on
the Connectors page.

Not yet: the program is not Authenticode-signed, so Windows may warn when it
is run by hand; check its SHA-256 and provenance as below.

### Without Docker

Build it yourself (Go 1.25), then run the screen and the service:

```sh
CGO_ENABLED=0 go build -trimpath -o askchief-bridge ./cmd/askchief-bridge
./askchief-bridge configure --config /etc/askchief-bridge/config.json
./askchief-bridge --config /etc/askchief-bridge/config.json
```

## Revoking

From Ask Chief's Connectors page you can rotate the bridge's token or revoke
the bridge; a revoked bridge is disconnected at once and cannot reconnect.
Uninstalling is stopping the program and dropping its database login.

## Verifying what you install

Releases are built only by this repository's
[release workflow](.github/workflows/release.yml), from a tag, on GitHub's
runners. Every release has:

- binaries for Linux (amd64, arm64) and Windows (amd64), with `SHA256SUMS`;
- a multi-architecture image, `ghcr.io/lateralus-ai/askchief-local`;
- **build provenance attestations** for each binary and the image (which
  commit, which workflow run built it);
- a **Sigstore signature** of the image, made by that workflow (keyless: no
  key of ours to trust, only this repository's workflow identity).

To check a binary and the image before installing (replace the version):

```sh
# The binary came from this repository's release workflow:
gh attestation verify askchief-bridge-linux-amd64 --repo lateralus-ai/askchief-local
sha256sum -c SHA256SUMS --ignore-missing

# The image too, by provenance and by signature:
gh attestation verify oci://ghcr.io/lateralus-ai/askchief-local:v0.1.0 --repo lateralus-ai/askchief-local
cosign verify ghcr.io/lateralus-ai/askchief-local:v0.1.0 \
  --certificate-identity-regexp '^https://github.com/lateralus-ai/askchief-local/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Windows Authenticode signing is not in place yet. The installer runs exactly
the image digest named in `docker-compose.yml`; verify that digest as above
before installing.

## Security

See [SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
