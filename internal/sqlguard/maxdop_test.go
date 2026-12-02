package sqlguard

import (
	"errors"
	"testing"
)

func TestOneCore(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain select", "SELECT ID FROM t", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"trailing semicolon", "SELECT ID FROM t;", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"trailing semicolons and space", "SELECT ID FROM t ; ;\n\t", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"trailing line comment", "SELECT ID FROM t -- the open ones", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"trailing block comment", "SELECT ID FROM t; /* done */", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"comment inside kept", "SELECT ID /* id */ FROM t -- x\nWHERE a = 1", "SELECT ID /* id */ FROM t -- x\nWHERE a = 1 OPTION (MAXDOP 1)"},
		{"order by", "SELECT ID FROM t ORDER BY ID DESC", "SELECT ID FROM t ORDER BY ID DESC OPTION (MAXDOP 1)"},
		{"offset fetch", "SELECT ID FROM t ORDER BY ID OFFSET 5 ROWS FETCH NEXT 5 ROWS ONLY", "SELECT ID FROM t ORDER BY ID OFFSET 5 ROWS FETCH NEXT 5 ROWS ONLY OPTION (MAXDOP 1)"},
		{"for json path", "SELECT ID FROM t FOR JSON PATH", "SELECT ID FROM t FOR JSON PATH OPTION (MAXDOP 1)"},
		{"for json options", "SELECT ID FROM t FOR JSON PATH, ROOT('x'), INCLUDE_NULL_VALUES;", "SELECT ID FROM t FOR JSON PATH, ROOT('x'), INCLUDE_NULL_VALUES OPTION (MAXDOP 1)"},
		{"for xml", "SELECT ID FROM t FOR XML RAW('r'), ELEMENTS", "SELECT ID FROM t FOR XML RAW('r'), ELEMENTS OPTION (MAXDOP 1)"},
		{"cte", "WITH x AS (SELECT ID FROM t) SELECT * FROM x", "WITH x AS (SELECT ID FROM t) SELECT * FROM x OPTION (MAXDOP 1)"},
		{"two ctes", "WITH a AS (SELECT 1 n), b AS (SELECT n FROM a) SELECT n FROM b;", "WITH a AS (SELECT 1 n), b AS (SELECT n FROM a) SELECT n FROM b OPTION (MAXDOP 1)"},
		{"union", "SELECT a FROM t UNION ALL SELECT b FROM u ORDER BY 1", "SELECT a FROM t UNION ALL SELECT b FROM u ORDER BY 1 OPTION (MAXDOP 1)"},
		{"table-valued function", "SELECT * FROM dbo.open_orders(@ship) o", "SELECT * FROM dbo.open_orders(@ship) o OPTION (MAXDOP 1)"},
		{"string with option", "SELECT ID FROM t WHERE n = 'OPTION (MAXDOP 8)'", "SELECT ID FROM t WHERE n = 'OPTION (MAXDOP 8)' OPTION (MAXDOP 1)"},
		{"unicode string with option", "SELECT N'όπτιον OPTION(' AS x", "SELECT N'όπτιον OPTION(' AS x OPTION (MAXDOP 1)"},
		{"quoted name option", "SELECT [OPTION], \"MAXDOP\" FROM t", "SELECT [OPTION], \"MAXDOP\" FROM t OPTION (MAXDOP 1)"},
		{"string last", "SELECT 'a;--b'", "SELECT 'a;--b' OPTION (MAXDOP 1)"},
		{"option without maxdop", "SELECT ID FROM t OPTION (RECOMPILE)", "SELECT ID FROM t OPTION (MAXDOP 1, RECOMPILE)"},
		{"option with several hints", "SELECT ID FROM t OPTION (HASH JOIN, OPTIMIZE FOR (@x = 1));", "SELECT ID FROM t OPTION (MAXDOP 1, HASH JOIN, OPTIMIZE FOR (@x = 1))"},
		{"option with maxdop", "SELECT ID FROM t OPTION (MAXDOP 8)", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"option with maxdop 0 among hints", "SELECT ID FROM t OPTION (RECOMPILE, maxdop 0, FAST 10) -- go", "SELECT ID FROM t OPTION (RECOMPILE, maxdop 1, FAST 10)"},
		{"option already one", "SELECT ID FROM t OPTION(MAXDOP 1)", "SELECT ID FROM t OPTION(MAXDOP 1)"},
		{"empty option", "SELECT ID FROM t OPTION ()", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"option after for json", "SELECT ID FROM t FOR JSON PATH OPTION (RECOMPILE)", "SELECT ID FROM t FOR JSON PATH OPTION (MAXDOP 1, RECOMPILE)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := Check(c.in); err != nil {
				t.Fatalf("Check(%q) = %v", c.in, err)
			}
			got, err := OneCore(c.in)
			if err != nil {
				t.Fatalf("OneCore(%q) = %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("OneCore(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
			if err := Check(got); err != nil {
				t.Fatalf("rewritten %q refused: %v", got, err)
			}
			again, err := OneCore(got)
			if err != nil || again != got {
				t.Fatalf("not idempotent: %q -> %q (%v)", got, again, err)
			}
		})
	}
}

func TestOneCoreRefusesWhatItCannotRewrite(t *testing.T) {
	for _, q := range []string{
		"SELECT * FROM (SELECT ID FROM t OPTION (MAXDOP 4)) x",
		"WITH x AS (SELECT ID FROM t OPTION (RECOMPILE)) SELECT * FROM x",
		"SELECT ID FROM t OPTION (MAXDOP 2) UNION SELECT 1",
		"SELECT ID FROM t OPTION (RECOMPILE) OPTION (MAXDOP 2)",
		"SELECT ID FROM t OPTION RECOMPILE",
		"SELECT ID FROM t OPTION (MAXDOP)",
		"SELECT ID FROM t OPTION (MAXDOP -1)",
		"SELECT ID FROM t OPTION (MAXDOP 2 3)",
		"SELECT ID FROM t OPTION (FAST 1 MAXDOP 2)",
		"SELECT (ID FROM t",
		"SELECT ID) FROM t",
		"",
		";",
	} {
		_, err := OneCore(q)
		if !errors.Is(err, ErrRefused) {
			t.Errorf("OneCore(%q) = %v, want a refusal", q, err)
		}
	}
}
