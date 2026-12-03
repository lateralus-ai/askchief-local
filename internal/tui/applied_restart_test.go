package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// editServerTo edits BDEMO's server to addr and applies it, stopping on the
// applied screen.
func editServerTo(t *testing.T, m *Model, addr string) {
	t.Helper()
	press(t, m, "enter", "down", "enter") // BDEMO, Edit the server
	on(t, m, scrServer)
	m.server.SetValue(addr)
	press(t, m, "enter")
	signinWindows(t, m)
	press(t, m, "c", "enter", "enter") // review, Apply, confirm
	on(t, m, scrApplied)
}

// The service restarts as a server edit is applied, not on the applied
// screen's Continue: quitting there leaves no saved server the running
// service doesn't read. The screen words it as the server saved, not as a
// permission change.
func TestAServerEditRestartsTheServiceAsItIsApplied(t *testing.T) {
	f := installedConns()
	f.changes = &configure.Changes{}
	m, restarts := serviceApp(f)
	editServerTo(t, m, `localhost:49811\SQLEXPRESS`)
	if *restarts != 1 {
		t.Fatalf("restarts %d before Continue:\n%s", *restarts, m.View())
	}
	see(t, m, "Saved", `the bridge reads BDEMO at localhost\SQLEXPRESS,49811`,
		"Nothing was changed on SQL Server.", "✓ the service was restarted with the new settings")
	notOn(t, m, "permission change", "Applied to", "uninstall --database")
	press(t, m, "enter")
	on(t, m, scrDone)
	if *restarts != 1 {
		t.Fatalf("restarted again on Continue: %d", *restarts)
	}
	see(t, m, "The service was restarted with the new settings.")
}

// A restart that fails is said on the applied screen, with what to run.
func TestAFailedRestartIsSaidOnTheAppliedScreen(t *testing.T) {
	f := installedConns()
	f.changes = &configure.Changes{}
	m, _ := serviceApp(f)
	m.restartService = func() error { return errors.New("access denied") }
	editServerTo(t, m, `localhost:49811\SQLEXPRESS`)
	see(t, m, "the service couldn't be restarted (access denied)", "askchief-bridge restart")
	press(t, m, "enter")
	on(t, m, scrDone)
	see(t, m, "The new settings are saved, but the service couldn't be restarted")
}

// Permission changes on the installed service: the restart also comes with
// the apply, and the permission count is still said.
func TestPermissionChangesRestartTheServiceAsTheyAreApplied(t *testing.T) {
	f := installedConns()
	m, restarts := serviceApp(f)
	m.scr = scrReview
	m.draft = configure.Draft{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Login: "askchief"}
	m.changes = &configure.Changes{Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Tables: 3, Statements: []string{"GRANT SELECT ON a TO x"}}
	run(m, applyMsg{&configure.Result{Statements: []string{"GRANT SELECT ON a TO x"}}, nil})
	on(t, m, scrApplied)
	if *restarts != 1 {
		t.Fatalf("restarts %d", *restarts)
	}
	see(t, m, "✓ 1 permission change applied", "✓ the service was restarted with the new settings")
}

// Home shows each database's server with its saved port.
func TestHomeShowsTheSavedPort(t *testing.T) {
	f := installedConns()
	f.conns[0].Port = 49811
	m, _ := serviceApp(f)
	see(t, m, `localhost\SQLEXPRESS,49811`)
}

// "Which database" marks a database this bridge already reads on the same
// server (however it is written) and opens its own screen instead of a
// second setup.
func TestADatabaseAlreadySetUpIsMarkedAndOpened(t *testing.T) {
	f := installedConns()
	f.conns[0].Port = 49811
	m, _ := serviceApp(f)
	m.server.SetValue(`localhost\SQLEXPRESS,49811`)
	m.dbFirst = true
	m.dbChoices = []configure.DatabaseChoice{{Name: "BDEMO", Product: "Benefit ERP"}, {Name: "OTHER", Product: "Benefit ERP"}}
	m.scr, m.dbCursor = scrDatabase, 0
	v := m.View()
	if !strings.Contains(v, "already set up") || strings.Count(v, "looks like Benefit ERP") != 1 {
		t.Fatalf("view:\n%s", v)
	}
	press(t, m, "enter")
	on(t, m, scrDB)
	if m.dbConn.Name != "BDEMO" {
		t.Fatalf("opened %+v", m.dbConn)
	}
	see(t, m, "BDEMO is already set up on this bridge")
	if len(f.inspected) != 0 || len(f.applied) != 0 {
		t.Fatalf("set up again: %+v %+v", f.inspected, f.applied)
	}
	// Another server's database of the same name is not "set up".
	m.server.SetValue(`backup\SQLEXPRESS`)
	m.scr, m.notice = scrDatabase, ""
	notOn(t, m, "already set up")
}

// The applied count is the GRANT and REVOKE statements, as the review
// counted them: another database's USE line is not a permission change.
func TestTheAppliedCountLeavesOutUseLines(t *testing.T) {
	f := installedConns()
	m, _ := serviceApp(f)
	m.scr = scrReview
	m.draft = configure.Draft{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Login: "askchief"}
	m.changes = &configure.Changes{Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Tables: 3, Grants: 1, Statements: []string{"GRANT SELECT ON a TO x"}}
	run(m, applyMsg{&configure.Result{Statements: []string{"GRANT SELECT ON a TO x", "USE [STORE];", "GRANT SELECT ON f TO x"}}, nil})
	on(t, m, scrApplied)
	see(t, m, "✓ 2 permission changes applied")
	run(m, applyMsg{&configure.Result{Statements: []string{"GRANT SELECT ON a TO x", "USE [STORE];"}}, nil})
	see(t, m, "✓ 1 permission change applied")
}

// The modules screen's "shared" total counts tables only, as its intro's
// total does: a ticked function is not a table.
func TestTheSharedTotalCountsTablesOnly(t *testing.T) {
	m := &Model{rows: []configure.Row{
		{Key: "dbo.A", Kind: "table", Read: true},
		{Key: "STORE.dbo.F", Kind: "table", Read: true},
		{Key: "dbo.FN", Kind: "function", Read: true},
		{Key: "dbo.TF", Kind: "table_function", Read: true},
		{Key: "dbo.B", Kind: "table"},
	}}
	if tables, _ := m.totals(); tables != 2 {
		t.Fatalf("shared tables %d", tables)
	}
}
