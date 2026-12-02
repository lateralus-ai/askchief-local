package tui

import (
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

func serviceApp(f *fake) (*Model, *int) {
	restarts := 0
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server", Windows: true, ServiceInstalled: true,
		ServiceConfig: true, ServiceState: func() string { return "running" },
		RestartService: func() error { restarts++; return nil }})
	return m, &restarts
}

func installedConns() *fake {
	return &fake{inspection: benefit(), conns: []configure.Summary{
		{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Auth: "windows", Objects: 87},
	}}
}

// Home of the installed bridge: its service, its databases, its changes.
func TestTheInstalledBridgesHome(t *testing.T) {
	a, _ := serviceApp(installedConns())
	see(t, a, "Office server", "Service", "✓ running", "Databases this bridge reads", "BDEMO", "87 tables",
		"+ Add a database", "[ Restart the service ]", "[ Remove the bridge ]", "[ Quit ]")
	notOn(t, a, "Change what Ask Chief may read", "⚠", "Setup code", "administrator")
}

// Each change on Home is made right here (the setup always runs as an
// administrator).
func TestHomeChangesAreMadeHere(t *testing.T) {
	for _, c := range []struct {
		keys []string
		scr  screen
	}{
		{[]string{"enter", "enter"}, scrSignin},
		{[]string{"down", "enter"}, scrServer},
		{[]string{"r"}, scrRemove},
		{[]string{"enter", "x"}, scrRemoveDB},
	} {
		m, _ := serviceApp(installedConns())
		press(t, m, c.keys...)
		on(t, m, c.scr)
	}
	m, restarts := serviceApp(installedConns())
	press(t, m, "R")
	if *restarts != 1 {
		t.Fatalf("restarted %d times", *restarts)
	}
}

// Applying the service's new settings restarts it; All set says so, and the
// bridge doesn't run in this window.
func TestApplyingTheServicesSettingsRestartsIt(t *testing.T) {
	f := installedConns()
	m, restarts := serviceApp(f)
	m.insp, m.rows = f.inspection, f.inspection.Rows
	m.draft = configure.Draft{Name: "BDEMO", Server: "S", Database: "BDEMO", Login: "askchief"}
	m.changes = &configure.Changes{Server: "S", Database: "BDEMO", Tables: 3, Statements: []string{"GRANT SELECT ON OBJECT::[dbo].[PLWO] TO [askchief];"}}
	m.scr = scrReview
	press(t, m, "enter", "enter")
	if len(f.applied) != 1 {
		t.Fatalf("applied %+v", f.applied)
	}
	press(t, m, "enter") // the applied screen
	if *restarts != 1 {
		t.Fatalf("restarted %d times", *restarts)
	}
	on(t, m, scrDone)
	see(t, m, "All set", "The service was restarted with the new settings.")
	notOn(t, m, "runs in this window", "keeps running here")
	if m.RunHere() {
		t.Fatal("runs here")
	}
}
