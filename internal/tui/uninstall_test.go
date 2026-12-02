package tui

import (
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// uninstallApp is the app as Windows' Apps opens it (uninstall
// --interactive): resumed at the uninstall step.
func uninstallApp(f *fake) *Model {
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Windows: true, Service: "Windows service",
		ServiceInstalled: true, Elevated: true, Resume: &Resume{Step: "uninstall"}})
	m.Init()
	return m
}

func bridgeConns() *fake {
	return &fake{conns: []configure.Summary{
		{Name: "BDEMO", Server: `OFFICE\SQLEXPRESS`, Database: "BDEMO", Auth: "sql", Login: "askchief", CreatedLogin: true},
		{Name: "WIN", Server: "DB-03", Database: "WIN", Auth: "windows"},
		{Name: "DANAOS", Server: "DB-02", Database: "DANAOS", Auth: "sql", Login: "dba_made"},
	}}
}

// Windows' Apps runs uninstall --interactive: what goes, the choice to
// remove the bridge's logins too (ticked), Uninstall and Cancel.
func TestUninstallFromApps(t *testing.T) {
	f := bridgeConns()
	m := uninstallApp(f)
	on(t, m, scrRemove)
	see(t, m, "Uninstall the Ask Chief bridge", "stop and uninstall the service", "tell Ask Chief to revoke this bridge",
		"its entry in Apps", "[x] Also remove the bridge's SQL Server logins and permissions",
		`askchief on OFFICE\SQLEXPRESS`, `NT SERVICE\askchief-bridge on DB-03`, "leave the login empty to use your Windows account",
		"[ Uninstall ]", "[ Cancel ]")
	notOn(t, m, "dba_made", "type the bridge's name", "⚠")
	useButton(t, m, "Uninstall")
	run(m, uninstallMsg{f.UninstallService()})
	on(t, m, scrRemoved)
	if strings.Join(f.dropped, ",") != "BDEMO::,WIN::" {
		t.Fatalf("dropped %v", f.dropped)
	}
	if !f.revoked || !f.forgot {
		t.Fatalf("revoked %v forgot %v", f.revoked, f.forgot)
	}
}

// Unticked: the logins and permissions stay.
func TestUninstallKeepingTheLogins(t *testing.T) {
	f := bridgeConns()
	m := uninstallApp(f)
	press(t, m, "space")
	see(t, m, "[ ] Also remove", "They stay as they are")
	notOn(t, m, "Admin login")
	useButton(t, m, "Uninstall")
	run(m, uninstallMsg{f.UninstallService()})
	if len(f.dropped) != 0 {
		t.Fatalf("dropped %v", f.dropped)
	}
	see(t, m, "left the SQL Server logins and permissions as they are")
}

// Cancel touches nothing and ends the app.
func TestUninstallCancelled(t *testing.T) {
	f := bridgeConns()
	m := uninstallApp(f)
	if !useButton(t, m, "Cancel") {
		t.Fatal("Cancel didn't end the app")
	}
	if len(f.dropped) != 0 || f.revoked || f.forgot {
		t.Fatal("touched something")
	}
}

// "Remove the bridge" on Home and Windows' uninstall screen remove the same
// logins the same way (Backend.RemoveLogins): the setup's and the Windows
// sign-in's, never a DBA's; on Windows the administrator may be this
// Windows account (the login left empty).
func TestRemoveTheBridgeDropsTheWindowsSignInsLoginToo(t *testing.T) {
	f := bridgeConns()
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Windows: true, Service: "Windows service", ServiceInstalled: true})
	press(t, m, "r")
	see(t, m, `drop the SQL login "askchief" it created on OFFICE\SQLEXPRESS`,
		`drop the SQL login "NT SERVICE\askchief-bridge" of its Windows sign-in on DB-03`,
		`the login "dba_made" on DB-02 is left alone`, "Leave the login empty to use your Windows account")
	m.rmAdminUser.SetValue("")
	m.rmFocus = 2
	m.focusRemove()
	press(t, m, "GCP Test", "enter")
	run(m, uninstallMsg{f.UninstallService()})
	on(t, m, scrRemoved)
	if strings.Join(f.dropped, ",") != "BDEMO::,WIN::" || strings.Join(f.adminChecks, ",") != "BDEMO::,WIN::" {
		t.Fatalf("dropped %v checked %v", f.dropped, f.adminChecks)
	}
	see(t, m, `✓ dropped the login "askchief"`, `✓ dropped the login "NT SERVICE\askchief-bridge" on DB-03`, `left the login "dba_made"`)
}
