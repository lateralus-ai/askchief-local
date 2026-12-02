package db

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

// TestReadLimitsOnSQLServer (needs ASKCHIEF_FUZZ_SQL, a sysadmin DSN for a
// throwaway server; make sqlserver): what the bridge sends really is what the
// limits say, on a real SQL Server.
//   - Every rewritten shape (FOR JSON, FOR XML, CTEs, UNION, a table-valued
//     function, an OPTION clause of its own, trailing comments) parses and runs.
//   - The query runs with DOP 1, even one that asks for a parallel plan.
//   - It runs at READ UNCOMMITTED and reads past an uncommitted writer's row
//     lock at once, where a READ COMMITTED reader waits for it; so do files.
func TestReadLimitsOnSQLServer(t *testing.T) {
	dsn := os.Getenv("ASKCHIEF_FUZZ_SQL")
	if dsn == "" {
		t.Skip("ASKCHIEF_FUZZ_SQL not set")
	}
	ctx := context.Background()
	const dbName = "askchief_limits"
	admin := mustOpen(t, dsn)
	defer admin.Close()
	mustExec(t, admin, "IF DB_ID('"+dbName+"') IS NOT NULL BEGIN ALTER DATABASE "+dbName+
		" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+dbName+"; END; CREATE DATABASE "+dbName)
	adb := mustOpen(t, withParams(t, dsn, "", "", dbName))
	defer adb.Close()
	mustExec(t, adb, `CREATE TABLE dbo.t (id int PRIMARY KEY, a int, b nvarchar(50));
INSERT INTO dbo.t VALUES (1, 10, N'one'), (2, 20, N'δύο'), (3, 30, N'OPTION (MAXDOP 8)')`)
	mustExec(t, adb, `CREATE TABLE dbo.big (n int NOT NULL);
INSERT INTO dbo.big SELECT TOP (200000) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) FROM sys.all_objects a CROSS JOIN sys.all_objects b`)
	mustExec(t, adb, `CREATE TABLE dbo.files (id nvarchar(36) PRIMARY KEY, data varbinary(max))`)
	mustExec(t, adb, `INSERT INTO dbo.files VALUES (N'f1', 0x0102030405)`)
	mustExec(t, adb, `CREATE FUNCTION dbo.above(@min int) RETURNS TABLE AS RETURN (SELECT id, a FROM dbo.t WHERE a > @min)`)
	pool := mustOpen(t, withParams(t, dsn, "", "", dbName))
	defer pool.Close()

	t.Run("shapes", func(t *testing.T) {
		for _, q := range []string{
			"SELECT id, a FROM dbo.t ORDER BY id;",
			"SELECT id FROM dbo.t -- trailing comment",
			"SELECT id FROM dbo.t /* trailing */ ; ",
			"SELECT id, b FROM dbo.t FOR JSON PATH",
			"SELECT id, b FROM dbo.t FOR JSON PATH, ROOT('rows'), INCLUDE_NULL_VALUES",
			"SELECT id, b FROM dbo.t FOR XML RAW('r'), ELEMENTS",
			"WITH x AS (SELECT id, a FROM dbo.t), y AS (SELECT id FROM x WHERE a > 10) SELECT * FROM y",
			"SELECT a FROM dbo.t UNION ALL SELECT n FROM dbo.big WHERE n < 3 ORDER BY 1",
			"SELECT * FROM dbo.above(@min) ORDER BY id",
			"SELECT id FROM dbo.t WHERE b = 'OPTION (MAXDOP 8)'",
			"SELECT id FROM dbo.t OPTION (RECOMPILE)",
			"SELECT id FROM dbo.t OPTION (RECOMPILE, MAXDOP 8)",
			"SELECT id FROM dbo.t FOR JSON PATH OPTION (MAXDOP 0)",
			"SELECT id FROM dbo.t ORDER BY id OFFSET 1 ROWS FETCH NEXT 1 ROWS ONLY",
		} {
			res, err := runQuery(ctx, pool, q, map[string]any{"min": float64(15)})
			if err != nil {
				t.Errorf("%q: %v", q, err)
				continue
			}
			if res.RowCount == 0 {
				t.Errorf("%q: no rows", q)
			}
		}
	})

	// A query that runs in parallel as written (trace flag 8649 asks for a
	// parallel plan whatever its cost) runs on one core when the bridge sends
	// it: its request's DOP, read from another session while it runs.
	t.Run("one core", func(t *testing.T) {
		var cpus int
		if err := admin.QueryRow("SELECT cpu_count FROM sys.dm_os_sys_info").Scan(&cpus); err != nil {
			t.Fatal(err)
		}
		if cpus < 2 {
			t.Skip("the server has one CPU: nothing to show")
		}
		const q = `SELECT /* dop-probe */ COUNT_BIG(*) FROM dbo.big a CROSS JOIN dbo.big b WHERE a.n + b.n < 0
OPTION (MAXDOP 8, QUERYTRACEON 8649)`
		dopOf := func(run func(ctx context.Context) error) int64 {
			t.Helper()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			ended := make(chan error, 1)
			go func() { ended <- run(ctx) }()
			for i := 0; i < 200; i++ {
				var dop int64
				err := admin.QueryRow(`SELECT TOP 1 r.dop FROM sys.dm_exec_requests r
CROSS APPLY sys.dm_exec_sql_text(r.sql_handle) s
WHERE r.session_id <> @@SPID AND s.text LIKE '%dop' + '-probe%'`).Scan(&dop)
				if err == nil {
					cancel()
					<-ended
					return dop
				}
				if err != sql.ErrNoRows {
					t.Fatal(err)
				}
				select {
				case err := <-ended:
					t.Fatalf("the query ended before it was seen: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
			}
			t.Fatal("the query was never seen running")
			return 0
		}
		raw := dopOf(func(ctx context.Context) error {
			var n int64
			return pool.QueryRowContext(ctx, q).Scan(&n)
		})
		if raw <= 1 {
			t.Fatalf("as written it ran with dop %d on %d CPUs: the test proves nothing", raw, cpus)
		}
		bridge := dopOf(func(ctx context.Context) error {
			_, err := runQuery(ctx, pool, q, nil)
			return err
		})
		t.Logf("as written: dop %d; as the bridge runs it: dop %d (%d CPUs)", raw, bridge, cpus)
		if bridge != 1 {
			t.Fatalf("the bridge's query ran with dop %d", bridge)
		}
	})

	t.Run("read uncommitted", func(t *testing.T) {
		res, err := runQuery(ctx, pool, "SELECT transaction_isolation_level FROM sys.dm_exec_sessions WHERE session_id = @@SPID", nil)
		if err != nil {
			t.Fatal(err)
		}
		if lvl := res.Rows[0][0]; lvl != int64(1) { // 1 = READ UNCOMMITTED
			t.Fatalf("isolation level %v, want 1", lvl)
		}

		// The ERP's writer: rows updated, the transaction left open.
		wconn, err := adb.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer wconn.Close()
		wtx, err := wconn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer wtx.Rollback() //nolint:errcheck
		if _, err := wtx.Exec("UPDATE dbo.t SET a = 99 WHERE id = 1"); err != nil {
			t.Fatal(err)
		}
		if _, err := wtx.Exec("UPDATE dbo.files SET data = 0x09090909 WHERE id = N'f1'"); err != nil {
			t.Fatal(err)
		}

		// A READ COMMITTED reader waits on the writer's lock (cut short here).
		rc, err := pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		mustConnExec(t, rc, "SET LOCK_TIMEOUT 1000; SET TRANSACTION ISOLATION LEVEL READ COMMITTED")
		var a int
		err = rc.QueryRowContext(ctx, "SELECT a FROM dbo.t WHERE id = 1").Scan(&a)
		rc.Close()
		if err == nil || !strings.Contains(err.Error(), "Lock request time out") {
			t.Fatalf("READ COMMITTED reader: %v, want a lock timeout (the writer's lock is not held?)", err)
		}

		start := time.Now()
		res, err = runQuery(ctx, pool, "SELECT a FROM dbo.t WHERE id = 1", nil)
		if err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("bridge's read waited %v on the writer", took)
		}
		if a := res.Rows[0][0]; a != int64(99) {
			t.Fatalf("read %v, want the uncommitted 99", a)
		}

		m := &MSSQL{db: pool, selection: &config.Selection{Files: &config.Files{
			Schema: "dbo", Table: "files", KeyColumn: "id", DataColumn: "data"}}}
		start = time.Now()
		n, err := m.FileSize(ctx, "f1")
		if err != nil || n != 4 {
			t.Fatalf("FileSize = %d, %v; want the uncommitted 4", n, err)
		}
		b, err := m.FileChunk(ctx, "f1", 0, 10)
		if err != nil || len(b) != 4 {
			t.Fatalf("FileChunk = %x, %v", b, err)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("files waited %v on the writer", took)
		}
	})
}

func mustConnExec(t *testing.T, c *sql.Conn, q string) {
	t.Helper()
	if _, err := c.ExecContext(context.Background(), q); err != nil {
		t.Fatalf("%q: %v", q, err)
	}
}
