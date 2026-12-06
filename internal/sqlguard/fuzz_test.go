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
	"SELECT * FROM t WITH (HOLDLOCK)",
	"SELECT * FROM t WITH ([SERIALIZABLE])",
	"SELECT ID FROM t -- trailing",
	"SELECT ID FROM t; /* trailing */",
	"SELECT ID FROM t OPTION (RECOMPILE)",
	"SELECT ID FROM t OPTION (MAXDOP 8, FAST 10);",
	"SELECT ID FROM a UNION SELECT ID FROM b OPTION ()",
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
// statement follows it. Limit, on a query Check accepts, refuses only with
// ErrRefused or returns a query Check accepts that ends with MAXDOP 1, which
// Limit leaves as it is. With ASKCHIEF_FUZZ_SQL set, every accepted query,
// and its limited form, is also run against a real SQL Server as a sysadmin,
// which must see nothing change (see oracle_test.go).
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
		oracle(t, s)
		limited, err := Limit(s)
		if err != nil {
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("Limit(%q) = %v: not wrapped in ErrRefused", s, err)
			}
			return
		}
		if err := Check(limited); err != nil {
			t.Fatalf("Limit(%q) = %q, which Check refuses: %v", s, limited, err)
		}
		if !endsWithMaxDOP1(limited) {
			t.Fatalf("Limit(%q) = %q: does not end with an OPTION (…) holding MAXDOP 1", s, limited)
		}
		if again, err := Limit(limited); err != nil || again != limited {
			t.Fatalf("Limit(%q) = %q, and again %q, %v", s, limited, again, err)
		}
		for _, tail := range hostileTails {
			if Check(limited+tail) == nil {
				t.Fatalf("accepted %q followed by %q", limited, tail)
			}
		}
		oracle(t, limited)
	})
}

// endsWithMaxDOP1 reports whether sql's last tokens are an OPTION (…) with
// MAXDOP 1 in it, once, and no other MAXDOP.
func endsWithMaxDOP1(sql string) bool {
	toks, err := tokenize(sql)
	if err != nil || len(toks) == 0 || !isPunct(toks[len(toks)-1], ")") {
		return false
	}
	open := -1
	for i := len(toks) - 1; i > 0; i-- {
		if isPunct(toks[i], "(") && matching(toks, i) == len(toks)-1 {
			open = i
			break
		}
	}
	if open < 1 || toks[open-1].upper != "OPTION" {
		return false
	}
	n := 0
	for i := open + 1; i < len(toks)-2; i++ {
		if toks[i].upper == "MAXDOP" {
			if toks[i+1].text != "1" {
				return false
			}
			n++
		}
	}
	return n == 1
}
