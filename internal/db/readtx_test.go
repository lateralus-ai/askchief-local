package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

// recorder is a database/sql driver that records what reaches the server:
// each statement in order, and the options each transaction began with.
// Every query answers one row holding int64(7).
type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) log(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, s)
}

func (r *recorder) Open(string) (driver.Conn, error) { return &recConn{r}, nil }

type recConn struct{ r *recorder }

func (c *recConn) Prepare(string) (driver.Stmt, error) { panic("not used") }
func (c *recConn) Close() error                        { return nil }
func (c *recConn) Begin() (driver.Tx, error)           { panic("BeginTx is used") }
func (c *recConn) BeginTx(_ context.Context, o driver.TxOptions) (driver.Tx, error) {
	c.r.log("BEGIN " + sql.IsolationLevel(o.Isolation).String())
	return recTx{c.r}, nil
}
func (c *recConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.r.log(q)
	return driver.RowsAffected(0), nil
}
func (c *recConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.r.log(q)
	return &recRows{}, nil
}
func (c *recConn) CheckNamedValue(*driver.NamedValue) error { return nil }

type recTx struct{ r *recorder }

func (t recTx) Commit() error   { t.r.log("COMMIT"); return nil }
func (t recTx) Rollback() error { t.r.log("ROLLBACK"); return nil }

type recRows struct{ done bool }

func (r *recRows) Columns() []string { return []string{"N"} }
func (r *recRows) Close() error      { return nil }
func (r *recRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = int64(7)
	return nil
}

func recordingDB(t *testing.T) (*sql.DB, *recorder) {
	r := &recorder{}
	db := sql.OpenDB(connector{r})
	t.Cleanup(func() { db.Close() })
	return db, r
}

type connector struct{ r *recorder }

func (c connector) Connect(context.Context) (driver.Conn, error) { return &recConn{c.r}, nil }
func (c connector) Driver() driver.Driver                        { return c.r }

func expectCalls(t *testing.T, r *recorder, want ...string) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(r.calls, "\n"), strings.Join(want, "\n"))
	}
}

// An agent's query reaches the server as: lock timeout, a READ UNCOMMITTED
// transaction, the query with MAXDOP 1, rolled back.
func TestQueryReadsUncommittedOnOneCore(t *testing.T) {
	db, r := recordingDB(t)
	res, err := runQuery(context.Background(), db, "SELECT N FROM t ORDER BY N -- last", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 1 {
		t.Fatalf("rows %d", res.RowCount)
	}
	expectCalls(t, r,
		"SET LOCK_TIMEOUT 10000",
		"BEGIN Read Uncommitted",
		"SELECT N FROM t ORDER BY N OPTION (MAXDOP 1)",
		"ROLLBACK")
}

// A shape the cap can't be added to is refused before anything is sent.
func TestQueryRefusedWhenItCannotBeCapped(t *testing.T) {
	db, r := recordingDB(t)
	_, err := runQuery(context.Background(), db, "SELECT * FROM (SELECT N FROM t OPTION (MAXDOP 8)) x", nil)
	if err == nil || !strings.Contains(err.Error(), "MAXDOP 1") {
		t.Fatalf("err %v, want a refusal naming MAXDOP 1", err)
	}
	expectCalls(t, r)
}

// Attached files are read the same way.
func TestFilesReadUncommittedOnOneCore(t *testing.T) {
	db, r := recordingDB(t)
	m := &MSSQL{db: db, selection: &config.Selection{Files: &config.Files{
		Schema: "dbo", Table: "ATCH_FILE", KeyColumn: "ID", DataColumn: "DATA"}}}
	if n, err := m.FileSize(context.Background(), "k"); err != nil || n != 7 {
		t.Fatalf("FileSize = %d, %v", n, err)
	}
	expectCalls(t, r,
		"SET LOCK_TIMEOUT 10000",
		"BEGIN Read Uncommitted",
		"SELECT DATALENGTH([DATA]) FROM [dbo].[ATCH_FILE] WHERE [ID] = @k OPTION (MAXDOP 1)",
		"ROLLBACK")
}
