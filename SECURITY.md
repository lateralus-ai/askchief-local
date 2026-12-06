# Security

## Reporting a vulnerability

Please report security issues privately through GitHub's private
vulnerability reporting on this repository ("Security" → "Report a
vulnerability"). Please don't open a public issue for a vulnerability.

## The security model, for your IT team

**Where the limits are enforced.** Three layers, from strongest:

1. **Your database.** The bridge connects with a login whose permissions are
   exactly what you ticked on the configuration screen. SQL Server enforces
   them; the bridge cannot see a table or column you didn't grant. The screen
   grants per table (and per column for tables that mix needed and personal
   data), never database-wide roles such as `db_datareader`, never views, and
   never `EXECUTE` on everything: a procedure or function runs with its
   owner's rights over the tables it touches, so only functions you tick get
   `EXECUTE`. It shows the statements before running them, then signs in as
   the login to check, and the bridge re-checks daily. Objects readable by
   everyone through the `public` role are readable by the bridge's login too;
   the screen lists them.
2. **The transaction.** Every query runs inside a transaction that is always
   rolled back.
3. **The query check.** Only a single `SELECT` / `WITH … SELECT` is accepted;
   writes, schema changes, procedure calls (`EXEC`, `xp_`, `sp_`), external
   data (`OPENROWSET`, `OPENQUERY`, `OPENDATASOURCE`), session and transaction
   control, and table hints that take locks are refused before anything
   reaches the database.

**What keeps a query from slowing your server.** Every query runs at
`READ UNCOMMITTED` (no shared locks: it neither waits on your users' writes
nor blocks them), on one CPU core (the bridge adds `OPTION (MAXDOP 1)`),
with a 10-second lock timeout and a 30-second timeout, and returns at most
5,000 rows. The bridge sets these itself on its own connection; a query
cannot change them (`SET` and locking table hints are refused).

**The network.** The bridge only connects out, to the relay over TLS. It
accepts no connections.

**Credentials.**

- The database login's password stays in the configuration file on your
  server (readable by its owner only; on Windows also encrypted with DPAPI for
  this machine) and is never sent anywhere. For a login the screen created,
  the bridge changes the password itself every 30 days.
- The administrator login you give the configuration screen is used for that
  run only and never written anywhere.
- The configuration screen listens on 127.0.0.1 only, behind a one-time link,
  and refuses requests from other hosts or web pages.
- The bridge's own credential is a token issued for this bridge alone. The
  setup exchanges the one-time setup code from Ask Chief's Connectors page
  (typed into the setup, or `configure -code`) for the permanent token, so a
  setup code can't be used twice; nothing in a download is a credential. Ask Chief can rotate the token (the bridge saves the new one) or
  revoke the bridge.

**What a compromised Ask Chief relay could do.** Send read-only queries on the
tables you granted, within the limits above. It cannot change what the login
may read, add a database connection, or make the bridge write: writes are
refused by this version regardless of any setting. The detection catalog it
serves only proposes what to tick on the screen, and it is checked against a
signing key built into the bridge. It can offer the bridge a new version, but
the bridge installs only a release of this repository whose `SHA256SUMS` and
version are signed by the release key built into it, a key the relay does not
hold. It can choose an older signed release (pinning is how Ask Chief holds a
bridge back), never a binary that was not released. It can
restart the service, and ask for its logs, which the bridge sends with
credentials removed.

**Updates.** The installed program is in a folder its service's account may
change (`C:\ProgramData\AskChief\Bridge\bin`, `/var/lib/askchief-bridge/bin`),
so that it can replace itself with a verified release. That account can
therefore change its own program, as it can its configuration; nothing else
on the server can. That copy never runs as an administrator (it refuses to),
so the account cannot gain an administrator's rights through it: the
administrator's commands are the downloaded release's. The setup and every command that
changes the machine run as an administrator (root): the program asks for it
when it starts. A bridge in a window or in Docker never replaces itself.

**What this bridge does not protect against.** Someone with administrator
access to the server it runs on can read its configuration file, including
the database password. Run it on a server you already trust with that
database.
