package tui

import (
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

func bridgeConns() *fake {
	return &fake{conns: []configure.Summary{
		{Name: "BDEMO", Server: `OFFICE\SQLEXPRESS`, Database: "BDEMO", Auth: "sql", Login: "askchief", CreatedLogin: true},
		{Name: "WIN", Server: "DB-03", Database: "WIN", Auth: "windows"},
		{Name: "DANAOS", Server: "DB-02", Database: "DANAOS", Auth: "sql", Login: "dba_made"},
	}}
}

// "Remove the bridge" on Home removes the bridge's own logins
// (Backend.RemoveLogins): the setup's and the Windows sign-in's, never a
// DBA's; on Windows the administrator may be this Windows account (the
// login left empty).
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
