package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strconv"

	_ "github.com/microsoft/go-mssqldb" // the "sqlserver" driver

	"github.com/lateralus-ai/askchief-local/internal/config"
)

// MSSQL is a SQL Server connection.
type MSSQL struct {
	name, database string
	db             *sql.DB
}

// OpenMSSQL opens a SQL Server connection pool (connecting lazily).
func OpenMSSQL(c config.Connection) (*MSSQL, error) {
	db, err := sql.Open("sqlserver", dsn(c))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	return &MSSQL{name: c.Name, database: c.Database, db: db}, nil
}

func dsn(c config.Connection) string {
	host := c.Server
	if c.Port != 0 {
		host += ":" + strconv.Itoa(c.Port)
	}
	q := url.Values{}
	q.Set("database", c.Database)
	q.Set("app name", "askchief-bridge")
	enc := c.Encrypt
	if enc == "" {
		enc = "true"
	}
	q.Set("encrypt", enc)
	if c.TrustServerCertificate {
		q.Set("TrustServerCertificate", "true")
	}
	u := url.URL{Scheme: "sqlserver", User: url.UserPassword(c.User, c.Password), Host: host, RawQuery: q.Encode()}
	return u.String()
}

func (m *MSSQL) Name() string     { return m.name }
func (m *MSSQL) Type() string     { return "mssql" }
func (m *MSSQL) Database() string { return m.database }
func (m *MSSQL) Close() error     { return m.db.Close() }

// The objects a login can see in SQL Server's catalog are exactly those it
// holds some permission on, so this lists only what was granted (including
// anything granted to the public role).
const listTablesSQL = `
SELECT s.name, o.name, RTRIM(o.type),
       (SELECT SUM(p.rows) FROM sys.partitions p WHERE p.object_id = o.object_id AND p.index_id IN (0, 1)),
       CASE WHEN o.type = 'FN'
            THEN HAS_PERMS_BY_NAME(QUOTENAME(s.name) + '.' + QUOTENAME(o.name), 'OBJECT', 'EXECUTE')
            ELSE HAS_PERMS_BY_NAME(QUOTENAME(s.name) + '.' + QUOTENAME(o.name), 'OBJECT', 'SELECT') END
FROM sys.objects o
JOIN sys.schemas s ON s.schema_id = o.schema_id
WHERE o.is_ms_shipped = 0 AND o.type IN ('U', 'V', 'FN', 'IF', 'TF')
ORDER BY s.name, o.name`

var kinds = map[string]string{"U": "table", "V": "view", "FN": "function", "IF": "table_function", "TF": "table_function"}

// ListTables lists the tables, views and functions the login can read.
func (m *MSSQL) ListTables(ctx context.Context) ([]Table, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	rows, err := m.db.QueryContext(ctx, listTablesSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Table{}
	for rows.Next() {
		var t Table
		var typ string
		var count sql.NullInt64
		var all sql.NullInt64
		if err := rows.Scan(&t.Schema, &t.Name, &typ, &count, &all); err != nil {
			return nil, err
		}
		t.Kind = kinds[typ]
		if count.Valid && (typ == "U") {
			n := count.Int64
			t.Rows = &n
		}
		t.AllColumns = all.Valid && all.Int64 == 1
		out = append(out, t)
	}
	return out, rows.Err()
}

const describeSQL = `
SELECT c.name, t.name, c.max_length, c.is_nullable
FROM sys.columns c
JOIN sys.types t ON t.user_type_id = c.user_type_id
WHERE c.object_id = OBJECT_ID(QUOTENAME(@schema) + '.' + QUOTENAME(@name))
  AND HAS_PERMS_BY_NAME(QUOTENAME(@schema) + '.' + QUOTENAME(@name), 'OBJECT', 'SELECT', c.name, 'COLUMN') = 1
ORDER BY c.column_id`

// Describe lists the readable columns of one table or view.
func (m *MSSQL) Describe(ctx context.Context, schema, name string) ([]Column, error) {
	if schema == "" {
		schema = "dbo"
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	rows, err := m.db.QueryContext(ctx, describeSQL, sql.Named("schema", schema), sql.Named("name", name))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Column{}
	for rows.Next() {
		var c Column
		var maxLen int
		if err := rows.Scan(&c.Name, &c.Type, &maxLen, &c.Nullable); err != nil {
			return nil, err
		}
		if maxLen > 0 {
			c.MaxLength = maxLen
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s.%s: %w", schema, name, ErrNotFound)
	}
	return out, nil
}

// Query runs one read-only query (see runQuery).
func (m *MSSQL) Query(ctx context.Context, sqlText string, params map[string]any) (*Result, error) {
	return runQuery(ctx, m.db, sqlText, params)
}

// GrantsDigest hashes what the login can read.
func (m *MSSQL) GrantsDigest(ctx context.Context) (string, error) {
	tables, err := m.ListTables(ctx)
	if err != nil {
		return "", err
	}
	return digest(tables), nil
}
