package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	_ "github.com/microsoft/go-mssqldb" // the "sqlserver" driver
	"github.com/microsoft/go-mssqldb/msdsn"
	// Shared memory (Windows on amd64/386; elsewhere the package is empty):
	// the driver tries it after TCP for a server on this machine given
	// without a port, so a SQL Server that takes no TCP connections (as
	// SSMS on the same machine reaches it) works too. Nothing to choose or
	// keep: each connection tries TCP, then shared memory.
	_ "github.com/microsoft/go-mssqldb/sharedmemory"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/sqladdr"
)

// MSSQL is a SQL Server connection.
type MSSQL struct {
	name, database string
	selMu          sync.RWMutex
	selection      *config.Selection
	onLostFn       func(from *config.Selection, lost []config.Grant) error
	conn           config.Connection
	mu             sync.RWMutex
	db             *sql.DB
	check          atomic.Pointer[Report]
}

// OpenMSSQL opens a SQL Server connection pool (connecting lazily) with the
// connection's login.
func OpenMSSQL(c config.Connection) (*MSSQL, error) {
	pw, err := c.Secret()
	if err != nil {
		return nil, err
	}
	db, err := openPool(c, c.User, pw)
	if err != nil {
		return nil, err
	}
	return &MSSQL{name: c.Name, database: c.Database, selection: c.Selection, conn: c, db: db}, nil
}

func openPool(c config.Connection, user, password string) (*sql.DB, error) {
	if c.Auth == "windows" {
		user, password = "", ""
		if !windowsAuthSupported {
			return nil, errors.New("Windows authentication needs the bridge to run on Windows")
		}
	}
	db, err := sql.Open("sqlserver", dsn(c, user, password))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	return db, nil
}

// SharedMemory says whether this build reaches a SQL Server on this machine
// through shared memory when TCP doesn't answer.
func SharedMemory() bool {
	for _, p := range msdsn.ProtocolParsers {
		if p.Protocol() == "lpc" {
			return true
		}
	}
	return false
}

// pool is the current connection pool (replaced when the password rotates).
func (m *MSSQL) pool() *sql.DB {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.db
}

// usePassword reopens the pool with a new password.
// UsePassword switches the connection to a new password (another
// connection sharing its login rotated it).
func (m *MSSQL) UsePassword(pw string) error { return m.usePassword(pw) }

func (m *MSSQL) usePassword(pw string) error {
	db, err := openPool(m.conn, m.conn.User, pw)
	if err != nil {
		return err
	}
	m.mu.Lock()
	old := m.db
	m.db = db
	m.mu.Unlock()
	return old.Close()
}

func dsn(c config.Connection, user, password string) string {
	// A named instance (SERVER\INSTANCE) is the URL's path; with a port,
	// the port is used and the instance name is only checked by the server.
	// The server may carry its port in any form people write it
	// (sqladdr); a port kept apart wins.
	a := sqladdr.Parse(c.Server)
	if c.Port != 0 {
		a.Port = c.Port
	}
	host, instance := a.Host, a.Instance
	if a.Port == 0 && instance == "" && strings.Contains(host, ":") {
		// The driver reads a bracketed IPv6 address only with its port;
		// the default instance's is 1433.
		a.Port = 1433
	}
	if a.Port != 0 {
		host = net.JoinHostPort(host, strconv.Itoa(a.Port))
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	q := url.Values{}
	q.Set("database", c.Database)
	q.Set("app name", "askchief-bridge")
	enc := c.Encrypt
	if enc == "" {
		enc = "true"
	}
	q.Set("encrypt", enc)
	// SQL Server 2016 and older on a Windows that was never updated speak
	// only TLS 1.0, which Go refuses unless asked (its default minimum is
	// 1.2), so the login itself fails, even with encrypt=false, which still
	// encrypts the login. Microsoft's own drivers accept 1.0; a server that
	// speaks 1.2 still gets 1.2 (the handshake protects the version chosen).
	q.Set("tlsmin", "1.0")
	if c.TrustServerCertificate {
		q.Set("TrustServerCertificate", "true")
	}
	u := url.URL{Scheme: "sqlserver", Host: host, RawQuery: q.Encode()}
	if instance != "" {
		u.Path = "/" + instance
	}
	if user != "" {
		u.User = url.UserPassword(user, password)
	}
	return u.String()
}

func (m *MSSQL) Name() string     { return m.name }
func (m *MSSQL) Type() string     { return "mssql" }
func (m *MSSQL) Database() string { return m.database }
func (m *MSSQL) Close() error     { return m.pool().Close() }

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
	rows, err := m.pool().QueryContext(ctx, listTablesSQL)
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
  AND HAS_PERMS_BY_NAME(QUOTENAME(@schema) + '.' + QUOTENAME(@name), 'OBJECT', 'SELECT', QUOTENAME(c.name), 'COLUMN') = 1
ORDER BY c.column_id`

// Describe lists the readable columns of one table or view.
func (m *MSSQL) Describe(ctx context.Context, schema, name string) ([]Column, error) {
	if schema == "" {
		schema = "dbo"
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	rows, err := m.pool().QueryContext(ctx, describeSQL, sql.Named("schema", schema), sql.Named("name", name))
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
	return runQuery(ctx, m.pool(), sqlText, params)
}

// GrantsDigest hashes what the login can read.
func (m *MSSQL) GrantsDigest(ctx context.Context) (string, error) {
	tables, err := m.ListTables(ctx)
	if err != nil {
		return "", err
	}
	return digest(tables), nil
}
