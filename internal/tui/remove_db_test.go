package tui

import (
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

func twoDBs() *fake {
	return &fake{inspection: benefit(), conns: []configure.Summary{
		{Name: "BDEMO", Server: `OFFICE\SQLEXPRESS`, Database: "BDEMO", Auth: "sql", Login: "askchief", CreatedLogin: true, Product: "Benefit ERP", Objects: 87},
		{Name: "DANAOS", Server: "DB-02", Database: "DANAOS", Auth: "sql", Login: "dba_made", Objects: 12},
	}}
}

// Remove this database: what it does, in a plain box; signed in with the
// Windows account (login left empty); Ask Chief stops reading it, the
// service restarts without it.
func TestRemovingADatabase(t *testing.T) {
	f := twoDBs()
	m, restarts := serviceApp(f, true, false)
	press(t, m, "enter") // BDEMO's screen
	on(t, m, scrDB)
	// After its other action, not first.
	if v := m.View(); strings.Index(v, "Change what Ask Chief may read") > strings.Index(v, "[ Remove this database ]") {
		t.Fatalf("order:\n%s", v)
	}
	useButton(t, m, "Remove this database")
	on(t, m, scrRemoveDB)
	see(t, m, "Remove BDEMO", "Ask Chief stops reading BDEMO.", "permissions the setup granted (87 tables and functions) are revoked,",
		"and the login askchief and its user in BDEMO are dropped.", "removed from this bridge's settings", "The service restarts without it.",
		"leave the login empty to use your Windows account", "[ Remove ]", "[ Change nothing on the SQL Server (give me the SQL) ]", "[ Cancel ]")
	notOn(t, m, "⚠")
	useButton(t, m, "Remove")
	if strings.Join(f.removedDBs, ",") != "BDEMO::" {
		t.Fatalf("removed %v", f.removedDBs)
	}
	on(t, m, scrHome)
	if *restarts != 1 {
		t.Fatalf("restarted %d", *restarts)
	}
	see(t, m, "Ask Chief no longer reads BDEMO.", "The service was restarted.", "DANAOS")
	notOn(t, m, "87 tables")
}

// The login stays when another database on the server uses it.
func TestRemovingADatabaseWithASharedLogin(t *testing.T) {
	f := twoDBs()
	f.sharedLogin = true
	m, _ := serviceApp(f, true, false)
	press(t, m, "enter", "x")
	see(t, m, "the user of askchief in BDEMO is dropped", "The login stays:", "use it.")
	notOn(t, m, "the login askchief and its user")
}

// Change nothing on the SQL Server: the SQL for a DBA, and the database
// forgotten here.
func TestRemovingADatabaseByTheDBA(t *testing.T) {
	f := twoDBs()
	m, restarts := serviceApp(f, true, false)
	press(t, m, "down", "enter", "x") // DANAOS: a login the setup didn't make
	see(t, m, "The login dba_made isn't the setup's: it stays.")
	useButton(t, m, "Change nothing on the SQL Server (give me the SQL)")
	if len(f.removedDBs) != 0 || strings.Join(f.forgotDBs, ",") != "DANAOS" {
		t.Fatalf("removed %v forgot %v", f.removedDBs, f.forgotDBs)
	}
	if sql := f.saved["askchief-remove-DANAOS.sql"]; !strings.Contains(sql, "REVOKE SELECT") {
		t.Fatalf("saved %q", sql)
	}
	see(t, m, "Ask Chief no longer reads DANAOS.", "The SQL for your DBA:")
	if *restarts != 1 {
		t.Fatal("the service didn't restart")
	}
}

// Linux: the administrator's login is needed (no Windows account here).
func TestRemovingADatabaseOffWindowsAsksForTheLogin(t *testing.T) {
	f := twoDBs()
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	press(t, m, "enter", "x", "enter", "enter")
	see(t, m, "Enter the SQL Server administrator login.")
	if len(f.removedDBs) != 0 {
		t.Fatal("removed")
	}
	press(t, m, "up", "sa", "tab", "pw", "enter")
	if strings.Join(f.removedDBs, ",") != "BDEMO:sa:pw" {
		t.Fatalf("removed %v", f.removedDBs)
	}
}

// The administrator window opens right at removing it.
func TestTheAdministratorWindowOpensAtRemovingADatabase(t *testing.T) {
	f := twoDBs()
	m, _ := serviceApp(f, true, false)
	m.startResume = &Resume{Step: "remove-db", Conn: "BDEMO"}
	drain(m, m.Init())
	on(t, m, scrRemoveDB)
	see(t, m, "Remove BDEMO")
	press(t, m, "esc")
	on(t, m, scrDB)
}
