# Ask Chief bridge

The Ask Chief bridge lets [Ask Chief](https://askchief.ai) read data from a
system installed in your own offices, for example your ERP's SQL Server
database, without opening any port to the internet.

You install it on a server that can reach the database. It makes **one
outbound connection** to Ask Chief's relay (`relay.askchief.ai`, port 443) and
answers read-only queries on **only the tables you granted** to its database
login. This repository is the complete source code of what you install, so
your IT team can read exactly what it does.

> Status: early development (pilot). The configuration screen and the
> installers are not here yet; the bridge is configured with a file.

## What it does

- Connects out to the relay with its own credential and keeps that connection
  open (reconnecting if it drops). Honours `HTTPS_PROXY`.
- Offers Ask Chief four tools on each configured database connection:
  - `list_tables`: the tables, views and functions its login can read.
  - `describe`: the readable columns of a table.
  - `query`: one read-only `SELECT` query (details below).
  - `execute`: writes. **Always refused** in this version.
- Sends a heartbeat every 30 seconds: its version, and for each connection its
  name, type, database name and a fingerprint of what the login can read.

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

## Running it

Configuration (see [`examples/config.json`](examples/config.json)):

| Field | Meaning |
|---|---|
| `relay_url` | `https://relay.askchief.ai` |
| `enrollment_token` | The one-time token from your download. On first connection the bridge exchanges it for a permanent bridge token and removes it from the file. |
| `connections` | Each local database: a `name`, `type` (`mssql`), `server`, `port`, `database`, `user`, `password`, `encrypt`, `trust_server_certificate`. |

The bridge rewrites the file (readable by its owner only) when it enrolls or
when its token is rotated, so the file must be writable by the bridge.

With Docker:

```sh
docker run -d --restart=always --name askchief-bridge \
  -v /etc/askchief-bridge:/config \
  ghcr.io/lateralus-ai/askchief-bridge:<version>
```

(`/etc/askchief-bridge/config.json` on the host holds the configuration.)
Pre-built images and binaries will be published with the first release.

Or build it yourself (Go 1.25):

```sh
CGO_ENABLED=0 go build -trimpath -o askchief-bridge ./cmd/askchief-bridge
./askchief-bridge --config /etc/askchief-bridge/config.json
```

## Revoking

From Ask Chief's Connectors page you can rotate the bridge's token or revoke
the bridge; a revoked bridge is disconnected at once and cannot reconnect.
Uninstalling is stopping the program and dropping its database login.

## Verifying what you install

Releases will be built only by this repository's CI, with GitHub build
provenance attestations, Sigstore signatures and, on Windows, Authenticode, so
you can check that a binary was built from a given commit of this source.
(Not yet in place: this is noted here until the first release.)

## Security

See [SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
