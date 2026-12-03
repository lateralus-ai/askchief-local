package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

const here = `localhost\SQLEXPRESS`

func fastFake(dbs ...configure.DatabaseChoice) *fake {
	return &fake{inspection: benefit(), local: []string{here}, dbs: dbs,
		changes: &configure.Changes{Server: here, CreateLogin: true, CreateUser: true, FirstTime: true, Tables: 3,
			Statements: []string{"GRANT SELECT ON OBJECT::[dbo].[PLWO] TO [askchief];"}}}
}

func notOn(t *testing.T, m *Model, words ...string) {
	t.Helper()
	v := m.View()
	for _, w := range words {
		if strings.Contains(v, w) {
			t.Fatalf("%q shown:\n%s", w, v)
		}
	}
}

// One known system found by the screen's own Windows account: one line,
// Enter goes straight to the sign-in; three steps.
func TestOneSystemFoundIsSetUpStraightAway(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"}, configure.DatabaseChoice{Name: "master", System: true})
	f.windowsLists = true
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server", Windows: true})
	press(t, m, "enter") // Home: "+ Add a database"
	see(t, m, "Found on this machine", "Benefit ERP", `BDEMO on localhost\SQLEXPRESS`, "Something else…", "Enter set it up")
	notOn(t, m, "[x]", "Space tick")
	press(t, m, "enter")
	see(t, m, "Step 1 of 3 · How the bridge reads BDEMO")
	signinSQL(t, m, "sa", "pw")
	d := f.inspected[0]
	if d.Server != here || d.Database != "BDEMO" || !d.TrustServerCertificate || d.AdminUser != "sa" {
		t.Fatalf("draft %+v", d)
	}
	// No "What's in it": straight to the choices, then the review.
	see(t, m, "Step 2 of 3 · What Ask Chief may read")
	press(t, m, "c")
	see(t, m, "Step 3 of 3 · Review", "[ Apply ]")
}

// The Windows account can't list them: the administrator login is asked
// once, up front, and kept for the sign-in.
func TestTheAdminLoginIsAskedOnceAndKept(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	m := newApp(f, Options{Enrolled: true, Windows: true})
	press(t, m, "enter")
	see(t, m, "Look for databases on this machine", here, "never saved")
	press(t, m, "sa", "tab", "pw", "enter")
	last := f.listed[len(f.listed)-1]
	if last.AdminUser != "sa" || last.AdminPassword != "pw" || last.Server != here {
		t.Fatalf("listed %+v", last)
	}
	press(t, m, "enter") // set it up
	see(t, m, "How the bridge reads BDEMO")
	if m.adminUser.Value() != "sa" || m.adminPass.Value() != "pw" {
		t.Fatalf("not kept: %q %q", m.adminUser.Value(), m.adminPass.Value())
	}
	pickSignin(t, m, optCreate)
	press(t, m, "enter", "enter", "enter") // open, then through the filled fields
	if d := f.inspected[0]; d.AdminUser != "sa" || d.AdminPassword != "pw" {
		t.Fatalf("draft %+v", d)
	}
}

// Off Windows the login is asked straight away; a failed look stays there.
func TestALookThatFailsSaysSo(t *testing.T) {
	f := fastFake()
	f.dbErr = errFake("login failed for user 'sa'")
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "sa", "tab", "bad", "enter")
	see(t, m, "Look for databases on this machine", "couldn't be listed", "login failed for user 'sa'", "set it up by hand")
	press(t, m, "esc")
	if m.scr != scrServer {
		t.Fatalf("screen %v", m.scr)
	}
}

// Nothing known found, or no SQL Server here: the manual steps.
func TestNothingFoundGoesToTheManualSteps(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "ACCOUNTS"})
	f.windowsLists = true
	m := newApp(f, Options{Enrolled: true, Windows: true})
	press(t, m, "enter")
	if m.scr != scrServer {
		t.Fatalf("screen %v", m.scr)
	}
	see(t, m, "Step 1 of 6 · Database server")
	g := fastFake()
	g.local = nil
	m = newApp(g, Options{Enrolled: true, Windows: true})
	press(t, m, "enter")
	if m.scr != scrServer || len(g.listed) != 0 {
		t.Fatalf("screen %v listed %v", m.scr, g.listed)
	}
}

// Several found: ticked; one sign-in for the server, each database's
// choices in turn, one review and one yes, then each applied.
func TestSeveralSystemsAreSetUpTogether(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"},
		configure.DatabaseChoice{Name: "DANAOS_PROD", Product: "DANAOS"}, configure.DatabaseChoice{Name: "master", System: true})
	f.windowsLists = true
	m := newApp(f, Options{Windows: true, Service: "Windows service"}) // the first run: after the code
	press(t, m, "ACB-GOOD", "enter", "enter")
	see(t, m, "Found on this machine", "[x] Benefit ERP", "[x] DANAOS", "Something else…", "Space tick · Enter set up the ticked ones")
	press(t, m, "enter")
	see(t, m, "Step 1 of 3 · How the bridge reads BDEMO and DANAOS_PROD")
	notOn(t, m, "Change nothing") // the DBA path is one database at a time
	signinSQL(t, m, "sa", "pw")
	if len(f.inspected) != 2 || f.inspected[0].Database != "BDEMO" || f.inspected[1].Database != "DANAOS_PROD" ||
		f.inspected[1].AdminUser != "sa" || f.inspected[0].Name == f.inspected[1].Name {
		t.Fatalf("inspected %+v", f.inspected)
	}
	see(t, m, "Step 2 of 3 · What Ask Chief may read · Benefit ERP · BDEMO (1 of 2)")
	press(t, m, "c")
	see(t, m, "DANAOS · DANAOS_PROD (2 of 2)")
	press(t, m, "esc") // back to the first database's choices
	see(t, m, "Benefit ERP · BDEMO (1 of 2)")
	press(t, m, "c", "c")
	see(t, m, "Step 3 of 3 · Review", "Benefit ERP · BDEMO on", "DANAOS · DANAOS_PROD on", "Each database gets only its own grants", "[ Apply ]")
	press(t, m, "enter")
	if len(f.applied) != 0 {
		t.Fatal("applied without asking")
	}
	see(t, m, "Apply these changes to the SQL Server?")
	press(t, m, "enter")
	if len(f.applied) != 2 || f.applied[0].Database != "BDEMO" || f.applied[1].Database != "DANAOS_PROD" {
		t.Fatalf("applied %+v", f.applied)
	}
	see(t, m, "Applied", "Benefit ERP · BDEMO", "DANAOS · DANAOS_PROD", "✓ checked")
	press(t, m, "enter")
	see(t, m, "Run the bridge", "reach BDEMO and DANAOS_PROD")
	press(t, m, "enter")
	run(m, installMsg{f.Install()})
	see(t, m, "All set", "Office server → BDEMO (Benefit ERP", "Office server → DANAOS_PROD (DANAOS", "installed as a Windows service")
}

// Two databases of the same system: both listed, neither chosen over the
// other.
func TestTwoOfTheSameSystemAreNotPreselected(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"},
		configure.DatabaseChoice{Name: "BDEMO_OLD", Product: "Benefit ERP"}, configure.DatabaseChoice{Name: "DANAOS_PROD", Product: "DANAOS"})
	f.windowsLists = true
	m := newApp(f, Options{Enrolled: true, Windows: true})
	press(t, m, "enter")
	see(t, m, "[ ] Benefit ERP  BDEMO on", "[ ] Benefit ERP  BDEMO_OLD on", "[x] DANAOS", "2 databases look like Benefit ERP")
	press(t, m, "down", "down", "space") // untick DANAOS: nothing ticked
	press(t, m, "enter")
	see(t, m, "Tick what to set up")
	press(t, m, "up", "up", "space", "enter") // just BDEMO: set up on its own
	see(t, m, "Step 1 of 3 · How the bridge reads BDEMO")
	if len(m.batch) != 0 {
		t.Fatal("a batch of one")
	}
}

// Home lists the systems found and not set up yet; one opens straight on
// its sign-in.
func TestHomeListsTheSystemsNotSetUpYet(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"}, configure.DatabaseChoice{Name: "DANAOS_PROD", Product: "DANAOS"})
	f.windowsLists = true
	f.conns = []configure.Summary{{Name: "BDEMO", Server: here, Database: "BDEMO", Product: "Benefit ERP", Objects: 68}}
	m := newApp(f, Options{Enrolled: true, Windows: true, Service: "Windows service", ServiceInstalled: true})
	drain(m, m.Init())
	see(t, m, "+ DANAOS found in DANAOS_PROD: add it", "+ Add a database")
	notOn(t, m, "Benefit ERP found")
	press(t, m, "down", "enter")
	see(t, m, "Step 1 of 3 · How the bridge reads DANAOS_PROD")
	press(t, m, "esc")
	if m.scr != scrHome {
		t.Fatalf("screen %v", m.scr)
	}
}

type errFake string

func (e errFake) Error() string { return string(e) }

// Kostas's server took TCP only on port 60002: the look takes the server
// with its port written either way, and trusts it as this machine's.
func TestALookTakesAServerWithItsPort(t *testing.T) {
	for _, typed := range []string{"localhost:60002", "localhost,60002", `localhost\MSSQLSERVER,60002`} {
		f := fastFake(configure.DatabaseChoice{Name: "BDELIA", Product: "Benefit ERP"})
		m := newApp(f, Options{Enrolled: true})
		press(t, m, "enter")
		see(t, m, "Look for databases on this machine")
		m.server.SetValue(typed)
		press(t, m, "sa", "tab", "pw", "enter")
		last := f.listed[len(f.listed)-1]
		if last.Server != "localhost" || last.Port != 60002 || !last.TrustServerCertificate {
			t.Fatalf("%q: listed %+v", typed, last)
		}
	}
}

// The manual server step: the reach check gets the port, and so does the
// sign-in's draft; `host\MSSQLSERVER` is the default instance.
func TestTheServerStepTakesAPortEitherWay(t *testing.T) {
	for typed, want := range map[string]string{
		"localhost,60002":             "localhost|60002",
		"ERP-PROD-WE-001:60002":       "ERP-PROD-WE-001|60002",
		`ERP-PROD-WE-001\MSSQLSERVER`: "ERP-PROD-WE-001|0",
		`localhost\SQLEXPRESS`:        `localhost\SQLEXPRESS|0`,
	} {
		f := &fake{}
		m := newApp(f, Options{Enrolled: true})
		m.scr = scrType
		press(t, m, "enter", typed, "enter")
		if len(f.reached) != 1 || f.reached[0] != want {
			t.Fatalf("%q: reached %v", typed, f.reached)
		}
		server, port, _ := strings.Cut(want, "|")
		if got := fmt.Sprintf("%s|%d", m.draft.Server, m.draft.Port); got != server+"|"+port {
			t.Fatalf("%q: draft %s", typed, got)
		}
	}
}
