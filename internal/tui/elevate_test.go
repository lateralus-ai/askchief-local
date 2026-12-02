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
	return Options{Enrolled: true, BridgeName: "Office server", Windows: true, Service: "Windows service",
		Elevation: "Windows will ask for administrator permission for this step only.", CanElevate: true}
}

// Windows sign-in from an ordinary window: Windows doesn't use the
// account's administrator rights there, so the database won't open. The
// setup offers to continue as administrator, where it resumes.
func TestAnOrdinaryWindowOffersToContinueAsAdministrator(t *testing.T) {
	f := benefitHere()
	m := newApp(f, winOpts())
	press(t, m, "enter", "enter") // + Add a database → Benefit ERP
	signinWindows(t, m)
	see(t, m, "Administrator rights needed", "Your Windows account can't open BDEMO from this window.",
		"Windows only uses your administrator", "in a window started as administrator.",
		"Continue as administrator", "Windows will ask for permission", "Go back", "choose another way to sign in")
	notOn(t, m, "mssql")
	press(t, m, "enter")
	run(m, elevatedMsg{f.ContinueElevated(*m.pending)})
	r := f.resumes[0]
	if r.Step != "inspect" || r.Draft.Database != "BDEMO" || r.Draft.Server != here || r.Draft.Auth != "windows" ||
		!r.Fast || r.Draft.AdminPassword != "" {
		t.Fatalf("resume %+v", r)
	}
	if m.scr != scrContinued || !m.Continued() {
		t.Fatalf("screen %v", m.scr)
	}
	see(t, m, "Continued in the administrator window.")
}

// Declined: back on the screen, nothing changed; Go back to the sign-in.
func TestADeclinedPromptChangesNothing(t *testing.T) {
	f := benefitHere()
	f.elevateErr = ErrDeclined
	m := newApp(f, winOpts())
	press(t, m, "enter", "enter")
	signinWindows(t, m)
	press(t, m, "enter")
	run(m, elevatedMsg{f.ContinueElevated(*m.pending)})
	see(t, m, "Administrator rights needed", "Nothing was changed: the administrator prompt was declined.")
	if m.Continued() || len(f.applied) != 0 {
		t.Fatal("continued")
	}
	press(t, m, "down", "enter")
	see(t, m, "How the bridge reads BDEMO")
}

// The administrator window picks up with the same choices, and its install
// asks nothing more.
func TestTheAdministratorWindowResumesWhereItLeftOff(t *testing.T) {
	f := benefitHere()
	f.windowsDenied = false // an administrator's window
	o := winOpts()
	o.Elevated, o.CanElevate, o.Elevation = true, false, ""
	o.Resume = &Resume{Step: "inspect", Fast: true, Draft: configure.Draft{Name: "BDEMO", Server: here, Database: "BDEMO",
		TrustServerCertificate: true, Auth: "windows", Mode: "create"}}
	m := newApp(f, o)
	drain(m, m.Init())
	if len(f.inspected) != 1 || f.inspected[0].Auth != "windows" || f.inspected[0].Database != "BDEMO" || !f.inspected[0].TrustServerCertificate {
		t.Fatalf("inspected %+v", f.inspected)
	}
	see(t, m, "Step 2 of 3 · What Ask Chief may read")
	press(t, m, "c", "enter", "enter") // Apply, then Apply in the box
	if len(f.applied) != 1 || f.applied[0].Stage != "config" {
		t.Fatalf("applied %+v", f.applied)
	}
	press(t, m, "enter")
	see(t, m, "Run the bridge", "Install it as a Windows service")
	notOn(t, m, "Windows will ask")
	// Esc from its sign-in goes back as the first window's would have.
	m2 := newApp(f, o)
	drain(m2, m2.Init())
	press(t, m2, "esc")
	see(t, m2, "How the bridge reads BDEMO")
	press(t, m2, "esc")
	if m2.scr != scrFound {
		t.Fatalf("screen %v", m2.scr)
	}
}

// Already an administrator and still refused: a real permission problem,
// said plainly, the driver's words on the details line.
func TestAnAdministratorStillRefusedSeesWhy(t *testing.T) {
	f := benefitHere()
	o := winOpts()
	o.Elevated, o.CanElevate = true, false
	m := newApp(f, o)
	press(t, m, "enter", "enter")
	signinWindows(t, m)
	if m.scr != scrSignin {
		t.Fatalf("screen %v", m.scr)
	}
	see(t, m, "Your Windows account can't open BDEMO: it has no access there, even as administrator.", `Details: connecting to localhost\SQLEXPRESS/BDEMO: mssql: login error: Cannot open database`)
}

// Several at once: the same screen, and every database resumes.
func TestSeveralResumeTogether(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"}, configure.DatabaseChoice{Name: "DANAOS_PROD", Product: "DANAOS"})
	f.windowsLists, f.windowsDenied = true, true
	m := newApp(f, winOpts())
	press(t, m, "enter", "enter")
	signinWindows(t, m)
	see(t, m, "Administrator rights needed", "can't open BDEMO from this window")
	r := *m.pending
	if len(r.Batch) != 2 || r.Batch[1].Draft.Database != "DANAOS_PROD" || r.Batch[1].Product != "DANAOS" {
		t.Fatalf("resume %+v", r)
	}
	f.windowsDenied, f.inspected = false, nil
	o := winOpts()
	o.Elevated, o.CanElevate, o.Resume = true, false, &r
	m = newApp(f, o)
	drain(m, m.Init())
	if len(f.inspected) != 2 || f.inspected[1].Auth != "windows" {
		t.Fatalf("inspected %+v", f.inspected)
	}
	see(t, m, "Benefit ERP · BDEMO (1 of 2)")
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
	// Continuing as administrator is first and selected; the login's
	// fields show only once its option is chosen.
	see(t, m, "Check what's in BDEMO", "but can't read inside it from", "▸ Continue as administrator",
		"Windows will ask for permission (recommended)", "Sign in with a SQL Server login", "Back")
	notOn(t, m, "Admin login")
	if v := m.View(); strings.Index(v, "Continue as administrator") > strings.Index(v, "Sign in with a SQL Server login") ||
		strings.Index(v, "Sign in with a SQL Server login") > strings.Index(v, "Back") {
		t.Fatalf("order:\n%s", v)
	}
	press(t, m, "down")
	see(t, m, "▸ Sign in with a SQL Server login")
	notOn(t, m, "Admin login") // highlighting reveals nothing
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

// After the code: the known ones and those to check; checking one as
// administrator resumes by looking again there.
func TestTheFoundScreenListsWhatToCheck(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"}, configure.DatabaseChoice{Name: "DANAOS_PROD", Product: "DANAOS"})
	f.windowsLists = true
	f.windowsDBs = []configure.DatabaseChoice{{Name: "BDEMO", Unread: true}, {Name: "DANAOS_PROD", Product: "DANAOS"}}
	m := newApp(f, winOpts())
	press(t, m, "enter")
	see(t, m, "Found on this machine", "DANAOS  DANAOS_PROD on", `BDEMO on localhost\SQLEXPRESS: check what it is`, "Enter set it up")
	notOn(t, m, "[x]")
	press(t, m, "down", "enter")
	see(t, m, "Check what's in BDEMO", "▸ Continue as administrator")
	press(t, m, "enter")
	run(m, elevatedMsg{f.ContinueElevated(*m.pending)})
	if r := f.resumes[0]; r.Step != "scan" {
		t.Fatalf("resume %+v", r)
	}
	// The administrator window looks again, and reads it.
	f.windowsDBs = nil
	o := winOpts()
	o.Elevated, o.CanElevate, o.Resume = true, false, &f.resumes[0]
	m = newApp(f, o)
	drain(m, m.Init())
	see(t, m, "[x] Benefit ERP", "[x] DANAOS")
	notOn(t, m, "check what it is")
}
