// Package db runs the bridge's read-only tools against a local database.
//
// Every query is checked by sqlguard, runs inside a transaction that is
// always rolled back, under a timeout, and returns at most MaxRows rows and
// about MaxResultBytes of data. The database login's own grants are the final
// limit: the bridge can never see more than the customer granted.
//
// So that a query cannot stall the customer's ERP server (SQL Server, the
// only database type the bridge supports), it also runs:
//
//   - without locks: its transaction is READ UNCOMMITTED, which is NOLOCK on
//     every table it reads, so it never waits on the ERP's writes nor blocks
//     them (sqlguard refuses the table hints that would take locks again);
//   - on one CPU core: sqlguard.Limit ends it with OPTION (MAXDOP 1).
//
// Nothing else runs text from the relay: list_tables, describe and the file
// reads are fixed statements with bound parameters.
package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/sqlguard"
)

// Limits on one query.
const (
	QueryTimeout   = 30 * time.Second
	LockTimeoutMS  = 10000
	MaxRows        = 5000
	MaxResultBytes = 8 << 20
	MaxCellBytes   = 64 << 10
)

// sessionSetup runs on a query's connection before its transaction: the
// lock timeout (for the schema locks even a read without locks takes) and
// the isolation level its transaction then runs at, READ UNCOMMITTED: the
// same as NOLOCK on every table, so the query neither waits on the ERP's
// writes nor blocks them. The bridge's own statement: sqlguard refuses SET
// in a query.
var sessionSetup = fmt.Sprintf("SET LOCK_TIMEOUT %d; SET TRANSACTION ISOLATION LEVEL READ UNCOMMITTED", LockTimeoutMS)

// Source is one local connection the bridge's tools run on.
type Source interface {
	Name() string
	Type() string
	Database() string
	ListTables(ctx context.Context) ([]Table, error)
	Describe(ctx context.Context, schema, name string) ([]Column, error)
	Query(ctx context.Context, sqlText string, params map[string]any) (*Result, error)
	GrantsDigest(ctx context.Context) (string, error)
	Close() error
}

// Table is an object the login can read: a table, a view or a function.
type Table struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	// Kind is "table", "view", "function" or "table_function".
	Kind string `json:"kind"`
	// Rows is the approximate row count of a table, when known.
	Rows *int64 `json:"rows,omitempty"`
	// AllColumns is false when only some of its columns are readable.
	AllColumns bool `json:"all_columns"`
}

// Column is a column the login can read.
type Column struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	MaxLength int    `json:"max_length,omitempty"`
	Nullable  bool   `json:"nullable"`
}

// Result is a query's answer: column names and types, then rows of values
// (numbers, strings, booleans, null; times as RFC 3339; binary as base64).
type Result struct {
	Columns   []Column `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"row_count"`
	Truncated bool     `json:"truncated"`
	// Note says why the result is truncated, when it is.
	Note string `json:"note,omitempty"`
}

// runQuery is the engine shared by every SQL Server source: the guard and
// MAXDOP 1 (sqlguard.Limit), a connection with a lock timeout at READ
// UNCOMMITTED (sessionSetup), a transaction always rolled back, capped
// reading. It takes the *sql.DB so tests can hand it a fake driver.
func runQuery(ctx context.Context, db *sql.DB, sqlText string, params map[string]any) (*Result, error) {
	sqlText, err := sqlguard.Limit(sqlText)
	if err != nil {
		return nil, err
	}
	args, err := namedArgs(params)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, sessionSetup); err != nil {
		return nil, err
	}
	// Begun at the session's isolation level, READ UNCOMMITTED from the
	// setup above (go-mssqldb refuses TxOptions.ReadOnly).
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Always rolled back: nothing a query does is ever kept.
	defer tx.Rollback() //nolint:errcheck
	rows, err := tx.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return readRows(rows)
}

func readRows(rows *sql.Rows) (*Result, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	res := &Result{Columns: make([]Column, len(types)), Rows: [][]any{}}
	for i, t := range types {
		nullable, _ := t.Nullable()
		res.Columns[i] = Column{Name: t.Name(), Type: strings.ToLower(t.DatabaseTypeName()), Nullable: nullable}
	}
	size := 0
	for rows.Next() {
		if res.RowCount >= MaxRows {
			res.Truncated = true
			res.Note = fmt.Sprintf("more than %d rows; narrow the query", MaxRows)
			break
		}
		vals := make([]any, len(types))
		ptrs := make([]any, len(types))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]any, len(types))
		for i, v := range vals {
			row[i] = convert(res.Columns[i].Type, v)
		}
		b, _ := json.Marshal(row)
		if size+len(b) > MaxResultBytes {
			res.Truncated = true
			res.Note = fmt.Sprintf("more than %d MB of data; select fewer columns or rows", MaxResultBytes>>20)
			break
		}
		size += len(b)
		res.Rows = append(res.Rows, row)
		res.RowCount++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

// convert makes a scanned value JSON-safe, by the column's database type.
func convert(dbType string, v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		switch dbType {
		case "decimal", "numeric", "money", "smallmoney":
			return string(x) // exact, as the database wrote it
		case "uniqueidentifier":
			if len(x) == 16 {
				return guid(x)
			}
		case "varbinary", "binary", "image", "timestamp", "rowversion":
			if len(x) > MaxCellBytes {
				return fmt.Sprintf("(binary, %d bytes, not shown)", len(x))
			}
			return base64.StdEncoding.EncodeToString(x)
		}
		return clip(string(x))
	case string:
		return clip(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
		return x
	case float32:
		return float64(x)
	default:
		return x
	}
}

func clip(s string) string {
	if len(s) > MaxCellBytes {
		return s[:MaxCellBytes] + "… (cut)"
	}
	return s
}

// guid formats SQL Server's uniqueidentifier bytes, whose first three groups
// are little-endian.
func guid(b []byte) string {
	o := []byte{b[3], b[2], b[1], b[0], b[5], b[4], b[7], b[6]}
	o = append(o, b[8:16]...)
	h := hex.EncodeToString(o)
	return strings.ToUpper(h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32])
}

// namedArgs binds params by name (@name in the query). Whole JSON numbers
// become integers.
func namedArgs(params map[string]any) ([]any, error) {
	args := make([]any, 0, len(params))
	for k, v := range params {
		name := strings.TrimPrefix(k, "@")
		if !validParam(name) {
			return nil, fmt.Errorf("%w: bad parameter name %q", sqlguard.ErrRefused, k)
		}
		switch x := v.(type) {
		case float64:
			if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
				v = int64(x)
			}
		case string, bool, nil, int64, int:
		default:
			return nil, fmt.Errorf("%w: parameter %q must be a string, number, boolean or null", sqlguard.ErrRefused, k)
		}
		args = append(args, sql.Named(name, v))
	}
	return args, nil
}

func validParam(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i, r := range s {
		if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// digest hashes a list of readable objects, so the relay can tell when the
// grants changed.
func digest(tables []Table) string {
	h := sha256.New()
	for _, t := range tables {
		fmt.Fprintf(h, "%s.%s:%s:%v\n", t.Schema, t.Name, t.Kind, t.AllColumns)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ErrNotFound is returned by Describe for an object the login can't see.
var ErrNotFound = errors.New("no such table, or not readable")
