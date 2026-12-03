package tui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// Edit the server: the same database under the same name on another
// server (and port), so what Ask Chief has assigned to it stays; the
// sign-in is tried there again.
func TestEditingADatabasesServer(t *testing.T) {
	f := twoDBs()
	m, _ := serviceApp(f)
	press(t, m, "enter", "down") // BDEMO's screen, Edit the server
	see(t, m, "▸ Edit the server")
	press(t, m, "enter")
	on(t, m, scrServer)
	if m.server.Value() != `OFFICE\SQLEXPRESS` {
		t.Fatalf("server %q", m.server.Value())
	}
	m.server.SetValue("NEW-SRV,14330")
	press(t, m, "enter")
	on(t, m, scrSignin)
	if m.draft.Name != "BDEMO" || m.draft.Database != "BDEMO" || m.draft.Server != "NEW-SRV" || m.draft.Port != 14330 || !m.changing {
		t.Fatalf("draft %+v", m.draft)
	}
	signinSQL(t, m, "sa", "pw")
	if len(f.inspected) != 1 || f.inspected[0].Name != "BDEMO" || f.inspected[0].Server != "NEW-SRV" || f.inspected[0].Port != 14330 {
		t.Fatalf("inspected %+v", f.inspected)
	}
	// Esc on the server screen goes back to the database.
	m, _ = serviceApp(f)
	press(t, m, "enter", "down", "enter", "esc")
	on(t, m, scrDB)
}

func TestServerAndPort(t *testing.T) {
	for in, want := range map[string]string{
		"SRV":            "SRV 0",
		`SRV\SQLEXPRESS`: `SRV\SQLEXPRESS 0`,
		"SRV,1433":       "SRV 1433",
		" SRV , 2000 ":   "SRV 2000",
		"SRV,nope":       "SRV,nope 0",
	} {
		h, p := serverAndPort(in)
		if got := h + " " + itoa(p); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// Rotate the password now: for a login the setup made; the service
// restarts and rotates it (the 30-day rotation's own code).
func TestRotatingAPasswordNow(t *testing.T) {
	f := twoDBs()
	m, restarts := serviceApp(f)
	press(t, m, "enter")
	useButton(t, m, "Rotate the password now")
	if strings.Join(f.rotateSoon, ",") != "BDEMO" || *restarts != 1 {
		t.Fatalf("rotate %v restarts %d", f.rotateSoon, *restarts)
	}
	see(t, m, "rotates the password of askchief now")
	// A DBA's login: no such button.
	m, _ = serviceApp(f)
	press(t, m, "down", "enter")
	notOn(t, m, "Rotate the password now")
}

// Home: Stop the service while it runs, Start it when stopped.
func TestStoppingAndStartingTheService(t *testing.T) {
	state := "running"
	var did []string
	m := newApp(twoDBs(), Options{Enrolled: true, BridgeName: "Office server", Windows: true, ServiceInstalled: true,
		ServiceConfig: true, ServiceState: func() string { return state },
		RestartService: func() error { return nil },
		StopService:    func() error { did = append(did, "stop"); state = "stopped"; return nil },
		StartService:   func() error { did = append(did, "start"); state = "running"; return nil }})
	see(t, m, "[ Restart the service ]", "[ Stop the service ]")
	useButton(t, m, "Stop the service")
	see(t, m, "The service was stopped", "[ Start the service ]")
	useButton(t, m, "Start the service")
	see(t, m, "The service was started.", "[ Stop the service ]")
	if strings.Join(did, ",") != "stop,start" {
		t.Fatalf("did %v", did)
	}
}

// Edit the server when the login's access stays exactly as it is: the new
// server is still saved (it used to stop at "Nothing to change."), and the
// service restarts to read the database there.
func TestEditingOnlyTheServerSavesIt(t *testing.T) {
	f := installedConns()
	f.changes = &configure.Changes{}
	m, restarts := serviceApp(f)
	press(t, m, "enter", "down", "enter") // BDEMO, Edit the server
	on(t, m, scrServer)
	m.server.SetValue(`localhost:60002\SQLEXPRESS`)
	press(t, m, "enter")
	on(t, m, scrSignin)
	signinWindows(t, m)
	press(t, m, "c")
	on(t, m, scrReview)
	see(t, m, "Nothing is changed on SQL Server", `at localhost\SQLEXPRESS,60002 from now on (it was localhost\SQLEXPRESS)`,
		"the service restarts to read it there")
	press(t, m, "enter")
	see(t, m, "Save the new server for BDEMO?")
	press(t, m, "enter")
	if len(f.applied) != 1 || f.applied[0].Server != `localhost\SQLEXPRESS` || f.applied[0].Port != 60002 || f.applied[0].Name != "BDEMO" {
		t.Fatalf("applied %+v", f.applied)
	}
	on(t, m, scrApplied)
	press(t, m, "enter")
	if *restarts != 1 {
		t.Fatalf("restarts %d:\n%s", *restarts, m.View())
	}
	// The same server unchanged: still nothing to do.
	m, _ = serviceApp(f)
	press(t, m, "enter", "down", "enter", "enter")
	signinWindows(t, m)
	press(t, m, "c", "enter")
	see(t, m, "Nothing to change.")
}

// Windows sign-in is for this machine's SQL Servers, however they are
// written; another machine's is refused.
func TestWindowsSigninForEveryLocalForm(t *testing.T) {
	m, _ := serviceApp(installedConns())
	m.hostname = "SQL-01"
	for _, s := range []string{"localhost", `localhost:60002\SQLEXPRESS`, `localhost\MSSQLSERVER,60002`, "localhost,60002",
		".", `(local)\SQLEXPRESS`, "SQL-01:60002", `sql-01.corp.example\SQLEXPRESS`, "127.0.0.1,1433"} {
		m.server.SetValue(s)
		if why := m.windowsSignin(); why != "" {
			t.Errorf("%q: %s", s, why)
		}
	}
	m.server.SetValue("OTHER-SQL:60002")
	if m.windowsSignin() == "" {
		t.Error("another machine's server allowed Windows sign-in")
	}
}

// A database already set up is not offered again because its server was
// written another way (with its port, its instance's default name, ...).
func TestAFoundDatabaseAlreadySetUpIsNotOfferedAgain(t *testing.T) {
	f := installedConns()
	f.conns[0].Server, f.conns[0].Port = `localhost\SQLEXPRESS`, 60002
	m, _ := serviceApp(f)
	m.found = []foundDB{
		{Product: "Benefit ERP", Database: "BDEMO", Server: `localhost\SQLEXPRESS`},
		{Product: "Benefit ERP", Database: "BDEMO", Server: `.\SQLEXPRESS`},
		{Product: "Benefit ERP", Database: "BSTORAGE", Server: `localhost\SQLEXPRESS`},
	}
	got := m.remaining()
	if len(got) != 1 || got[0].Database != "BSTORAGE" {
		t.Fatalf("remaining %+v", got)
	}
}
