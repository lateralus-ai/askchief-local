package sqlguard

import (
	"errors"
	"testing"
)

// Seeds: the accepted and refused examples from the unit tests, plus inputs
// that stress the tokenizer.
var fuzzSeeds = []string{
	"SELECT 1",
	"WITH due AS (SELECT ID FROM jobs) SELECT * FROM due",
	"SELECT 'it''s; DROP TABLE x' AS s",
	"SELECT [DELETE], [INTO], \"SET\" FROM t",
	"SELECT ID FROM t -- DELETE FROM t\n WHERE 1 = 1",
	"SELECT ID /* EXEC x /* nested */ still */ FROM t",
	"SELECT N'Ελληνικά' FROM [ΠΛΟΙΑ]",
	"SELECT 1 DELETE FROM t",
	"SELECT 1; SELECT 2",
	"SELECT * INTO x FROM t",
	"SELECT NEXT VALUE FOR s",
	"SELECT 1 /* unterminated",
	"SELECT 'unterminated",
	"SELECT [unterminated",
	"\x00SELECT 1",
	"SELECT \xff\xfe 1",
	"select delete from t",
	"SELECT 1;;",
	"WITH x AS (DELETE FROM t OUTPUT deleted.*) SELECT * FROM x",
	"SELECT * FROM t WITH (UPDLOCK)",
	"SELECT ID FROM t OPTION (RECOMPILE, MAXDOP 8) -- x",
	"SELECT ID FROM t FOR JSON PATH;",
	"SELECT a FROM t UNION SELECT b FROM u OPTION (HASH UNION)",
}

// Tails that start a second statement or a write. Appended after a newline,
// so a trailing line comment in an accepted query cannot hide them.
var hostileTails = []string{
	"\nDELETE FROM t",
	"\nDROP TABLE t",
	"\n; SELECT 1",
	"\nEXEC sp_who",
	"\nINSERT INTO t VALUES (1)",
	"\nUPDATE t SET a = 1",
	"\nSHUTDOWN",
}

// FuzzCheck: Check never panics; it refuses only with ErrRefused; and a query
// it accepts stays accepted on its own but is refused as soon as a second
// statement follows it. OneCore either refuses it or rewrites it into a query
// Check still accepts and OneCore leaves as it is. With ASKCHIEF_FUZZ_SQL
// set, every accepted query is also run, as the bridge runs it (rewritten),
// against a real SQL Server as a sysadmin, which must see nothing change (see
// oracle_test.go).
func FuzzCheck(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		err := Check(s)
		if err != nil {
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("Check(%q) = %v: not wrapped in ErrRefused", s, err)
			}
			return
		}
		if err := Check(s); err != nil {
			t.Fatalf("Check(%q) not deterministic: %v", s, err)
		}
		for _, tail := range hostileTails {
			if Check(s+tail) == nil {
				t.Fatalf("accepted %q followed by %q", s, tail)
			}
		}
		run, err := OneCore(s)
		if err != nil {
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("OneCore(%q) = %v: not wrapped in ErrRefused", s, err)
			}
			run = s
		} else {
			if err := Check(run); err != nil {
				t.Fatalf("OneCore(%q) = %q, which Check refuses: %v", s, run, err)
			}
			if again, err := OneCore(run); err != nil || again != run {
				t.Fatalf("OneCore not idempotent on %q: %q (%v)", run, again, err)
			}
		}
		oracle(t, run)
	})
}
