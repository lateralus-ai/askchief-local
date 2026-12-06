package sqlguard

import (
	"errors"
	"strings"
	"testing"
)

func TestLimit(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"SELECT 1", "SELECT 1 OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t;", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t ;  \n", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		// A trailing line comment would comment the clause out: dropped.
		{"SELECT ID FROM t -- open ones", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t; -- open ones", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t /* open /* nested */ ones */", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t -- a\n/* b */ -- c", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		// Comments inside the query are kept.
		{"SELECT ID -- the key\nFROM t", "SELECT ID -- the key\nFROM t OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t WHERE n = '-- not a comment'", "SELECT ID FROM t WHERE n = '-- not a comment' OPTION (MAXDOP 1)"},
		{"SELECT [x -- y] FROM t", "SELECT [x -- y] FROM t OPTION (MAXDOP 1)"},
		{"WITH due AS (SELECT ID FROM jobs) SELECT * FROM due",
			"WITH due AS (SELECT ID FROM jobs) SELECT * FROM due OPTION (MAXDOP 1)"},
		{"WITH a AS (SELECT 1 AS x), b AS (SELECT x FROM a) SELECT x FROM b ORDER BY x;",
			"WITH a AS (SELECT 1 AS x), b AS (SELECT x FROM a) SELECT x FROM b ORDER BY x OPTION (MAXDOP 1)"},
		{"SELECT ID FROM a UNION ALL SELECT ID FROM b",
			"SELECT ID FROM a UNION ALL SELECT ID FROM b OPTION (MAXDOP 1)"},
		{"SELECT ID FROM a UNION SELECT ID FROM (SELECT ID FROM b) x ORDER BY ID",
			"SELECT ID FROM a UNION SELECT ID FROM (SELECT ID FROM b) x ORDER BY ID OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t FOR JSON PATH", "SELECT ID FROM t FOR JSON PATH OPTION (MAXDOP 1)"},
		{"SELECT N'Ελληνικά' FROM [ΠΛΟΙΑ]", "SELECT N'Ελληνικά' FROM [ΠΛΟΙΑ] OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t WITH (NOLOCK)", "SELECT ID FROM t WITH (NOLOCK) OPTION (MAXDOP 1)"},
		// An OPTION (…) of its own: MAXDOP added, or made 1.
		{"SELECT ID FROM t OPTION (RECOMPILE)", "SELECT ID FROM t OPTION (RECOMPILE, MAXDOP 1)"},
		{"SELECT ID FROM t option (recompile, FAST 10);", "SELECT ID FROM t option (recompile, FAST 10, MAXDOP 1)"},
		{"SELECT ID FROM t OPTION (RECOMPILE -- why\n)", "SELECT ID FROM t OPTION (RECOMPILE -- why\n, MAXDOP 1)"},
		{"SELECT ID FROM t OPTION (OPTIMIZE FOR (@a = 1))",
			"SELECT ID FROM t OPTION (OPTIMIZE FOR (@a = 1), MAXDOP 1)"},
		{"SELECT ID FROM t OPTION (MAXDOP 8)", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t OPTION (maxdop 0, RECOMPILE) -- all cores", "SELECT ID FROM t OPTION (maxdop 1, RECOMPILE)"},
		{"SELECT ID FROM t OPTION (MAXDOP 1)", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"SELECT ID FROM t OPTION ()", "SELECT ID FROM t OPTION (MAXDOP 1)"},
		{"WITH c AS (SELECT ID FROM t) SELECT ID FROM c UNION SELECT 2 OPTION (MAXDOP 4);",
			"WITH c AS (SELECT ID FROM t) SELECT ID FROM c UNION SELECT 2 OPTION (MAXDOP 1)"},
	} {
		got, err := Limit(c.in)
		if err != nil {
			t.Errorf("Limit(%q) = %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Limit(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
		if err := Check(got); err != nil {
			t.Errorf("Limit(%q) = %q, which Check refuses: %v", c.in, got, err)
		}
	}
}

func TestLimitRefuses(t *testing.T) {
	for _, c := range []struct{ in, says string }{
		{"DELETE FROM t", "only a single SELECT"},
		{"SELECT ID FROM t WITH (HOLDLOCK)", "without locks"},
		{"SELECT ID FROM t OPTION (RECOMPILE) WHERE 1 = 1", "not at the statement's end"},
		{"SELECT ID FROM t OPTION (MAXDOP 2) OPTION (RECOMPILE)", "not at the statement's end"},
		{"SELECT ID FROM (SELECT ID FROM t OPTION (RECOMPILE)) x", "not at the statement's end"},
		{"SELECT ID FROM t OPTION RECOMPILE", "could not be read"},
		{"SELECT ID FROM t OPTION (MAXDOP 2, MAXDOP 4)", "more than once"},
		{"SELECT ID FROM t OPTION (MAXDOP)", "MAXDOP could not be read"},
		{"SELECT ID FROM t OPTION (MAXDOP @n)", "MAXDOP could not be read"},
		{"SELECT ID FROM t OPTION (MAXDOP 1.5)", "MAXDOP could not be read"},
		{"SELECT ID FROM t OPTION (MAXDOP 0x2)", "MAXDOP could not be read"},
		{"SELECT (ID FROM t", "parentheses"},
		{"SELECT ID) FROM t", "parentheses"},
	} {
		got, err := Limit(c.in)
		if err == nil {
			t.Errorf("Limit(%q) = %q, want refused", c.in, got)
			continue
		}
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("Limit(%q) = %v, want an ErrRefused saying %q", c.in, err, c.says)
		}
	}
}

func TestLockHintsRefused(t *testing.T) {
	for _, hint := range []string{
		"HOLDLOCK", "SERIALIZABLE", "REPEATABLEREAD", "READCOMMITTED", "READCOMMITTEDLOCK",
		"READPAST", "SNAPSHOT", "TABLOCK", "TABLOCKX", "PAGLOCK", "ROWLOCK", "UPDLOCK", "XLOCK",
	} {
		for _, sql := range []string{
			"SELECT ID FROM t WITH (" + hint + ")",
			"SELECT ID FROM t WITH (NOLOCK, " + strings.ToLower(hint) + ")",
			"SELECT ID FROM t (" + hint + ")", // the old form, without WITH
			"SELECT ID FROM t AS x WITH (INDEX(ix), [" + hint + "])",
			"SELECT ID FROM a JOIN b WITH (" + hint + ") ON b.ID = a.ID",
		} {
			err := Check(sql)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "without locks") {
				t.Errorf("Check(%q) = %v, want refused as a lock hint", sql, err)
			}
		}
		// A column of that name, quoted, outside a hint list is a name.
		for _, sql := range []string{
			"SELECT [" + hint + "] FROM t",
			"SELECT ID, \"" + hint + "\" FROM t WITH (NOLOCK)",
			"SELECT COUNT([" + hint + "]) FROM t",
		} {
			if err := Check(sql); err != nil {
				t.Errorf("Check(%q) = %v, want allowed", sql, err)
			}
		}
	}
	// Hints about the access path, or already reading without locks.
	for _, sql := range []string{
		"SELECT ID FROM t WITH (NOLOCK)",
		"SELECT ID FROM t WITH (READUNCOMMITTED, INDEX(ix_a))",
		"SELECT ID FROM t WITH (FORCESEEK) JOIN u WITH (NOEXPAND, NOWAIT) ON u.ID = t.ID",
		"WITH c (n) AS (SELECT 1) SELECT n FROM c",
	} {
		if err := Check(sql); err != nil {
			t.Errorf("Check(%q) = %v, want allowed", sql, err)
		}
	}
}
