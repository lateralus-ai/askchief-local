# Security

## Reporting a vulnerability

Please report security issues privately through GitHub's private
vulnerability reporting on this repository ("Security" → "Report a
vulnerability"). Please don't open a public issue for a vulnerability.

## The security model, for your IT team

**Where the limits are enforced.** Three layers, from strongest:

1. **Your database.** The bridge connects with a login you create and grant.
   SQL Server enforces its permissions; the bridge cannot see a table or
   column you didn't grant. Grant per table (and per column for tables that
   mix needed and personal data), not database-wide roles such as
   `db_datareader`, and never `EXECUTE` on everything: a procedure or function
   runs with its owner's rights over the tables it touches.
2. **The transaction.** Every query runs inside a transaction that is always
   rolled back.
3. **The query check.** Only a single `SELECT` / `WITH … SELECT` is accepted;
   writes, schema changes, procedure calls (`EXEC`, `xp_`, `sp_`), external
   data (`OPENROWSET`, `OPENQUERY`, `OPENDATASOURCE`), session and transaction
   control, and exclusive locks are refused before anything reaches the
   database.

**The network.** The bridge only connects out, to the relay over TLS. It
accepts no connections.

**Credentials.**

- The database login's password stays in the configuration file on your
  server (readable by its owner only) and is never sent anywhere.
- The bridge's own credential is a token issued for this bridge alone. The
  download carries a one-time enrollment token, exchanged on first connection
  for the permanent token, so a copy of the downloaded file can't be used
  afterwards. Ask Chief can rotate the token (the bridge saves the new one) or
  revoke the bridge.

**What a compromised Ask Chief relay could do.** Send read-only queries on the
tables you granted, within the limits above. It cannot change what the login
may read, add a database connection, or make the bridge write: writes are
refused by this version regardless of any setting.

**What this bridge does not protect against.** Someone with administrator
access to the server it runs on can read its configuration file, including
the database password. Run it on a server you already trust with that
database.
