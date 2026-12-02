package tui

import (
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

func serviceApp(f *fake, elevated, locked bool) (*Model, *int) {
	restarts := 0
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server", Windows: true, ServiceInstalled: true,
		ServiceConfig: true, ServiceState: func() string { return "running" }, Locked: locked,
		Elevated: elevated, CanElevate: !elevated,
		RestartService: func() error { restarts++; return nil }})
	return m, &restarts
}

// elevate runs the administrator window the press asked for (as Bubble
// Tea runs it) and hands its result back.
func elevate(t *testing.T, m *Model, f *fake) {
	t.Helper()
	if m.pending == nil {
		t.Fatalf("no administrator window asked for:\n%s", m.View())
	}
	run(m, elevatedMsg{f.ContinueElevated(*m.pending)})
}

func installedConns() *fake {
	return &fake{inspection: benefit(), conns: []configure.Summary{
		{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Auth: "windows", Objects: 87},
	}}
}

// The same Home whether this window is an administrator's or not.
func TestOneHomeElevatedOrNot(t *testing.T) {
	a, _ := serviceApp(installedConns(), true, false)
	b, _ := serviceApp(installedConns(), false, false)
	if a.View() != b.View() {
		t.Fatalf("two Homes:\n%s\n---\n%s", a.View(), b.View())
	}
	see(t, a, "Office server", "Service", "✓ running", "Databases this bridge reads", "BDEMO", "87 tables",
		"+ Add a database", "[ Restart the service ]", "[ Remove the bridge ]", "[ Quit ]")
	notOn(t, a, "Change what Ask Chief may read", "⚠", "Setup code")
}

// From an ordinary window each change starts the setup again as an
// administrator, right at that change.
func TestHomeChangesStartAsAdministratorAtTheChange(t *testing.T) {
	f := installedConns()
	var restarted int
	for _, keys := range [][]string{{"enter", "enter"}, {"down", "enter"}, {"R"}, {"r"}, {"enter", "x"}} {
		m, restarts := serviceApp(f, false, false)
		press(t, m, keys...)
		elevate(t, m, f)
		on(t, m, scrContinued) // the administrator window took over
		restarted += *restarts
	}
	var steps []string
	for _, r := range f.resumes {
		steps = append(steps, r.Step+":"+r.Conn)
	}
	if strings.Join(steps, " ") != "db:BDEMO add: restart: remove: remove-db:BDEMO" {
		t.Fatalf("resumed at %v", steps)
	}
	if restarted != 0 {
		t.Fatal("restarted without an administrator")
	}
}

// Not readable from this window: the service's state, the note, and the
// changes, each as an administrator.
func TestALockedHomeSaysWhatItCan(t *testing.T) {
	f := &fake{inspection: benefit()}
	m, _ := serviceApp(f, false, true)
	see(t, m, "Service", "✓ running", "The details need an administrator", "See and change the databases", "+ Add a database",
		"[ Restart the service ]", "[ Remove the bridge ]")
	notOn(t, m, "Setup code", "⚠")
	press(t, m, "enter")
	elevate(t, m, f)
	m, _ = serviceApp(f, false, true)
	press(t, m, "down", "enter")
	elevate(t, m, f)
	if len(f.resumes) != 2 || f.resumes[0].Step != "home" || f.resumes[1].Step != "add" {
		t.Fatalf("resumed %+v", f.resumes)
	}
	// Declined: said, and Home stays.
	f.elevateErr = ErrDeclined
	m, _ = serviceApp(f, false, true)
	press(t, m, "enter")
	elevate(t, m, f)
	on(t, m, scrHome)
	see(t, m, "declined")
}

// The administrator window opens right at the change.
func TestTheAdministratorWindowOpensAtTheChange(t *testing.T) {
	f := installedConns()
	m, restarts := serviceApp(f, true, false)
	m.startResume = &Resume{Step: "db", Conn: "BDEMO"}
	drain(m, m.Init())
	if m.scr != scrSignin || !m.changing || m.draft.Database != "BDEMO" {
		t.Fatalf("screen %v changing %v draft %+v", m.scr, m.changing, m.draft)
	}
	m, restarts = serviceApp(f, true, false)
	m.startResume = &Resume{Step: "restart"}
	drain(m, m.Init())
	if *restarts != 1 || m.scr != scrHome {
		t.Fatalf("restarts %d screen %v", *restarts, m.scr)
	}
	see(t, m, "The service was restarted.")
	m, _ = serviceApp(f, true, false)
	m.startResume = &Resume{Step: "remove"}
	drain(m, m.Init())
	on(t, m, scrRemove)
}

// Applying the service's new settings restarts it; All set says so, and the
// bridge doesn't run in this window.
func TestApplyingTheServicesSettingsRestartsIt(t *testing.T) {
	f := installedConns()
	m, restarts := serviceApp(f, true, false)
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
