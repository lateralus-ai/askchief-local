# Detection catalog

When an administrator adds a connection on the configuration screen, the
bridge lists the database's tables and matches them against a **detection
catalog**. A recognised product (an ERP, say) gets its tables proposed: the
ones Ask Chief uses are pre-ticked the first time, sensitive ones are shown
unticked with the reason, and tables that mix needed data with personal data
are proposed column by column. **The catalog only proposes. What is granted is
what the administrator ticks.**

## Where it comes from

The relay serves it, signed:

```
GET {relay}/bridges/catalog?type=mssql
Authorization: Bearer <bridge token>
```

`200` with the envelope below; `401` for an unknown or revoked token; `404` for
a bridge type with no catalog. The bridge verifies the signature with an
ed25519 public key built into the binary (`internal/catalog.TrustedKeys`) and
refuses anything else. A `401`/`403` means the bridge was revoked (or set up
again with a new code elsewhere): the setup says so and goes to Home, which
offers a new setup code (keeping the databases) or removing it. Any other
answer that isn't a valid catalog (`404`, `5xx`, a body that doesn't read or
verify) is shown as an error. When the relay can't be reached at all (no
network, DNS, TLS, a proxy, a timeout), the setup says it can't reach Ask
Chief, with what to check, and tries again on Enter. The binary carries no
catalog of its own: a bridge that isn't enrolled has no token to ask the
relay with, so it has no catalog, and the setup says it must be enrolled
with its setup code first (the setup always enrolls first, and so does
`configure -selection … -code CODE`). The generic example below is a test
fixture (`internal/catalog/catalogtest`), never shipped. For offline installs
a signed file can be given: `askchief-bridge configure --catalog signed.json`.

Catalogs are forward compatible: a bridge ignores fields it doesn't know (a
field added after it was built), so a newer catalog never breaks an older
bridge. `catalog-sign` is strict instead and refuses a field the signer
doesn't know, so a mistyped field never ships. See
[failure-matrix.md](failure-matrix.md).

## Envelope

```json
{
  "key_id": "pilot-2026-12",
  "payload": "<base64 of the catalog's JSON bytes>",
  "signature": "<base64 ed25519 signature of those exact bytes>"
}
```

`cmd/catalog-sign` makes it: `catalog-sign -key seed.b64 -key-id pilot-2026-12 catalog.json`.
The signing key never leaves Ask Chief.

## Catalog

```json
{
  "version": "2026-12-01.1",
  "type": "mssql",
  "technical": ["sys%", "%_log"],
  "products": [
    {
      "id": "example-erp",
      "name": "Example ERP",
      "fingerprint": ["Vessels", "WorkOrders", "PurchaseOrders", "Certificates"],
      "min_match": 3,
      "modules": [{"id": "maintenance", "name": "Maintenance"}],
      "technical": ["TMP_%"],
      "pretick_rest": true,
      "exclude": [{"pattern": "USR%", "reason": "user accounts and passwords"}],
      "objects": [
        {"name": "WorkOrders", "module": "maintenance", "purpose": "Maintenance work orders", "pretick": true},
        {"name": "CrewMembers", "module": "crew", "pretick": true,
         "exclude_columns": [{"name": "PassportNo", "reason": "identity document"}]},
        {"name": "Sites", "pretick": true, "columns": ["SiteId", "VesselId"]},
        {"name": "fnDueDate", "module": "maintenance", "purpose": "Due dates", "pretick": true},
        {"name": "Payroll", "module": "crew", "sensitive": "crew payroll and bank details"}
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `version` | Saved with each connection's selection. |
| `type` | The bridge type (`mssql`). |
| `technical` | SQL `LIKE` patterns of tables hidden behind "Show technical tables" (catalog-wide, and per product). Patterns read as SQL Server reads them: `%`, `_`, and `[...]` sets (`[_]` is an underscore itself, `[a-z]` a range, `[^...]` any other character; a `[` with no `]` is just `[`). Ticking one on the setup screen shows a warning: the product may rebuild it, taking its access. |
| `products[].fingerprint`, `min_match` | The product is detected when at least `min_match` of these tables exist (any schema, case-insensitive). The best ratio wins. |
| `modules` | Groups on the screen, in order. Objects without a known module go under "Other (not used by Ask Chief)" ("Other tables" with `pretick_rest`). A module's `description` is shown beside it, as plain text. |
| `products[].pretick_rest` | The first time, every other table (one the catalog doesn't name) that holds rows, isn't technical and isn't excluded is pre-ticked too, whole. Empty tables, functions and tables with no known row count stay unticked. Never on later runs. |
| `products[].exclude` | `{"pattern", "reason"}`: a table the catalog doesn't name whose name matches the SQL `LIKE` pattern (case-insensitive, as `technical`) is shown unticked with the reason, as a `sensitive` object is, and never pre-ticked. A technical table stays behind "Show technical tables". Objects the catalog names are unaffected. |
| `objects[].database` | The object is in this other database on the same server (default: the connection's own). It is granted to the login's own user there, created when first needed, and listed in the same review with a `USE` line. |
| `objects[].schema` | Default `dbo`. |
| `objects[].pretick` | Ticked (Read) the first time. Never on later runs: objects the saved selection didn't know are shown as **new**, unticked. |
| `objects[].columns` | Only these columns are pre-ticked (a column-level grant). |
| `objects[].exclude_columns` | Every column but these, each shown with its reason. |
| `objects[].sensitive` | Shown unticked, with this reason. |
| `products[].files` | Where the product keeps attached files: `database` (optional), `schema` (default `dbo`), `table`, `key_column`, `data_column` (a `varbinary(max)`). When that table is ticked, the bridge offers `fetch_file` on the connection. |
| functions | List a scalar function like a table; ticked means `EXECUTE` on it, a table-valued one `SELECT`. |

Views are never listed or granted.

## What the screen grants

Only what is ticked: `SELECT` per table or per column, `INSERT, UPDATE` where
Write is ticked (never `DELETE`), `EXECUTE` on ticked scalar functions; a
`REVOKE` for everything else the login holds. No roles, no schema- or
database-wide grants. The exact statements are shown before they run, and
after applying the screen signs in as the login and checks its effective
permissions equal the selection.
