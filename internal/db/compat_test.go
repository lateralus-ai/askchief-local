// SQL Server 2017's (and older servers') self-generated certificate has a
// negative serial number, which Go refuses to parse unless told otherwise;
// the bridge's main package sets the same.
//go:debug x509negativeserial=1

package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/grants"
	"github.com/lateralus-ai/askchief-local/internal/sqlguard"
)

// TestCompatibility is the compatibility matrix's check (needs
// ASKCHIEF_COMPAT_SERVER "host" or "host:port" or "host\INSTANCE", and
// ASKCHIEF_COMPAT_SA_PASSWORD; ASKCHIEF_COMPAT_ENCRYPT true|false|disable,
// ASKCHIEF_COMPAT_TRUST=1, ASKCHIEF_COMPAT_COLLATION): on that SQL Server, the
// setup's own steps (an admin connection, a new login, grants for a selection
// with a column-limited table) and then the bridge's own connection as that
// login (tables, columns, Greek text, the row cap, a refused write, reading
// without locks at READ UNCOMMITTED, the permission self-check).
func TestCompatibility(t *testing.T) {
	server := os.Getenv("ASKCHIEF_COMPAT_SERVER")
	if server == "" {
		t.Skip("ASKCHIEF_COMPAT_SERVER not set")
	}
	ctx := context.Background()
	conn := config.Connection{Name: "compat", Type: "mssql", Database: "master",
		Encrypt: os.Getenv("ASKCHIEF_COMPAT_ENCRYPT"), TrustServerCertificate: os.Getenv("ASKCHIEF_COMPAT_TRUST") == "1"}
	host, port, hasPort := strings.Cut(server, ":")
	conn.Server = host
	if hasPort {
		conn.Port, _ = strconv.Atoi(port)
	}
	admin, err := OpenAdmin(ctx, conn, "sa", os.Getenv("ASKCHIEF_COMPAT_SA_PASSWORD"))
	if err != nil {
		t.Fatalf("admin connection: %v", err)
	}
	defer admin.Close()
	var version string
	if err := admin.DB().QueryRowContext(ctx, "SELECT CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(50)) + ' ' + CAST(SERVERPROPERTY('Edition') AS nvarchar(100))").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("SQL Server %s, encrypt=%q trust=%v", version, conn.Encrypt, conn.TrustServerCertificate)

	dbName := "askchief_compat"
	create := fmt.Sprintf("IF DB_ID('%s') IS NOT NULL BEGIN ALTER DATABASE %s SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE %s; END; CREATE DATABASE %s", dbName, dbName, dbName, dbName)
	if c := os.Getenv("ASKCHIEF_COMPAT_COLLATION"); c != "" {
		create += " COLLATE " + c
	}
	mustExecAdmin(t, admin, create)
	conn.Database = dbName
	a2, err := OpenAdmin(ctx, conn, "sa", os.Getenv("ASKCHIEF_COMPAT_SA_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	for _, q := range []string{
		"CREATE TABLE dbo.[ΠΛΟΙΑ] (ID int PRIMARY KEY, [ΟΝΟΜΑ] nvarchar(50), IMO nvarchar(10))",
		"INSERT INTO dbo.[ΠΛΟΙΑ] VALUES (1, N'Πλοίο ένα', '9000001'), (2, N'Δεύτερο', '9000002')",
		"CREATE TABLE dbo.crew (ID int PRIMARY KEY, NAME nvarchar(50), PASSPORT nvarchar(20))",
		"INSERT INTO dbo.crew VALUES (1, N'Νίκος', 'X123')",
		"CREATE TABLE dbo.payroll (ID int, AMOUNT money)",
		"CREATE TABLE dbo.big (ID int)",
		"INSERT INTO dbo.big SELECT TOP 6000 ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) FROM sys.all_objects a CROSS JOIN sys.all_objects b",
	} {
		mustExecAdmin(t, a2, q)
	}
	login := "askchief_compat"
	pw, _ := NewPassword()
	if _, err := a2.EnsureLogin(ctx, login, pw, false, false); err != nil {
		t.Fatalf("creating the login: %v", err)
	}
	defer func() { _, _ = a2.DropLogin(ctx, login) }()
	sel := &config.Selection{Objects: []config.Grant{
		{Schema: "dbo", Name: "ΠΛΟΙΑ", Kind: "table", Read: true},
		{Schema: "dbo", Name: "crew", Kind: "table", Read: true, Columns: []string{"ID", "NAME"}},
		{Schema: "dbo", Name: "big", Kind: "table", Read: true},
	}}
	user, err := a2.UserFor(ctx, login)
	if err != nil {
		t.Fatal(err)
	}
	current, err := a2.Permissions(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := a2.Apply(ctx, grants.Script(user, current, grants.Desired(sel.Objects))); err != nil {
		t.Fatalf("applying grants: %v", err)
	}

	bc := conn
	bc.User, bc.Password, bc.Selection = login, pw, sel
	m, err := OpenMSSQL(bc)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	tables, err := m.ListTables(ctx)
	if err != nil {
		t.Fatalf("listing tables: %v", err)
	}
	var names []string
	for _, tb := range tables {
		names = append(names, tb.Name)
	}
	if got := strings.Join(names, ","); !strings.Contains(got, "ΠΛΟΙΑ") || !strings.Contains(got, "crew") || strings.Contains(got, "payroll") {
		t.Fatalf("tables the login sees: %s", got)
	}
	cols, err := m.Describe(ctx, "dbo", "crew")
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) != 2 {
		t.Fatalf("crew columns the login sees: %+v", cols)
	}
	res, err := m.Query(ctx, "SELECT [ΟΝΟΜΑ] FROM dbo.[ΠΛΟΙΑ] WHERE ID = @id", map[string]any{"id": 1})
	if err != nil {
		t.Fatalf("Greek query: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0][0]) != "Πλοίο ένα" {
		t.Fatalf("Greek text came back as %v", res.Rows)
	}
	if _, err := m.Query(ctx, "SELECT PASSPORT FROM dbo.crew", nil); err == nil {
		t.Fatal("read a column that was not granted")
	}
	if _, err := m.Query(ctx, "SELECT * FROM dbo.payroll", nil); err == nil {
		t.Fatal("read a table that was not granted")
	}
	if _, err := m.Query(ctx, "DELETE FROM dbo.big", nil); !errors.Is(err, sqlguard.ErrRefused) {
		t.Fatalf("a write was not refused: %v", err)
	}
	big, err := m.Query(ctx, "SELECT ID FROM dbo.big", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !big.Truncated || len(big.Rows) != MaxRows {
		t.Fatalf("row cap: %d rows, truncated %v", len(big.Rows), big.Truncated)
	}
	// Without locks: the query's session is READ UNCOMMITTED (a login sees
	// its own session in sys.dm_exec_sessions), and a row another session
	// holds an uncommitted write on is read at once, not after the lock
	// timeout. On one core: its own OPTION (…) gets MAXDOP 1 and still runs.
	iso, err := m.Query(ctx, "SELECT transaction_isolation_level FROM sys.dm_exec_sessions WHERE session_id = @@SPID OPTION (RECOMPILE)", nil)
	if err != nil {
		t.Fatalf("isolation level: %v", err)
	}
	if len(iso.Rows) != 1 || fmt.Sprint(iso.Rows[0][0]) != "1" {
		t.Fatalf("isolation level %v, want 1 (READ UNCOMMITTED)", iso.Rows)
	}
	writer, err := a2.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, "UPDATE dbo.big SET ID = -ID WHERE ID = 1"); err != nil {
		t.Fatal(err)
	}
	dirty, err := m.Query(ctx, "SELECT ID FROM dbo.big WHERE ID = -1", nil)
	_ = writer.Rollback()
	if err != nil {
		t.Fatalf("a read waited on another session's write: %v", err)
	}
	if len(dirty.Rows) != 1 {
		t.Fatalf("uncommitted row not read without locks: %v", dirty.Rows)
	}
	if r := m.SelfCheck(ctx); !r.OK || r.Error != "" {
		t.Fatalf("self-check: %+v", r)
	}
}

func mustExecAdmin(t *testing.T, a *Admin, q string) {
	t.Helper()
	if _, err := a.DB().Exec(q); err != nil {
		t.Fatalf("%q: %v", q, err)
	}
}
