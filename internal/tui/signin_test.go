package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// On Windows with the SQL Server on this machine: Windows sign-in first,
// recommended and selected; its details only after Enter.
func TestSigninOnThisWindowsMachineRecommendsWindows(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	f.windowsLists = true
	m := newApp(f, Options{Enrolled: true, Windows: true, Service: "Windows service"})
	press(t, m, "enter", "enter")
	see(t, m, "⚠ Setting this up CHANGES your SQL Server", "▸ Windows sign-in, no password  (recommended)",
		`The bridge signs in as NT SERVICE\askchief-bridge.`, `A dedicated SQL Server login "askchief"`,
		"Change nothing: give me the SQL for our DBA")
	v := m.View()
	if strings.Index(v, "Windows sign-in") > strings.Index(v, "dedicated SQL Server login") {
		t.Fatalf("order:\n%s", v)
	}
	notOn(t, m, "right after installing", "Admin login")
	press(t, m, "enter")
	if flat := strings.Join(strings.Fields(m.View()), " "); !strings.Contains(flat, "its login is set up right after installing") {
		t.Fatalf("details:\n%s", m.View())
	}
	press(t, m, "esc")
	notOn(t, m, "right after installing")
}

// On Linux: the SQL login is recommended; Windows sign-in is greyed with
// why, and the cursor skips it.
func TestSigninOnLinuxGreysWindows(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs()}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	see(t, m, `▸ A dedicated SQL Server login "askchief"  (recommended)`, "Windows sign-in, no password  (not available on Linux)")
	press(t, m, "down")
	if m.signinOpts[m.signinOpt] != optDBA {
		t.Fatalf("cursor on %q", m.signinOpts[m.signinOpt])
	}
	press(t, m, "up")
	if m.signinOpts[m.signinOpt] != optCreate {
		t.Fatalf("cursor on %q", m.signinOpts[m.signinOpt])
	}
}

// A server that only accepts Windows sign-in: the SQL login's attempt says
// so, and Windows sign-in is recommended and selected.
func TestSigninOnAWindowsOnlyServer(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	f.windowsLists = true
	f.sqlErr = errors.New("mssql: login error: Login failed. The login is from an untrusted domain and cannot be used with Integrated authentication.")
	m := newApp(f, Options{Enrolled: true, Windows: true, Service: "Windows service"})
	press(t, m, "enter", "enter")
	signinSQL(t, m, "sa", "pw")
	see(t, m, "only accepts Windows sign-in", "This SQL Server only accepts Windows sign-in.", "▸ Windows sign-in, no password  (recommended)")
	if m.signinOpts[m.signinOpt] != optWindows {
		t.Fatalf("cursor on %q", m.signinOpts[m.signinOpt])
	}
}

// Highlighting never reveals or reflows anything: on every screen with
// choices, moving the cursor keeps the layout's lines.
func TestMovingTheCursorNeverChangesTheLayout(t *testing.T) {
	lines := func(m *Model) int { return strings.Count(m.View(), "\n") }
	stable := func(t *testing.T, name string, m *Model, keys ...string) {
		t.Helper()
		want := lines(m)
		for _, k := range keys {
			press(t, m, k)
			if got := lines(m); got != want {
				t.Fatalf("%s: %q changed the layout (%d → %d lines):\n%s", name, k, want, got, m.View())
			}
		}
	}
	// The sign-in methods.
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	f.windowsLists = true
	m := newApp(f, Options{Enrolled: true, Windows: true, Service: "Windows service"})
	press(t, m, "enter", "enter")
	stable(t, "sign-in", m, "down", "down", "up", "up")
	// The database list, down to "Other…".
	g := &fake{inspection: benefit(), dbs: taviaDBs()}
	m = newApp(g, Options{Enrolled: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	signinSQL(t, m, "sa", "pw")
	stable(t, "database", m, "down", "down", "down", "down", "down", "up")
	// Check what's in a database.
	h := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	h.windowsLists = true
	h.windowsDBs = []configure.DatabaseChoice{{Name: "BDEMO", Unread: true}}
	m = newApp(h, winOpts())
	drain(m, m.Init())
	press(t, m, "enter")
	stable(t, "check", m, "down", "down", "up", "up")
	// Administrator rights needed.
	k := benefitHere()
	m = newApp(k, winOpts())
	press(t, m, "enter", "enter")
	signinWindows(t, m)
	stable(t, "administrator", m, "down", "up")
	// Run the bridge.
	m = appliedApp(&fake{inspection: benefit()}, Options{Service: "Windows service"})
	press(t, m, "enter")
	stable(t, "run", m, "down", "up")
	// Found on this machine, several.
	n := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"}, configure.DatabaseChoice{Name: "DANAOS_PROD", Product: "DANAOS"})
	n.windowsLists = true
	m = newApp(n, Options{Enrolled: true, Windows: true})
	press(t, m, "enter")
	stable(t, "found", m, "down", "down", "up")
	// Remove the bridge: its fields are the screen; moving between them
	// keeps the layout too.
	r := &fake{conns: []configure.Summary{{Name: "BDEMO", Server: here, Database: "BDEMO", Login: "askchief", Auth: "sql", CreatedLogin: true}}}
	m = newApp(r, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service", ServiceInstalled: true})
	press(t, m, "r")
	stable(t, "remove", m, "tab", "tab", "tab")
}

// The database has more than the modules: "Everything else" and the
// technical tables are listed apart, unticked, and open on Enter.
func TestTheModulesSayWhatElseIsThere(t *testing.T) {
	in := benefit()
	in.Rows = append(in.Rows,
		configure.Row{Key: "dbo.HLP_A", Name: "HLP_A", Kind: "table", Module: "other", Technical: true},
		configure.Row{Key: "dbo.HLP_B", Name: "HLP_B", Kind: "table", Module: "other", Technical: true})
	f := &fake{inspection: in, dbs: taviaDBs()}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	signinSQL(t, m, "sa", "pw")
	press(t, m, "enter", "enter") // BTAVIA, then What's in it
	see(t, m, "[ ] Everything else", "1 table Ask Chief doesn't use", "[ ] Technical tables", "2 report and log tables",
		"3 of 7 tables shared · read only")
	if flat := strings.Join(strings.Fields(m.View()), " "); !strings.Contains(flat, "BTAVIA has 7 tables. Ask Chief knows what 4 of them hold") {
		t.Fatalf("intro:\n%s", m.View())
	}
	for m.modules()[m.modCursor].ID != techModule {
		press(t, m, "down")
	}
	press(t, m, "enter")
	see(t, m, "Technical tables", "HLP_A", "HLP_B")
}

// Ticking technical tables (the module at once, or one table) says the ERP
// may rebuild them and take their access; so does the review.
func TestTickingTechnicalTablesWarns(t *testing.T) {
	in := benefit()
	in.Rows = append(in.Rows,
		configure.Row{Key: "dbo.HLP_A", Name: "HLP_A", Kind: "table", Module: "other", Technical: true},
		configure.Row{Key: "dbo.HLP_B", Name: "HLP_B", Kind: "table", Module: "other", Technical: true})
	f := &fake{inspection: in, dbs: taviaDBs(), changes: &configure.Changes{Server: "TAVIA-01", Database: "BTAVIA", Tables: 5,
		Statements: []string{"GRANT SELECT ON a TO x"}}}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	signinSQL(t, m, "sa", "pw")
	press(t, m, "enter", "enter")
	if flat := strings.Join(strings.Fields(m.View()), " "); strings.Contains(flat, "may recreate") {
		t.Fatalf("no warning while none is ticked:\n%s", m.View())
	}
	for m.modules()[m.modCursor].ID != techModule {
		press(t, m, "down")
	}
	press(t, m, " ") // the whole module
	warned := func(want string) {
		t.Helper()
		flat := strings.Join(strings.Fields(m.View()), " ")
		if !strings.Contains(flat, want) || !strings.Contains(flat, "The ERP may recreate these tables") {
			t.Fatalf("no warning (%s):\n%s", want, m.View())
		}
	}
	warned("2 technical tables ticked")
	press(t, m, " ") // untick the module
	press(t, m, "enter")
	if flat := strings.Join(strings.Fields(m.View()), " "); strings.Contains(flat, "may recreate") {
		t.Fatalf("no warning while none is ticked:\n%s", m.View())
	}
	press(t, m, " ") // one table
	warned("1 technical table ticked")
	press(t, m, "esc", "c")
	on(t, m, scrReview)
	warned("1 technical table ticked")
}
