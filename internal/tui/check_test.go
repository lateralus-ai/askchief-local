package tui

import (
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

func benefitHere() *fake {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	f.windowsLists, f.windowsDenied = true, true
	return f
}

func winOpts() Options {
	return Options{Enrolled: true, BridgeName: "Office server", Windows: true, Service: "Windows service"}
}

// Windows sign-in refused (the setup runs as an administrator already): a
// real permission problem, said plainly, the driver's words on the details
// line; the sign-in stays.
func TestAWindowsSignInRefusedSeesWhy(t *testing.T) {
	f := benefitHere()
	m := newApp(f, winOpts())
	press(t, m, "enter", "enter")
	signinWindows(t, m)
	if m.scr != scrSignin {
		t.Fatalf("screen %v", m.scr)
	}
	see(t, m, "Your Windows account can't open BDEMO: it has no access there, even as administrator.", `Details: connecting to localhost\SQLEXPRESS/BDEMO: mssql: login error: Cannot open database`)
	notOn(t, m, "from this window", "Continue as administrator")
}

// A database the Windows account can see but not read inside is listed to
// check, not hidden; an administrator login reads it, then it's set up as
// any found one.
func TestAnUnreadableDatabaseIsListedToCheck(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	f.windowsLists = true
	f.windowsDBs = []configure.DatabaseChoice{{Name: "BDEMO", Unread: true}, {Name: "master", System: true}}
	m := newApp(f, winOpts())
	drain(m, m.Init())
	see(t, m, `+ BDEMO on localhost\SQLEXPRESS: check what it is`, "+ Add a database")
	press(t, m, "enter")
	// The login's fields show only once its option is chosen.
	see(t, m, "Check what's in BDEMO", "can be seen, but not read inside", "▸ Sign in with a SQL Server login", "Back")
	notOn(t, m, "Admin login", "administrator (recommended)")
	if v := m.View(); strings.Index(v, "Sign in with a SQL Server login") > strings.Index(v, "Back") {
		t.Fatalf("order:\n%s", v)
	}
	press(t, m, "enter")
	see(t, m, "Admin login", "Password")
	press(t, m, "esc")
	notOn(t, m, "Admin login")
	press(t, m, "enter", "sa", "tab", "pw", "enter")
	last := f.listed[len(f.listed)-1]
	if last.AdminUser != "sa" || last.AdminPassword != "pw" {
		t.Fatalf("listed %+v", last)
	}
	see(t, m, "Found on this machine", `Benefit ERP  BDEMO on localhost\SQLEXPRESS`)
	notOn(t, m, "check what it is")
	press(t, m, "enter")
	see(t, m, "How the bridge reads BDEMO")
	if m.adminUser.Value() != "sa" || m.adminPass.Value() != "pw" {
		t.Fatal("the login isn't kept")
	}
	press(t, m, "esc", "esc")
	if m.scr != scrHome {
		t.Fatalf("screen %v", m.scr)
	}
}

// After the code: the known ones and those to check.
func TestTheFoundScreenListsWhatToCheck(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"}, configure.DatabaseChoice{Name: "DANAOS_PROD", Product: "DANAOS"})
	f.windowsLists = true
	f.windowsDBs = []configure.DatabaseChoice{{Name: "BDEMO", Unread: true}, {Name: "DANAOS_PROD", Product: "DANAOS"}}
	m := newApp(f, winOpts())
	press(t, m, "enter")
	see(t, m, "Found on this machine", "DANAOS  DANAOS_PROD on", `BDEMO on localhost\SQLEXPRESS: check what it is`, "Enter set it up")
	notOn(t, m, "[x]")
	press(t, m, "down", "enter")
	see(t, m, "Check what's in BDEMO", "▸ Sign in with a SQL Server login")
}
