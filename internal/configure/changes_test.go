package configure

import (
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/grants"
)

func sessionWith(in *inspection, name string) *Session {
	return &Session{Cfg: &config.Config{}, inspected: map[string]*inspection{strings.ToLower(name): in}}
}

var changeInv = []db.Object{
	{Schema: "dbo", Name: "PLWO", Kind: "table", Columns: []string{"ID", "NOTE"}},
	{Schema: "dbo", Name: "CWCREW", Kind: "table", Columns: []string{"ID", "PSPRT_NO"}},
	{Schema: "dbo", Name: "fnDUE", Kind: "function"},
}

var picked = []Choice{{Key: "dbo.PLWO", Write: true}, {Key: "dbo.CWCREW", Columns: []string{"ID"}}, {Key: "dbo.fnDUE"}}

func TestChangesOnAFirstSetup(t *testing.T) {
	d := Draft{Name: "B", Server: "S", Database: "BD", Mode: "create", AdminUser: "sa"}
	s := sessionWith(&inspection{inv: changeInv, user: "askchief", adminRan: true}, "B")
	c, err := s.Changes(d, picked)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CreateLogin || !c.CreateUser || c.ResetPassword || !c.FirstTime {
		t.Fatalf("%+v", c)
	}
	if c.Tables != 2 || c.Partial != 1 || c.Functions != 1 || c.Writable != 1 || c.Revokes != 0 || c.Grants != len(c.Statements) {
		t.Fatalf("%+v", c)
	}
}

func TestChangesOnALaterRunAreTheDifference(t *testing.T) {
	d := Draft{Name: "B", Server: "S", Database: "BD", Mode: "create", AdminUser: "sa", Login: "askchief"}
	current := []grants.Perm{{Schema: "dbo", Object: "OLD", Permission: "SELECT"}, {Schema: "dbo", Object: "PLWO", Permission: "SELECT"}}
	s := sessionWith(&inspection{inv: changeInv, user: "askchief", adminRan: true, loginExists: true, userExists: true, current: current}, "B")
	c, err := s.Changes(d, []Choice{{Key: "dbo.PLWO"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.CreateLogin || c.CreateUser || !c.ResetPassword || c.FirstTime || c.Revokes != 1 || c.Grants != 0 {
		t.Fatalf("%+v %v", c, c.Statements)
	}
}

func TestTheDBAScriptCreatesTheLoginAndGrantsOnlyTheChoice(t *testing.T) {
	d := Draft{Name: "B", Server: "S", Database: "BD", Mode: "dba", AdminUser: "reader"}
	s := sessionWith(&inspection{inv: changeInv, user: "askchief"}, "B")
	sql, err := s.DBAScript(d, picked, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CREATE LOGIN [askchief] WITH PASSWORD = N'<choose a password>'",
		"CREATE USER [askchief] FOR LOGIN [askchief]",
		"GRANT SELECT ON OBJECT::[dbo].[PLWO] TO [askchief];",
		"GRANT SELECT ([ID]) ON OBJECT::[dbo].[CWCREW] TO [askchief];",
		"GRANT EXECUTE ON OBJECT::[dbo].[fnDUE] TO [askchief];",
		"GRANT INSERT ON OBJECT::[dbo].[PLWO]",
		"-- To undo: DROP USER [askchief]",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("script lacks %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "PSPRT_NO") || strings.Contains(sql, "DELETE") {
		t.Fatalf("script grants too much:\n%s", sql)
	}
	// The script is only for the DBA path.
	d.Mode = "create"
	if _, err := s.DBAScript(d, picked, time.Now()); err == nil {
		t.Fatal("a script outside the DBA path")
	}
}
