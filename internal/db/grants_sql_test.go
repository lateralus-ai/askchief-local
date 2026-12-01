package db

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/grants"
)

// Odd names a customer's database may hold: Greek, brackets, quotes, spaces,
// a reserved word, and the longest name SQL Server allows (128 characters).
var oddNames = []string{
	"PLWO", "ΠΛΟΙΑ", "a]b", "x]]y", "it's", `say "hi"`, "with space", "SELECT",
	"[open", "semi;colon", "dash--dash", strings.Repeat("Ω", 128),
}

// TestGrantsRoundTripOnSQLServer (needs ASKCHIEF_FUZZ_SQL, a sysadmin DSN for
// a throwaway server): for random selections over objects with odd names, the
// generated script applied as an admin leaves the login with exactly the
// selected permissions, read back as the login itself.
func TestGrantsRoundTripOnSQLServer(t *testing.T) {
	dsn := os.Getenv("ASKCHIEF_FUZZ_SQL")
	if dsn == "" {
		t.Skip("ASKCHIEF_FUZZ_SQL not set")
	}
	ctx := context.Background()
	collation := os.Getenv("ASKCHIEF_FUZZ_COLLATION") // e.g. Greek_CI_AS
	dbName := "askchief_grants"
	admin := mustOpen(t, dsn)
	defer admin.Close()
	create := "IF DB_ID('" + dbName + "') IS NOT NULL BEGIN ALTER DATABASE " + dbName + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE " + dbName + "; END; CREATE DATABASE " + dbName
	if collation != "" {
		create += " COLLATE " + collation
	}
	mustExec(t, admin, create)
	adb := mustOpen(t, withParams(t, dsn, "", "", dbName))
	defer adb.Close()

	type object struct{ schema, name string }
	var objects []object
	columns := oddNames[:6]
	for i, s := range []string{"dbo", "ΣΧΗΜΑ", "s]x"} {
		if s != "dbo" {
			mustExec(t, adb, "CREATE SCHEMA "+grants.Quote(s))
		}
		for j, n := range oddNames {
			if (i+j)%2 == 1 {
				continue
			}
			var cols []string
			for _, c := range columns {
				cols = append(cols, grants.Quote(c)+" int")
			}
			mustExec(t, adb, fmt.Sprintf("CREATE TABLE %s.%s (%s)", grants.Quote(s), grants.Quote(n), strings.Join(cols, ", ")))
			objects = append(objects, object{s, n})
		}
	}
	principal := "ask]chief ΔΟΚΙΜΗ"
	pw := "Grants-1!Aa" + fmt.Sprint(rand.Int())
	mustExec(t, admin, "IF SUSER_ID(N'"+strings.ReplaceAll(principal, "'", "''")+"') IS NOT NULL DROP LOGIN "+grants.Quote(principal))
	mustExec(t, admin, "CREATE LOGIN "+grants.Quote(principal)+" WITH PASSWORD = N'"+pw+"', CHECK_POLICY = OFF")
	defer admin.Exec("DROP LOGIN " + grants.Quote(principal))
	mustExec(t, adb, "CREATE USER "+grants.Quote(principal)+" FOR LOGIN "+grants.Quote(principal))
	as := mustOpen(t, withParams(t, dsn, principal, pw, dbName))
	defer as.Close()

	rng := rand.New(rand.NewPCG(1, 2))
	for round := 0; round < 25; round++ {
		var sel []config.Grant
		for _, o := range objects {
			switch rng.IntN(4) {
			case 0: // not shared
			case 1:
				sel = append(sel, config.Grant{Schema: o.schema, Name: o.name, Kind: "table", Read: true})
			case 2:
				var cs []string
				for _, c := range columns {
					if rng.IntN(2) == 0 {
						cs = append(cs, c)
					}
				}
				if len(cs) == 0 {
					cs = columns[:1]
				}
				sel = append(sel, config.Grant{Schema: o.schema, Name: o.name, Kind: "table", Read: true, Columns: cs})
			case 3:
				sel = append(sel, config.Grant{Schema: o.schema, Name: o.name, Kind: "table", Read: true, Write: true})
			}
		}
		before, err := ReadEffective(ctx, as)
		if err != nil {
			t.Fatal(err)
		}
		want := grants.Desired(sel)
		for _, st := range grants.Script(principal, before.Perms, want) {
			if _, err := adb.ExecContext(ctx, st); err != nil {
				t.Fatalf("round %d: %q: %v", round, st, err)
			}
		}
		after, err := ReadEffective(ctx, as)
		if err != nil {
			t.Fatal(err)
		}
		if got, exp := keys(after.Perms), keys(want); got != exp {
			t.Fatalf("round %d: the login holds\n%s\nbut the selection wants\n%s", round, got, exp)
		}
		if again := grants.Script(principal, after.Perms, want); len(again) != 0 {
			t.Fatalf("round %d: a second run would still change %q", round, again)
		}
	}
}

func keys(ps []grants.Perm) string {
	var out []string
	for _, p := range ps {
		out = append(out, strings.ToLower(p.Schema+"."+p.Object+"."+p.Column+":"+p.Permission))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func mustOpen(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mustExec(t *testing.T, d *sql.DB, q string) {
	t.Helper()
	if _, err := d.Exec(q); err != nil {
		t.Fatalf("%q: %v", q, err)
	}
}

// withParams returns dsn with another user and/or database.
func withParams(t *testing.T, dsn, user, password, database string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		u.User = url.UserPassword(user, password)
	}
	q := u.Query()
	if database != "" {
		q.Set("database", database)
	}
	u.RawQuery = q.Encode()
	return u.String()
}
