package sqlguard

import (
	"errors"
	"testing"
)

func TestAllowed(t *testing.T) {
	for _, sql := range []string{
		"SELECT 1",
		"select top 5 ID from work_orders",
		"SELECT TOP 5 ID FROM work_orders;",
		"SELECT TOP 5 ID FROM work_orders ;  ",
		"WITH due AS (SELECT ID FROM jobs) SELECT * FROM due",
		"SELECT a.ID, b.NAME FROM work_orders a JOIN components b ON b.ID = a.component_id WHERE a.STATUS = @status",
		"SELECT ID FROM work_orders WHERE NOTES LIKE N'%delete from%'",
		"SELECT 'it''s; DROP TABLE x' AS s",
		"SELECT [DELETE], [INTO], \"SET\" FROM t",
		"SELECT 0x1F, 0xdeadBEEF, 1.5e-3, 2E+10, .5, $12.50, 1e5 FROM t",
		"SELECT $IDENTITY FROM t",
		"SELECT ID FROM work_orders -- DELETE FROM work_orders\n WHERE 1 = 1",
		"SELECT ID /* EXEC xp_cmdshell 'x' /* nested */ still comment */ FROM work_orders",
		"SELECT dbo.fnDueDate(ID) FROM jobs",
		"SELECT ID FROM work_orders ORDER BY ID OFFSET 0 ROWS FETCH NEXT 10 ROWS ONLY",
		"SELECT ID FROM work_orders WITH (NOLOCK)",
		"SELECT * FROM OPENJSON(@doc)",
		"SELECT COUNT(*) FROM #tmp",
		"SELECT IIF(a > 1, 'x', 'y') FROM t",
		"SELECT FL_DISABLE, DATE_UPD, UPDATED_BY FROM t",
		"SELECT @@VERSION",
		"SELECT ID FROM t FOR JSON PATH",
		"SELECT x FROM t WHERE y = 1.5e3",
	} {
		if err := Check(sql); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", sql, err)
		}
	}
}

func TestRefused(t *testing.T) {
	for _, sql := range []string{
		"",
		"   ;  ",
		"-- only a comment",
		"DELETE FROM work_orders",
		"UPDATE work_orders SET X = 1",
		"INSERT INTO t VALUES (1)",
		"MERGE t USING s ON 1=1 WHEN MATCHED THEN DELETE;",
		"TRUNCATE TABLE t",
		"DROP TABLE t",
		"SELECT 1; DELETE FROM t",
		"SELECT 1 DELETE FROM t",
		// A number runs into the keyword after it: SQL Server reads
		// "0DELETE" as 0 and DELETE (found by the SQL Server oracle).
		"SELECT 0DELETE t",
		"SELECT 1DELETE FROM t",
		"SELECT 1.5DELETE FROM t",
		"SELECT 1e5DELETE FROM t",
		"SELECT 1eDELETE FROM t",
		"SELECT $1DELETE FROM t",
		"SELECT 0x1F UPDATE t SET a = 1",
		"SELECT 1EXEC sp_who",
		"SELECT 1 ; SELECT 2",
		"SELECT * INTO newtable FROM t",
		"EXEC sp_who",
		"SELECT 1 EXEC('DELETE FROM t')",
		"SELECT 1 EXECUTE xp_cmdshell 'dir'",
		"SELECT * FROM OPENROWSET('SQLNCLI', 'x', 'SELECT 1')",
		"SELECT * FROM OPENQUERY(srv, 'SELECT 1')",
		"SELECT * FROM OPENDATASOURCE('x', 'y').db.dbo.t",
		"SELECT master.dbo.xp_dirtree('c:\\')",
		"SELECT * FROM [sp_configure]",
		"SELECT 1 WAITFOR DELAY '00:10:00'",
		"SELECT 1 SET LOCK_TIMEOUT 0",
		"SELECT 1 DECLARE @x INT",
		"SELECT 1 COMMIT",
		"SELECT 1 BEGIN TRAN",
		"SELECT 1 ROLLBACK",
		"SELECT 1 USE master",
		"SELECT 1 GO",
		"SELECT 1 IF 1 = 1 SELECT 2",
		"SELECT NEXT VALUE FOR dbo.seq",
		"SELECT ID FROM t WITH (UPDLOCK)",
		"SELECT ID FROM t WITH (TABLOCKX)",
		"SELECT @x = ID FROM t",
		"SELECT a, @x = ID FROM t",
		"GRANT SELECT ON t TO public",
		"CREATE TABLE t (x INT)",
		"WITH c AS (SELECT 1 AS x) DELETE FROM c",
		"SELECT 'unterminated",
		"SELECT [unterminated",
		"SELECT 1 /* unterminated",
		"SELECT 1 /* /* nested */ still open",
		"SELECT 1 */ DELETE FROM t /*",
		"select 1 delete from t",
		"SELECT 1 DbCc CHECKDB",
		"(SELECT 1)",
		"SHUTDOWN",
	} {
		err := Check(sql)
		if err == nil {
			t.Errorf("Check(%q) allowed, want refused", sql)
			continue
		}
		if !errors.Is(err, ErrRefused) {
			t.Errorf("Check(%q) = %v, want an ErrRefused", sql, err)
		}
	}
}
