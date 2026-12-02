package tui

import (
	"errors"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// loginFailed is what the driver says to a wrong password.
var loginFailed = errors.New("connecting to DELIA-01: mssql: login error: Login failed for user 'sa'.")

// Sign in on step 2 signs in to the server before going on: a wrong
// password stays on step 2, says so plainly, and puts the cursor back in
// the password.
func TestSignInWithAWrongPasswordStaysOnTheSignIn(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), dbErr: loginFailed}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "DELIA-01", "enter")
	pickSignin(t, m, optCreate)
	press(t, m, "enter", "sa", "tab", "wrong")

	// Enter starts the sign-in without waiting for it: "Signing in…", and
	// the server is asked by the command, off the UI loop.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || len(f.listed) != 0 {
		t.Fatalf("cmd %v, listed %v", cmd, f.listed)
	}
	see(t, m, "Signing in to DELIA-01…")
	press(t, m, "x") // keys wait while it signs in
	if m.adminPass.Value() != "wrong" {
		t.Fatalf("typed while busy: %q", m.adminPass.Value())
	}
	drain(m, cmd)

	if len(f.listed) != 1 {
		t.Fatalf("listed %+v", f.listed)
	}
	if d := f.listed[0]; d.Server != "DELIA-01" || d.AdminUser != "sa" || d.AdminPassword != "wrong" || d.TrustServerCertificate != m.trustCert {
		t.Fatalf("signed in as %+v", d)
	}
	on(t, m, scrSignin)
	see(t, m, "Step 2 of 6 · How the bridge reads the database",
		`The login "sa" can't sign in to DELIA-01: check the name and password.`,
		"Details: connecting to DELIA-01: mssql: login error: Login failed for user 'sa'.")
	notOn(t, m, "Signing in", "couldn't be listed", "Which database")
	if !m.signinOpen || m.signinFocus != 2 || !m.adminPass.Focused() || m.adminUser.Focused() || m.onBtn != 0 {
		t.Fatalf("focus: open %v field %d password %v button %d", m.signinOpen, m.signinFocus, m.adminPass.Focused(), m.onBtn)
	}

	// The right password goes on to the databases.
	f.dbErr = nil
	m.adminPass.SetValue("")
	press(t, m, "pw", "enter")
	on(t, m, scrDatabase)
	see(t, m, "Databases on DELIA-01", "BDELIA")
	if d := f.listed[1]; d.AdminPassword != "pw" {
		t.Fatalf("signed in as %+v", d)
	}
}

// The [ Sign in ] button does the same: the failure keeps the step, the
// cursor in the password rather than on the button.
func TestTheSignInButtonChecksThePassword(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), dbErr: loginFailed}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "DELIA-01", "enter")
	pickSignin(t, m, optCreate)
	press(t, m, "enter", "sa", "tab", "wrong")
	useButton(t, m, "Sign in")
	on(t, m, scrSignin)
	see(t, m, `The login "sa" can't sign in to DELIA-01: check the name and password.`)
	if m.onBtn != 0 || !m.adminPass.Focused() {
		t.Fatalf("button %d, password focused %v", m.onBtn, m.adminPass.Focused())
	}
}

// A server out of reach is no sign-in either: step 2 stays.
func TestSignInToAServerOutOfReachStays(t *testing.T) {
	f := &fake{inspection: benefit(), dbErr: errors.New("connecting to DELIA-01: unable to open tcp connection with host 'DELIA-01:1433': dial tcp: i/o timeout")}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "DELIA-01", "enter")
	signinSQL(t, m, "sa", "pw")
	on(t, m, scrSignin)
	see(t, m, "Can't reach DELIA-01")
}

// The change-nothing (DBA) option's administrator sign-in is checked too.
func TestTheDBAOptionsSignInIsChecked(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), dbErr: loginFailed}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "DELIA-01", "enter")
	pickSignin(t, m, optDBA)
	press(t, m, "enter", "sa", "tab", "wrong", "enter")
	on(t, m, scrSignin)
	see(t, m, `The login "sa" can't sign in to DELIA-01: check the name and password.`)
	if !m.adminPass.Focused() {
		t.Fatal("password not focused")
	}
}

// Changing how a database is read (its database already known): the
// sign-in that reads it fails, the step stays, the cursor in the password.
func TestAFailedInspectKeepsThePasswordFocused(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), sqlErr: loginFailed}
	m := newApp(f, Options{Enrolled: true, Windows: true})
	f.windowsLists = true
	press(t, m, "enter", "DELIA-01", "enter") // the pick-list first
	press(t, m, "enter")                      // ACCOUNTS
	signinSQL(t, m, "sa", "wrong")
	on(t, m, scrSignin)
	see(t, m, `The login "sa" can't sign in to DELIA-01: check the name and password.`)
	if !m.adminPass.Focused() || m.signinFocus != 2 {
		t.Fatalf("focus %d", m.signinFocus)
	}
}

// Removing the bridge checks the administrator's sign-in first: a wrong
// password removes nothing (the service, Ask Chief's record, the settings
// all stay), and the cursor goes back to the password.
func TestRemoveTheBridgeWithAWrongAdminPasswordRemovesNothing(t *testing.T) {
	f := removable()
	f.adminErr = errors.New("signing in as an administrator: mssql: login error: Login failed for user 'sa'.")
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service", ServiceInstalled: true})
	press(t, m, "r", "sa", "tab", "wrong", "tab", "GCP Test")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	see(t, m, `Signing in to localhost\SQLEXPRESS…`)
	drain(m, cmd)
	on(t, m, scrRemove)
	see(t, m, `The login "sa" can't sign in to localhost\SQLEXPRESS: check the name and password. Nothing was removed.`,
		"Details: signing in as an administrator")
	if f.uninstalled || len(f.dropped) != 0 || f.revoked || f.forgot {
		t.Fatalf("removed: uninstalled %v dropped %v revoked %v forgot %v", f.uninstalled, f.dropped, f.revoked, f.forgot)
	}
	if !m.rmAdminPass.Focused() || m.rmName.Focused() || m.rmAdminUser.Focused() {
		t.Fatal("password not focused")
	}
	if len(f.adminChecks) != 1 || f.adminChecks[0] != "BDEMO:sa:wrong" {
		t.Fatalf("checked %v", f.adminChecks)
	}

	// Right: the sign-in checked, then the service's uninstall starts.
	f.adminErr = nil
	m.rmAdminPass.SetValue("pw")
	m.rmFocus = 2
	m.focusRemove()
	press(t, m, "enter")
	if len(f.adminChecks) != 2 || f.adminChecks[1] != "BDEMO:sa:pw" || m.err != "" {
		t.Fatalf("checked %v, err %q", f.adminChecks, m.err)
	}
	run(m, uninstallMsg{f.UninstallService()})
	see(t, m, `✓ dropped the login "askchief"`)
	if f.dropped[0] != "BDEMO:sa:pw" {
		t.Fatalf("dropped %v", f.dropped)
	}
}

// Uninstalling from Windows' Apps, removing the logins: the same check.
func TestUninstallWithAWrongAdminPasswordRemovesNothing(t *testing.T) {
	f := bridgeConns()
	f.adminErr = errors.New("signing in as an administrator: mssql: login error: Login failed for user 'sa'.")
	m := uninstallApp(f)
	press(t, m, "down", "sa", "tab", "wrong")
	useButton(t, m, "Uninstall")
	on(t, m, scrRemove)
	see(t, m, `The login "sa" can't sign in to OFFICE\SQLEXPRESS: check the name and password. Nothing was removed.`)
	if f.uninstalled || len(f.dropped) != 0 || f.revoked || f.forgot {
		t.Fatal("removed something")
	}
	if m.rmFocus != 2 || !m.rmAdminPass.Focused() || m.onBtn != 0 {
		t.Fatalf("focus %d button %d", m.rmFocus, m.onBtn)
	}
}

// No logins to drop: nothing to sign in to, the removal starts at once.
func TestUninstallKeepingTheLoginsSignsInNowhere(t *testing.T) {
	f := bridgeConns()
	f.adminErr = errors.New("not asked")
	m := uninstallApp(f)
	press(t, m, "space")
	useButton(t, m, "Uninstall")
	run(m, uninstallMsg{f.UninstallService()})
	on(t, m, scrRemoved)
	if len(f.adminChecks) != 0 {
		t.Fatalf("checked %v", f.adminChecks)
	}
}
