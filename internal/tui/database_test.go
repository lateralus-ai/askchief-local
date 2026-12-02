package tui

import (
	"strconv"
	"strings"
	"testing"
)

// Edit the server: the same database under the same name on another
// server (and port), so what Ask Chief has assigned to it stays; the
// sign-in is tried there again.
func TestEditingADatabasesServer(t *testing.T) {
	f := twoDBs()
	m, _ := serviceApp(f, true, false)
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
	m, _ = serviceApp(f, true, false)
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
	m, restarts := serviceApp(f, true, false)
	press(t, m, "enter")
	useButton(t, m, "Rotate the password now")
	if strings.Join(f.rotateSoon, ",") != "BDEMO" || *restarts != 1 {
		t.Fatalf("rotate %v restarts %d", f.rotateSoon, *restarts)
	}
	see(t, m, "rotates the password of askchief now")
	// A DBA's login: no such button.
	m, _ = serviceApp(f, true, false)
	press(t, m, "down", "enter")
	notOn(t, m, "Rotate the password now")
}

// Home: Stop the service while it runs, Start it when stopped.
func TestStoppingAndStartingTheService(t *testing.T) {
	state := "running"
	var did []string
	m := newApp(twoDBs(), Options{Enrolled: true, BridgeName: "Office server", Windows: true, ServiceInstalled: true,
		ServiceConfig: true, ServiceState: func() string { return state }, Elevated: true,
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

// From an ordinary window each of these opens the administrator window
// right at it.
func TestTheseChangesAskForAnAdministrator(t *testing.T) {
	f := twoDBs()
	for _, keys := range [][]string{{"enter", "down", "enter"}, {"enter", "p"}, {"t"}} {
		m := newApp(f, Options{Enrolled: true, Windows: true, ServiceInstalled: true, ServiceConfig: true, CanElevate: true,
			ServiceState: func() string { return "running" }, RestartService: func() error { return nil },
			StopService: func() error { return nil }, StartService: func() error { return nil }})
		press(t, m, keys...)
		elevate(t, m, f)
	}
	var at []string
	for _, r := range f.resumes {
		a, _ := r.openArg()
		at = append(at, a)
	}
	if strings.Join(at, " ") != "edit-server:BDEMO rotate:BDEMO stop" {
		t.Fatalf("opened at %v", at)
	}
}
