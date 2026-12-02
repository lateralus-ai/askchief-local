package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/grants"
)

// Admin is a connection made with an administrator's login, used only by the
// configuration screen while it runs: to list the database's objects, create
// the bridge's login and apply its grants. Its credentials are never stored.
type Admin struct {
	db       *sql.DB
	database string
}

// OpenAdmin connects with an administrator's login (or, with Windows
// authentication, the account running the screen) and checks the connection.
func OpenAdmin(ctx context.Context, c config.Connection, user, password string) (*Admin, error) {
	db, err := openPool(c, user, password)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	if err := db.PingContext(pctx); err != nil {
		db.Close()
		return nil, err
	}
	return &Admin{db: db, database: c.Database}, nil
}

// Close closes the administrator's connection.
func (a *Admin) Close() error { return a.db.Close() }

// Object is a table or function in the database, for the screen.
type Object struct {
	// Database is set for an object in another database on the same server.
	Database string `json:"database,omitempty"`
	Schema   string `json:"schema"`
	Name     string `json:"name"`
	// Kind is "table", "function" (scalar) or "table_function".
	Kind    string   `json:"kind"`
	Rows    *int64   `json:"rows,omitempty"`
	Columns []string `json:"columns,omitempty"`
}

// Key names the object as schema.name, or database.schema.name for one in
// another database.
func (o Object) Key() string {
	if o.Database != "" {
		return o.Database + "." + o.Schema + "." + o.Name
	}
	return o.Schema + "." + o.Name
}

const inventorySQL = `
SELECT s.name, o.name, RTRIM(o.type),
       (SELECT SUM(p.rows) FROM sys.partitions p WHERE p.object_id = o.object_id AND p.index_id IN (0, 1))
FROM sys.objects o
JOIN sys.schemas s ON s.schema_id = o.schema_id
WHERE o.is_ms_shipped = 0 AND o.type IN ('U', 'FN', 'IF', 'TF')
ORDER BY s.name, o.name`

const inventoryColumnsSQL = `
SELECT s.name, o.name, c.name
FROM sys.columns c
JOIN sys.objects o ON o.object_id = c.object_id
JOIN sys.schemas s ON s.schema_id = o.schema_id
WHERE o.is_ms_shipped = 0 AND o.type = 'U'
ORDER BY s.name, o.name, c.column_id`

var objectKinds = map[string]string{"U": "table", "FN": "function", "IF": "table_function", "TF": "table_function"}

// Inventory lists the database's tables (with their columns and row counts)
// and functions. Views are left out: they are never granted.
func (a *Admin) Inventory(ctx context.Context) ([]Object, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, inventorySQL)
	if err != nil {
		return nil, err
	}
	var out []Object
	index := map[string]int{}
	for rows.Next() {
		var o Object
		var typ string
		var n sql.NullInt64
		if err := rows.Scan(&o.Schema, &o.Name, &typ, &n); err != nil {
			rows.Close()
			return nil, err
		}
		o.Kind = objectKinds[typ]
		if n.Valid && typ == "U" {
			v := n.Int64
			o.Rows = &v
		}
		index[strings.ToLower(o.Key())] = len(out)
		out = append(out, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	crow, err := a.db.QueryContext(ctx, inventoryColumnsSQL)
	if err != nil {
		return nil, err
	}
	defer crow.Close()
	for crow.Next() {
		var s, t, c string
		if err := crow.Scan(&s, &t, &c); err != nil {
			return nil, err
		}
		if i, ok := index[strings.ToLower(s+"."+t)]; ok {
			out[i].Columns = append(out[i].Columns, c)
		}
	}
	return out, crow.Err()
}

const permsSQL = `
SELECT s.name, o.name, ISNULL(c.name, ''), dp.permission_name, dp.state
FROM sys.database_permissions dp
JOIN sys.objects o ON o.object_id = dp.major_id
JOIN sys.schemas s ON s.schema_id = o.schema_id
LEFT JOIN sys.columns c ON dp.minor_id > 0 AND c.object_id = dp.major_id AND c.column_id = dp.minor_id
WHERE dp.class = 1 AND dp.grantee_principal_id = DATABASE_PRINCIPAL_ID(@p)`

// Permissions lists the object and column permissions a database user (or
// role, such as public) holds directly.
func (a *Admin) Permissions(ctx context.Context, principal string) ([]grants.Perm, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, permsSQL, sql.Named("p", principal))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []grants.Perm
	for rows.Next() {
		var p grants.Perm
		var state string
		if err := rows.Scan(&p.Schema, &p.Object, &p.Column, &p.Permission, &state); err != nil {
			return nil, err
		}
		p.Deny = state == "D"
		out = append(out, p)
	}
	return out, rows.Err()
}

const wideSQL = `
SELECT (CASE dp.class WHEN 0 THEN N'DATABASE' ELSE N'SCHEMA::' + SCHEMA_NAME(dp.major_id) COLLATE DATABASE_DEFAULT END
        + N' ' + dp.permission_name COLLATE DATABASE_DEFAULT) COLLATE DATABASE_DEFAULT
FROM sys.database_permissions dp
WHERE dp.class IN (0, 3) AND dp.state IN ('G', 'W') AND dp.permission_name <> 'CONNECT'
  AND dp.grantee_principal_id = DATABASE_PRINCIPAL_ID(@p)
UNION ALL
SELECT (N'ROLE ' + r.name COLLATE DATABASE_DEFAULT) COLLATE DATABASE_DEFAULT
FROM sys.database_role_members m
JOIN sys.database_principals r ON r.principal_id = m.role_principal_id
WHERE m.member_principal_id = DATABASE_PRINCIPAL_ID(@p)`

// WideGrants lists what a user holds beyond object permissions: database-
// or schema-wide permissions and role memberships. The screen shows them; it
// doesn't remove them (a DBA may have granted them on purpose).
func (a *Admin) WideGrants(ctx context.Context, principal string) ([]string, error) {
	return a.strings(ctx, wideSQL, sql.Named("p", principal))
}

// PublicReadable lists objects anyone in the database can read through the
// public role, which the bridge's login inherits.
func (a *Admin) PublicReadable(ctx context.Context) ([]string, error) {
	perms, err := a.Permissions(ctx, "public")
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range perms {
		if p.Deny || (p.Permission != "SELECT" && p.Permission != "EXECUTE") {
			continue
		}
		k := p.Schema + "." + p.Object
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out, nil
}

func (a *Admin) strings(ctx context.Context, q string, args ...any) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// EnsureLogin creates the bridge's login and its database user, or, for a
// login that exists, resets its password. With windows, the login is the
// Windows account name and has no password. It reports whether the login was
// created.
func (a *Admin) EnsureLogin(ctx context.Context, name, password string, windows, keepPassword bool) (created bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var sid sql.NullInt64
	if err := a.db.QueryRowContext(ctx, "SELECT SUSER_ID(@n)", sql.Named("n", name)).Scan(&sid); err != nil {
		return false, err
	}
	switch {
	case !sid.Valid && windows:
		_, err = a.db.ExecContext(ctx, fmt.Sprintf("CREATE LOGIN %s FROM WINDOWS WITH DEFAULT_DATABASE = %s",
			grants.Quote(name), grants.Quote(a.database)))
		created = true
	case !sid.Valid:
		_, err = a.db.ExecContext(ctx, fmt.Sprintf("CREATE LOGIN %s WITH PASSWORD = %s, CHECK_POLICY = ON, CHECK_EXPIRATION = OFF, DEFAULT_DATABASE = %s",
			grants.Quote(name), literal(password), grants.Quote(a.database)))
		created = true
	case !windows && !keepPassword:
		_, err = a.db.ExecContext(ctx, fmt.Sprintf("ALTER LOGIN %s WITH PASSWORD = %s", grants.Quote(name), literal(password)))
	}
	if err != nil {
		return false, err
	}
	var uid sql.NullInt64
	if err := a.db.QueryRowContext(ctx, "SELECT DATABASE_PRINCIPAL_ID(@n)", sql.Named("n", name)).Scan(&uid); err != nil {
		return created, err
	}
	if !uid.Valid {
		if _, err := a.db.ExecContext(ctx, fmt.Sprintf("CREATE USER %s FOR LOGIN %s", grants.Quote(name), grants.Quote(name))); err != nil {
			return created, err
		}
	}
	return created, nil
}

// UserFor returns the database user a login maps to in this database.
func (a *Admin) UserFor(ctx context.Context, login string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var user sql.NullString
	err := a.db.QueryRowContext(ctx, `
SELECT dp.name FROM sys.database_principals dp
JOIN sys.server_principals sp ON sp.sid = dp.sid
WHERE sp.name = @n`, sql.Named("n", login)).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !user.Valid) {
		return "", fmt.Errorf("the login %q has no user in database %q", login, a.database)
	}
	return user.String, err
}

// Apply runs grant statements in one transaction: all of them, or none.
func (a *Admin) Apply(ctx context.Context, statements []string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, s := range statements {
		if !strings.HasPrefix(s, "GRANT ") && !strings.HasPrefix(s, "REVOKE ") {
			tx.Rollback() //nolint:errcheck
			return fmt.Errorf("refusing a statement that is not a GRANT or REVOKE: %s", s)
		}
		if _, err := tx.ExecContext(ctx, s); err != nil {
			tx.Rollback() //nolint:errcheck
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return tx.Commit()
}

// literal makes an N'…' string literal.
func literal(s string) string { return "N'" + strings.ReplaceAll(s, "'", "''") + "'" }

const passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789-_.~!#%^*+="

// NewPassword makes a random 40-character password with upper and lower case
// letters, digits and symbols (SQL Server's password policy), and no quote or
// bracket.
func NewPassword() (string, error) {
	for {
		b := make([]byte, 40)
		for i := range b {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(passwordAlphabet))))
			if err != nil {
				return "", err
			}
			b[i] = passwordAlphabet[n.Int64()]
		}
		s := string(b)
		if strings.ContainsAny(s, "ABCDEFGHJKLMNPQRSTUVWXYZ") && strings.ContainsAny(s, "abcdefghijkmnopqrstuvwxyz") &&
			strings.ContainsAny(s, "23456789") && strings.ContainsAny(s, "-_.~!#%^*+=") {
			return s, nil
		}
	}
}

// DB is the underlying connection pool.
func (a *Admin) DB() *sql.DB { return a.db }

// LoginExists reports whether a server login of this name exists.
func (a *Admin) LoginExists(ctx context.Context, name string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var sid sql.NullInt64
	if err := a.db.QueryRowContext(ctx, "SELECT SUSER_ID(@n)", sql.Named("n", name)).Scan(&sid); err != nil {
		return false, err
	}
	return sid.Valid, nil
}

// DropLogin removes the bridge's database user from this database and then
// its login from the server, when they exist. It reports what it dropped.
func (a *Admin) DropLogin(ctx context.Context, login string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var done []string
	var user sql.NullString
	err := a.db.QueryRowContext(ctx, `
SELECT dp.name FROM sys.database_principals dp
JOIN sys.server_principals sp ON sp.sid = dp.sid
WHERE sp.name = @n`, sql.Named("n", login)).Scan(&user)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if user.Valid && user.String != "" {
		if _, err := a.db.ExecContext(ctx, "DROP USER "+grants.Quote(user.String)); err != nil {
			return done, fmt.Errorf("dropping the database user %s: %w", user.String, err)
		}
		done = append(done, "user "+user.String)
	}
	var sid sql.NullInt64
	if err := a.db.QueryRowContext(ctx, "SELECT SUSER_ID(@n)", sql.Named("n", login)).Scan(&sid); err != nil {
		return done, err
	}
	if sid.Valid {
		// Sessions still open with it (a stopped service's, closing) would
		// stop the drop: end them.
		var spids []int
		rows, err := a.db.QueryContext(ctx, "SELECT session_id FROM sys.dm_exec_sessions WHERE login_name = @n AND session_id <> @@SPID", sql.Named("n", login))
		if err != nil {
			return done, err
		}
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err == nil {
				spids = append(spids, id)
			}
		}
		rows.Close()
		for _, id := range spids {
			a.db.ExecContext(ctx, fmt.Sprintf("KILL %d", id)) //nolint:errcheck // gone already is fine
		}
		if _, err := a.db.ExecContext(ctx, "DROP LOGIN "+grants.Quote(login)); err != nil {
			return done, fmt.Errorf("dropping the login %s: %w", login, err)
		}
		done = append(done, "login "+login)
	}
	return done, nil
}

// Database is a database on the server, for the screen's pick-list.
type Database struct {
	Name string
	// System: master, tempdb, model or msdb.
	System bool
	// Tables are the database's table names, read when the login can enter
	// it (nil otherwise): enough to recognise a product.
	Tables []string
	// Unread: a user database this login can see but not read inside (no
	// access, or its tables couldn't be listed), so what it is isn't known.
	Unread bool
}

// maxProbed caps how many databases have their tables read to recognise a
// product.
const maxProbed = 50

// Databases lists the server's online databases, and reads the table names
// of each user database the login can enter. A database it can't read is
// listed without them.
func (a *Admin) Databases(ctx context.Context) ([]Database, error) {
	qctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	rows, err := a.db.QueryContext(qctx,
		`SELECT name, database_id, ISNULL(HAS_DBACCESS(name), 0) FROM sys.databases WHERE state = 0 ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var out []Database
	var access []bool
	for rows.Next() {
		var d Database
		var id, ok int
		if err := rows.Scan(&d.Name, &id, &ok); err != nil {
			rows.Close()
			return nil, err
		}
		d.System = id <= 4
		out = append(out, d)
		access = append(access, ok == 1)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	probed := 0
	for i := range out {
		if out[i].System || probed >= maxProbed {
			continue
		}
		if !access[i] {
			out[i].Unread = true
			continue
		}
		probed++
		q := "SELECT name FROM " + quoteName(out[i].Name) + ".sys.tables"
		if names, err := a.strings(ctx, q); err == nil {
			out[i].Tables = names
		} else {
			out[i].Unread = true
		}
	}
	return out, nil
}

// quoteName quotes an identifier as T-SQL's QUOTENAME does.
func quoteName(s string) string { return "[" + strings.ReplaceAll(s, "]", "]]") + "]" }

// revokedAlready: a REVOKE that found nothing to revoke, its object or its
// user gone already (the Windows sign-in's login, say, never made because
// the service was never installed).
func revokedAlready(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "Cannot find the object") || strings.Contains(msg, "Cannot find the user")
}

// Remove runs a database's removal (grants.Removal) on one connection, so
// each USE holds for what follows it. A REVOKE of an object or a user no
// longer there is skipped (revokedAlready); the login's other sessions (a stopping service's) are ended
// before the login is dropped.
func (a *Admin) Remove(ctx context.Context, login string, statements []string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	conn, err := a.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	for _, s := range statements {
		switch {
		case strings.HasPrefix(s, "USE "), strings.HasPrefix(s, "IF DATABASE_PRINCIPAL_ID("):
		case strings.HasPrefix(s, "REVOKE "):
			if _, err := conn.ExecContext(ctx, s); err != nil {
				if revokedAlready(err) {
					continue
				}
				return fmt.Errorf("%s: %w", s, err)
			}
			continue
		case strings.HasPrefix(s, "IF SUSER_ID("):
			rows, err := conn.QueryContext(ctx, "SELECT session_id FROM sys.dm_exec_sessions WHERE login_name = @n AND session_id <> @@SPID", sql.Named("n", login))
			if err != nil {
				return err
			}
			var spids []int
			for rows.Next() {
				var id int
				if rows.Scan(&id) == nil {
					spids = append(spids, id)
				}
			}
			rows.Close()
			for _, id := range spids {
				conn.ExecContext(ctx, fmt.Sprintf("KILL %d", id)) //nolint:errcheck // gone already is fine
			}
		default:
			return fmt.Errorf("refusing a statement a removal doesn't make: %s", s)
		}
		if _, err := conn.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}
