# Ask Chief bridge

The Ask Chief bridge lets [Ask Chief](https://askchief.ai) read data from a
system installed in your own offices, for example your ERP's SQL Server
database, without opening any port to the internet.

You install it on a server that can reach the database. It makes **one
outbound connection** to Ask Chief's relay (`relay.askchief.ai`, port 443) and
answers read-only queries on **only the tables you granted** to its database
login. This repository is the complete source code of what you install, so
your IT team can read exactly what it does.

> Status: early development (pilot). The setup app is here; the
> installers are not yet.

## What it does

- Connects out to the relay with its own credential and keeps that connection
  open (reconnecting if it drops). Honours `HTTPS_PROXY`.
- Offers Ask Chief these tools on each configured database connection:
  - `list_tables`: the tables, views and functions its login can read.
  - `describe`: the readable columns of a table.
  - `query`: one read-only `SELECT` query (details below).
  - `fetch_file`: one attached file, by its key, when the product keeps
    files in a table you granted (Benefit's attachments, for instance). Read
    in chunks of at most 32 MB with a fixed, parameterised `SUBSTRING`, and
    sent straight to a one-time Google Cloud Storage upload link Ask Chief
    gives for that file (no other destination is accepted); at most 200 MB.
  - `execute`: writes. **Always refused** in this version.
- Sends a heartbeat every 30 seconds: its version, and for each connection its
  name, type, database name, the product recognised, a fingerprint of what the
  login can read, the objects you approved, and the result of its daily
  permission check.
- Narrows what you approved when the database takes access away. If the
  daily check finds an approved table or function the login can no longer
  read at all (the product dropped or rebuilt it, which takes its grant with
  it), the bridge takes it out of its saved approval and says so once in the
  heartbeat; tick it again in the setup to restore it. It only ever removes:
  never when the check itself failed, never when every approved object is
  unreadable at once (that is a broken login, reported as a failing check),
  and never past a newer approval the setup saved meanwhile. The setup warns
  when you tick technical tables, which products rebuild most often.

## What it can't do

- **Accept connections.** It never listens on the network.
- **Read more than you granted.** It uses a database login you control; SQL
  Server enforces that login's permissions. The bridge has no other access.
- **Write.** Every query is checked and refused unless it is a single
  `SELECT` (or `WITH … SELECT`) with no write, procedure call, session change
  or external data access in it; it then runs inside a transaction that is
  always rolled back. See [`internal/sqlguard`](internal/sqlguard) and
  [`internal/db`](internal/db).
- **Run anything else.** There is no remote shell, no access to files on the
  server and no command execution.

## What leaves your server

Only the results of the queries Ask Chief asks for (at most 5,000 rows and
about 8 MB per query), the attached files it asks for (only from a file
table you granted), the table and column names the login can read, and the
heartbeat above. **The database password never leaves your server.**

## Limits on every query

- 30-second timeout, and a 10-second lock timeout (so it never waits long
  behind your users' work).
- **No locks**: every query's transaction runs at `READ UNCOMMITTED`, the
  same as `WITH (NOLOCK)` on every table, so it never waits on your users'
  writes nor blocks them. Table hints that would take locks or change the
  isolation level again (`HOLDLOCK`, `SERIALIZABLE`, `REPEATABLEREAD`,
  `READCOMMITTED`, `READCOMMITTEDLOCK`, `READPAST`, `SNAPSHOT`, `TABLOCK`,
  `TABLOCKX`, `PAGLOCK`, `ROWLOCK`, `UPDLOCK`, `XLOCK`) are refused.
- **One CPU core**: the bridge ends every query with `OPTION (MAXDOP 1)` (or
  sets `MAXDOP 1` in the query's own `OPTION (…)`), so one query cannot take
  your server's other cores.
- At most 5,000 rows and about 8 MB; larger results are cut and marked.

## Setting it up

In Ask Chief, **Connectors → Organization → Bridges → New bridge** gives the
bridge a name and shows a **setup code** once (valid for 7 days). Then, on the
server, as someone allowed to manage logins on the database server:

```sh
askchief-bridge configure
```

The setup runs as an administrator (root on Linux): started otherwise, it
asks for that first (Windows' UAC prompt, then it opens in an administrator
window; `sudo` in the same terminal on Linux, refused plainly where there is
no sudo) and keeps its settings where the service reads them. Declined,
nothing has changed.

It is an app in the terminal (PowerShell, Windows Terminal, an SSH session or
a Linux console; nothing is served on the network). On a server with no bridge
yet it first asks for the setup code, then shows the bridge's name and
organization. Then it looks for the systems it knows on this machine: it
finds the local SQL Servers and lists their databases, with your own Windows
account when that can, otherwise with an administrator login it asks for
once (and uses again for the setup; it is never saved). Each database is
recognised by its tables.

Every screen ends with buttons (`[ Continue ]`, `[ Back ]`, `[ Apply ]`,
`[ Done ]`, ...): Tab goes to them from a list, ↓ or Tab after the last
item or field, and Enter presses the chosen one, so no shortcut needs to be
known. The shortcuts shown at the bottom work too.

- **One found** (`Benefit ERP  BDEMO on localhost\SQLEXPRESS`): Enter sets
  it up in three steps: how the bridge reads it, what Ask Chief may read, and
  the review. The server and database screens below are skipped.
- **Several found:** each is ticked (two databases of the same system are
  left unticked, for you to pick); Space ticks, Enter sets up the ticked
  ones: one sign-in per server, then what Ask Chief may read in each
  database in turn, one review of every change and one `yes`, then each is
  applied and checked. On one server they share one `askchief` login, with
  a separate database user and only its own grants in each database.
- **Something else…**, or nothing found: the steps below.

Systems found later and not set up yet are listed on Home
(`+ DANAOS found in DANAOS_PROD: add it`). A database your account can see
but not read inside isn't hidden: it is listed to check
(`+ BDEMO on localhost\SQLEXPRESS: check what it is`), with an administrator
login.

Errors from SQL Server are shown as what happened and what to do, with the
driver's own text on a details line. The steps, for a database set up by
hand:

1. **Database server:** a SQL Server found on this machine is suggested
   (with several, ←/→ switches between them; or type another:
   `SERVER`, `SERVER\INSTANCE` for a named instance, `SERVER,PORT` or
   `SERVER:PORT` for a port other than 1433; `SERVER\MSSQLSERVER` is the
   default instance, the same as `SERVER`). The same forms work on "Look
   for databases on this machine". A SQL Server on this machine that listens
   on another port says which in its log: in SSMS,
   `EXEC xp_readerrorlog 0, 1, N'Server is listening on'`. For a server on this machine,
   "Trust the server's certificate" is ticked (SQL Server's own self-signed
   certificate is normal there; the connection is still encrypted).
2. **How the bridge reads it.** Setting this up **changes your SQL Server**,
   and nothing is changed before you confirm. The choices:
   - **Windows sign-in, no password**: the bridge signs in as its service
     account (`NT SERVICE\askchief-bridge`). Recommended on Windows when the
     SQL Server is on this machine; its login is created right after the
     service is installed. Not available on Linux or for a SQL Server on
     another machine (shown greyed, with why).
   - **A dedicated SQL Server login "askchief"** (a random password you never
     see), created with an administrator login that is used once and never
     saved. Recommended for a SQL Server on another machine or on Linux. A
     server that only accepts Windows sign-in is said so here.
   - **Change nothing: give me the SQL for our DBA**: the setup saves the
     script for your DBA to review and run; you then enter the login they
     created and the setup checks it.

   Each choice's details and fields open only after Enter on it (Esc goes
   back to the choices); moving the cursor never changes the screen.
3. **Which database:** a list of the server's databases (yours first, the
   system ones last), the one a known product (an ERP, for example) is
   recognised in already selected; Enter on "Other…" to type a name. On Windows, when
   your own Windows account can already list them, this comes before step 2.
   **What's in it** then confirms what was recognised and that Ask Chief
   proposes what it needs.
4. **What Ask Chief may read:** by module, with the proposal ticked and
   sensitive parts unticked with the reason; open a module for its tables
   (Read, and an optional Write) and a table for its columns.
5. **Review:** every change to the SQL Server is listed (the login, its user,
   the grants), with the exact SQL one key away; Apply, then Apply again in
   the confirmation, makes them.
   The login then gets exactly what you ticked and nothing else: `SELECT` per
   table or column, `INSERT` and `UPDATE` only where you tick Write (never
   `DELETE`), `EXECUTE` only on ticked functions, no roles, no views, no
   database-wide permissions. The setup signs in as the login and checks it
   can read exactly that.

Once the bridge is installed as a service, running the program again opens
on its **Home**: the service's state, then the databases it reads (Enter on
one to change what Ask Chief may read there, or add one), **Restart the
service** and **Remove the bridge**. After the service's settings change,
the service restarts to take them. It never asks for a setup code again, and
never runs a second bridge in a window beside the service (`askchief-bridge
run` refuses while the service runs on the same configuration). What the
service publishes for everyone on the server (no secrets: its name,
organization, link to Ask Chief, version and databases;
`ProgramData\AskChief\Public\status.json`,
`/var/lib/askchief-bridge/public/status.json`) is what `askchief-bridge
status` reads, without an administrator.

**Removing one database:** on Home, Enter on it, then **Remove this
database**. A plain box says what happens: Ask Chief stops reading it; the
permissions the setup granted are revoked and the login and user the setup
made there dropped (the login stays when another database on the same
server uses it); the database leaves the bridge's settings and the service
restarts without it. Sign in as the SQL Server's administrator to make the
changes, or choose **Change nothing on the SQL Server (give me the SQL)**
for a DBA.

On a database's screen, **Edit the server** moves it to another server
(`host`, `host\instance` or `host,port`) under the same name, so what Ask
Chief has assigned to it stays; the sign-in is tried there again and its
tables are kept. **Rotate the password now** (a login the setup made)
restarts the service, which rotates it as it does every 30 days. Home has
**Stop the service** / **Start the service** beside **Restart the service**.

Without a desktop: `askchief-bridge configure -config <file> -remove <name>`
removes one database the same way (`-sql-only` changes nothing on the SQL
Server and prints its SQL for a DBA; the administrator's sign-in is
`ASKCHIEF_ADMIN_USER` / `ASKCHIEF_ADMIN_PASSWORD`, or asked for).
`askchief-bridge uninstall` revokes the bridge on Ask Chief first (Ask Chief
unreachable: it says so and goes on). A rename on Ask Chief's Connectors page
reaches the running bridge (`bridge/identity`), and Home shows the new name.

**Uninstalling:** open the program you downloaded (or download it again)
and choose **Remove the bridge** on Home, or run `askchief-bridge uninstall`
(add `--database` to remove its SQL Server logins too). The bridge is not
listed in Windows' Settings → Apps.

Run it again any time: it opens on **Home**: the bridge, its organization,
whether it is registered with Ask Chief, whether it is running (online as a
service or in a window, offline with the reason, or "not yet" with what
starts it: add a database, then install it with `i` if the setup was closed
before that step), and the databases it reads (`+ Add a database`). Changing one shows only the differences before you confirm.
**Remove the bridge from this server** (`r` on Home) lists what it will do
(stop and uninstall the service, remove the bridge's own SQL logins: the
ones the setup created and the Windows sign-in's `NT SERVICE\askchief-bridge`,
delete its settings, tell Ask Chief to revoke it), asks you to type the
bridge's name, and then does it; the next run starts again at the setup
code. Its logins are removed database by database as **Remove this
database** does (the grants revoked, the user dropped), and a login several
databases share is dropped with the last of them; a login a DBA made is
left alone. `askchief-bridge uninstall --database` removes them the same
way. Objects a newer catalog proposes
appear marked **new**, never ticked for you. For scripted installs,
`askchief-bridge configure -selection file.json -code CODE` applies the same
choices unattended (administrator passwords come only from environment
variables). How products are recognised: [docs/catalog.md](docs/catalog.md).

While running, the bridge re-checks its login's actual permissions every day
and reports any difference (a role added, an extra grant) to Ask Chief. For a
login the screen created, it changes the password itself every 30 days.

## Installing

There is no installer script: the program installs itself. Create the bridge
on Ask Chief's Connectors page first; it shows a one-time **setup code**.
Download the release for your server from this repository's
[releases](https://github.com/lateralus-ai/askchief-local/releases) and check
it (see [Verifying what you install](#verifying-what-you-install)) before
running it.

1. **Run it.** It asks for an administrator first (Windows' UAC prompt; on
   Linux `sudo`). The setup asks for the setup code, then for your database
   and what Ask Chief may read, and keeps what you chose in the service's
   protected folder (below; on Windows the database password encrypted with
   DPAPI for the machine).
2. **Install it as a service** on the setup's last screen, *Run the bridge*
   (or **just run it in this window** for now). It copies the program to its
   place, registers and starts the service and waits until it is
   connected. Or install later (`askchief-bridge install`).

| | Windows | Linux |
|---|---|---|
| Program | `C:\ProgramData\AskChief\Bridge\bin\askchief-bridge.exe` | `/var/lib/askchief-bridge/bin/askchief-bridge` |
| Service | **askchief-bridge**: automatic (delayed) start, restarted on failure | systemd `askchief-bridge.service`, restarted on failure, system read-only but its folder |
| Runs as | its virtual account **`NT SERVICE\askchief-bridge`**, never LocalSystem | the system user **`askchief-bridge`** (no home, no login shell) |
| Configuration | `C:\ProgramData\AskChief\Bridge`: SYSTEM, Administrators and the service's account only; passwords encrypted with DPAPI for the machine | `/etc/askchief-bridge` (0700, the service's user) |
| Logs | `bridge.log` beside the configuration, and the Event Log (source `askchief-bridge`) | `bridge.log` beside the configuration, and `journalctl -u askchief-bridge` |

The program sits in a folder the service's account may change, so that it can
update itself (see [Updates](#updates)). For the same reason that copy never
runs as an administrator: run the commands below with the program you
downloaded.
They ask for an administrator when started without one; for a script, run
them from an administrator's terminal (or as root): the UAC prompt opens a
window of its own, without the terminal's environment variables, and `sudo`
keeps only the `ASKCHIEF_*` ones.

With **Windows authentication** the setup grants the tables to the login
`NT SERVICE\askchief-bridge`, the service's own account, which exists only
once the service is installed: on a first setup, the setup saves the
connection, changes nothing on the SQL Server, and creates that login and its
grants right after installing (your Windows account must be a SQL Server
administrator). A declined install changes nothing. The bridge reaches SQL
Server over TCP; a server on this machine given without a port is also
reached through shared memory when it takes no TCP connections (Windows on
x64, as SSMS on the same machine reaches it). A named instance is written
`SERVER\INSTANCE`, a port `SERVER,PORT`.

Other commands:

- `askchief-bridge install`: repair or update the service (keeps its
  configuration); run the new version's binary to update.
- `askchief-bridge configure`: change what Ask Chief may read (Home).
- `askchief-bridge uninstall [--keep-config] [--database]`: removes the service, its program, files and account; `--database` first
  removes the bridge's own SQL Server logins as **Remove the bridge** does
  (the setup's and the Windows sign-in's; a shared login with the last
  database using it), signing in with `ASKCHIEF_ADMIN_USER` /
  `ASKCHIEF_ADMIN_PASSWORD`, else asked once per server (Windows: your
  Windows account). If one can't be removed, nothing is uninstalled.
- `askchief-bridge run`: run in the foreground, without installing (testing).
- `askchief-bridge status`: is the installed bridge connected? (No
  administrator needed: it reads the service's public status.)

### Updates

An installed service keeps itself on the version Ask Chief chose for it.
Ask Chief offers a new version over the bridge's connection; the bridge takes
it only if all of this holds:

- it is a download from this repository's releases, for this platform;
- the release's `SHA256SUMS` and its version are signed by the release key
  built into the bridge (`internal/update/release_key.go`; the signature is
  the release's `SHA256SUMS.sig`), and `SHA256SUMS` lists the downloaded
  binary with its SHA-256.

It updates inside the maintenance window set for it (in the server's local
time), waits for the queries in flight, keeps the running program as
`askchief-bridge.prev` beside it and restarts into the new one. The new
version must connect to Ask Chief and stay connected within 5 minutes; if it
does not, or stops three times, the previous one is put back and that version
is never taken again. (The previous version is put back by the new one, as
it starts: a release is checked to start before it is published.) Ask Chief
decides which version and when (and may pin a
version); nothing on your server needs changing. A release published without
the signature (its notes say "unsigned-updates") is never taken by itself:
update to it with `askchief-bridge install`.

A bridge run in a window (`askchief-bridge run`) or in Docker never replaces
itself: Ask Chief only shows that a new version is available.

Ask Chief can also restart the service (once its queries in flight finish)
and, for support, collect its log files: credentials are removed first and
at most the newest 2 MB is sent. Ask Chief keeps them 7 days. The bridge never
logs query results or parameters.

The setup's Home screen shows the running version and what its updates are
doing.

### With Docker

The same program in the release image, its configuration in a volume. The
setup, in the terminal (it asks for the setup code), then the bridge:

```sh
docker run --rm -it -v askchief-bridge:/config \
  ghcr.io/lateralus-ai/askchief-local:<version> \
  configure -config /config/config.json
docker run -d --name askchief-bridge --restart always -v askchief-bridge:/config \
  ghcr.io/lateralus-ai/askchief-local:<version>
```

A database on the same server is `host.docker.internal` (add
`--add-host host.docker.internal:host-gateway`).

## Revoking

From Ask Chief's Connectors page you can rotate the bridge's token or revoke
the bridge; a revoked bridge is disconnected at once and cannot reconnect.

## Verifying what you install

Releases are built only by this repository's
[release workflow](.github/workflows/release.yml), from a tag, on GitHub's
runners. Every release has:

- binaries for Linux (amd64, arm64) and Windows (amd64, arm64), with `SHA256SUMS`;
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

On Windows, in PowerShell:

```powershell
gh attestation verify .\askchief-bridge-windows-amd64.exe --repo lateralus-ai/askchief-local
(Get-FileHash .\askchief-bridge-windows-amd64.exe -Algorithm SHA256).Hash   # compare with SHA256SUMS
```

The Windows program is not Authenticode-signed yet, so SmartScreen may say
"Windows protected your PC" the first time: after checking it as above,
choose **More info → Run anyway**.

## Testing

`go test ./...` runs the unit tests (what CI runs). The service end to end,
installation and automatic updates included, is run by hand on a throwaway
machine: [docs/integration-tests.md](docs/integration-tests.md).

## Contributing

Every compatibility shim (code kept only for installs made by an older
version) says in a comment which version it can be dropped after:
`// Compatibility: drop after v0.7.0. <which installs need it, and why>`.
A shim with no version stays forever; one past its version is deleted.

## Security

See [SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
