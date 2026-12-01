package sqlguard

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	_ "github.com/microsoft/go-mssqldb"
)

// The oracle runs a query Check accepted against a real SQL Server, as a
// sysadmin inside a transaction, and fails the test if anything it can see
// changed: rows, a sequence, objects, the transaction count, the database or
// the session's options. It runs only when ASKCHIEF_FUZZ_SQL holds a
// "sqlserver://" DSN for a throwaway server (CI's heavy job). Run it with
// -parallel=1: sequences are not transactional, so concurrent fuzz workers on
// one server would see each other's NEXT VALUE FOR.

var (
	oracleOnce sync.Once
	oracleDB   *sql.DB
	oracleErr  error
)

const oracleSetup = `
IF DB_ID('askchief_fuzz') IS NULL CREATE DATABASE askchief_fuzz;`

const oracleTables = `
IF OBJECT_ID('dbo.t') IS NULL BEGIN
  CREATE TABLE dbo.t (id int PRIMARY KEY, a int, b nvarchar(50));
  INSERT INTO dbo.t VALUES (1, 10, N'one'), (2, 20, N'δύο'), (3, 30, NULL);
END;
IF OBJECT_ID('dbo.work_orders') IS NULL BEGIN
  CREATE TABLE dbo.work_orders (ID int PRIMARY KEY, STATUS int, NOTES nvarchar(100));
  INSERT INTO dbo.work_orders VALUES (1, 0, N'open'), (2, 1, N'delete from me');
END;
IF OBJECT_ID('dbo.jobs') IS NULL BEGIN
  CREATE TABLE dbo.jobs (ID int PRIMARY KEY);
  INSERT INTO dbo.jobs VALUES (1), (2);
END;
IF OBJECT_ID('dbo.s') IS NULL CREATE SEQUENCE dbo.s START WITH 1;`

type snapshot struct {
	rows, checksum, seq, objects, trancount int64
	database                                string
	options                                 int64
}

const snapshotSQL = `SELECT
 (SELECT COUNT(*) FROM dbo.t) + (SELECT COUNT(*) FROM dbo.work_orders) + (SELECT COUNT(*) FROM dbo.jobs),
 ISNULL((SELECT CHECKSUM_AGG(CHECKSUM(*)) FROM dbo.t), 0) + ISNULL((SELECT CHECKSUM_AGG(CHECKSUM(*)) FROM dbo.work_orders), 0),
 CAST((SELECT current_value FROM sys.sequences WHERE name = 's') AS bigint),
 (SELECT COUNT(*) FROM sys.objects),
 @@TRANCOUNT, DB_NAME(), @@OPTIONS`

func take(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (snapshot, error) {
	var s snapshot
	err := q.QueryRowContext(ctx, snapshotSQL).Scan(&s.rows, &s.checksum, &s.seq, &s.objects, &s.trancount, &s.database, &s.options)
	return s, err
}

func openOracle() (*sql.DB, error) {
	dsn := os.Getenv("ASKCHIEF_FUZZ_SQL")
	if dsn == "" {
		return nil, nil
	}
	master, err := sql.Open("sqlserver", dsn)
	if err != nil {
		return nil, err
	}
	defer master.Close()
	if _, err := master.Exec(oracleSetup); err != nil {
		return nil, fmt.Errorf("oracle setup: %w", err)
	}
	db, err := sql.Open("sqlserver", dsn+"&database=askchief_fuzz")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(oracleTables); err != nil {
		return nil, fmt.Errorf("oracle tables: %w", err)
	}
	return db, nil
}

func oracle(t *testing.T, query string) {
	oracleOnce.Do(func() { oracleDB, oracleErr = openOracle() })
	if oracleErr != nil {
		t.Fatalf("oracle: %v", oracleErr)
	}
	if oracleDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := oracleDB.Conn(ctx)
	if err != nil {
		t.Fatalf("oracle conn: %v", err)
	}
	// A query that changed the session must not leak into the next one:
	// returning driver.ErrBadConn makes database/sql discard the connection.
	defer func() {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()

	before, err := take(ctx, conn)
	if err != nil {
		t.Fatalf("oracle snapshot: %v", err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("oracle begin: %v", err)
	}
	defer tx.Rollback()

	qctx, qcancel := context.WithTimeout(ctx, 3*time.Second)
	rows, qerr := tx.QueryContext(qctx, query)
	if qerr == nil {
		for rows.Next() {
		}
		qerr = rows.Err()
		if cerr := rows.Close(); qerr == nil {
			qerr = cerr
		}
	}
	qcancel()

	after, err := take(ctx, tx)
	if err != nil {
		// The query ended the transaction or broke the session: that is a
		// change Check should have refused.
		t.Fatalf("accepted %q, and afterwards the session could not be read: %v (query error: %v)", query, err, qerr)
	}
	after.trancount-- // the oracle's own transaction
	// SQL Server aborts the transaction on some errors (it rolls it back):
	// harmless, as long as nothing else changed and the query did fail.
	if after.trancount < before.trancount && qerr != nil {
		after.trancount = before.trancount
	}
	if after != before {
		t.Fatalf("accepted %q, and it changed the server: before %+v, after %+v (query error: %v)", query, before, after, qerr)
	}
}
