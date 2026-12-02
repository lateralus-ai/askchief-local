package main

import (
	"bufio"
	"errors"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/status"
	"github.com/lateralus-ai/askchief-local/internal/tui"
)

// The command line's administrator sign-in: the environment's when set
// (Windows: none is the Windows account), else asked once per server.
func TestTheAdminSignInIsAskedOncePerServer(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	var out strings.Builder
	in := bufio.NewReader(strings.NewReader("sa\npw-a\nadmin2\npw-b\n"))
	admin := adminFromEnvOrAsk(env(nil), false, in, &out)
	for _, c := range []struct{ server, user, pass string }{
		{`OFFICE\SQLEXPRESS`, "sa", "pw-a"}, {`office\sqlexpress`, "sa", "pw-a"}, {"DB-02", "admin2", "pw-b"}, {"DB-02", "admin2", "pw-b"},
	} {
		if u, p := admin(c.server); u != c.user || p != c.pass {
			t.Fatalf("%s: %q %q", c.server, u, p)
		}
	}
	if strings.Count(out.String(), "administrator login on") != 2 {
		t.Fatalf("asked:\n%s", out.String())
	}
	envAdmin := adminFromEnvOrAsk(env(map[string]string{"ASKCHIEF_ADMIN_USER": "sa", "ASKCHIEF_ADMIN_PASSWORD": "x"}), false, bufio.NewReader(strings.NewReader("")), &out)
	if u, p := envAdmin("S"); u != "sa" || p != "x" {
		t.Fatalf("%q %q", u, p)
	}
	if u, _ := adminFromEnvOrAsk(env(nil), true, bufio.NewReader(strings.NewReader("")), &out)("S"); u != "" {
		t.Fatalf("Windows: %q, want this Windows account", u)
	}
}

// uninstall --database says what each database's login came to, and fails
// (so the settings it needs again are kept) when one couldn't be removed.
func TestUninstallDatabaseReportsEachLogin(t *testing.T) {
	cfg := &config.Config{Connections: []config.Connection{{Name: "DANAOS", User: "dba_made"}}}
	done := []configure.LoginRemoval{
		{Removal: &configure.Removal{Name: "BDEMO", Server: "S", Database: "BDEMO", Login: "askchief", User: "askchief", Shared: true}},
		{Removal: &configure.Removal{Name: "BDEMO_ARCHIVE", Server: "S", Login: "askchief", DropLogin: true}},
		{Removal: &configure.Removal{Name: "WIN", Server: "DB-03", Login: configure.WindowsServiceAccount, DropLogin: true}},
	}
	var out strings.Builder
	if err := reportLogins(done, cfg, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BDEMO: dropped the user askchief", "the login stays while another database uses it",
		"BDEMO_ARCHIVE: dropped the login askchief", `WIN: dropped the login NT SERVICE\askchief-bridge`,
		"DANAOS: the login dba_made was not created by the setup; left alone."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("lacks %q:\n%s", want, out.String())
		}
	}
	done[2].Err = errors.New("login failed")
	if err := reportLogins(done, cfg, &out); err == nil || !strings.Contains(err.Error(), "WIN") {
		t.Fatalf("err %v", err)
	}
}

// An ordinary window that reads only the service's public status: Home has
// the bridge's names from it, as its own input; the configuration gets no
// token in its place, so nothing reaches Ask Chief on its behalf.
func TestThePublicStatusIsHomesOwnInput(t *testing.T) {
	cfg := &config.Config{RelayURL: config.DefaultRelayURL}
	pub := &status.Public{Bridge: "GCP Test", Organization: "Lateralus"}
	enrolled, name, org := homeIdentity(cfg, pub, false)
	if !enrolled || name != "GCP Test" || org != "Lateralus" || cfg.BridgeToken != "" || cfg.BridgeName != "" {
		t.Fatalf("%v %q %q, cfg %+v", enrolled, name, org, cfg)
	}
	if enrolled, _, _ := homeIdentity(cfg, nil, true); !enrolled {
		t.Fatal("locked: Home, not the setup code")
	}
	if enrolled, _, _ := homeIdentity(cfg, nil, false); enrolled {
		t.Fatal("no token: the setup code")
	}
	cfg.BridgeToken, cfg.BridgeName = "tok", "Office"
	if enrolled, name, _ := homeIdentity(cfg, nil, false); !enrolled || name != "Office" {
		t.Fatalf("%v %q", enrolled, name)
	}
}

// Continuing as administrator: the same configuration, catalog and relay,
// and the resume file; a declined prompt is the setup's decline.
func TestRelaunchCarriesTheSetupsArguments(t *testing.T) {
	var got []string
	a := setupArgs{path: "/home/me/config.json", catalogFile: "c.json", relayURL: "http://localhost:8080"}
	if err := relaunch(a, []string{"-resume", "/tmp/r.json"}, func(args ...string) error { got = args; return nil }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "configure -config /home/me/config.json -resume /tmp/r.json -catalog c.json -relay http://localhost:8080" {
		t.Fatalf("args %v", got)
	}
	if err := relaunch(a, nil, func(...string) error { return install.ErrDeclined }); !errors.Is(err, tui.ErrDeclined) {
		t.Fatalf("err %v", err)
	}
}

// A Home change resumed with sudo works on the service's own files, which
// are never handed to the user who started it.
func TestTheServicesFilesAreNeverGivenBack(t *testing.T) {
	if p := serviceConfigPath(); p != "" && setupFiles(p) != nil {
		t.Fatalf("would give back %v", setupFiles(p))
	}
}

// The Apps entry's command line opens the uninstall screen, in the
// uninstaller under Program Files, which an administrator may run (never the
// service's own copy, which never runs as one).
func TestTheAppsEntryOpensTheUninstallScreen(t *testing.T) {
	exe := `C:\Program Files\AskChief\Bridge\askchief-bridge.exe`
	if serviceCopyElevated(true, `C:\ProgramData\AskChief\Bridge\bin\askchief-bridge.exe`) {
		t.Fatal("this test's program taken for the service's copy")
	}
	var cmd string
	for _, v := range install.UninstallValues(exe, "v0.6.4", 1) {
		if v.Name == "UninstallString" {
			cmd = v.Str
		}
	}
	if cmd != `"`+exe+`" uninstall --interactive` {
		t.Fatalf("UninstallString %q", cmd)
	}
	args := strings.Fields(strings.TrimPrefix(cmd, `"`+exe+`" `))
	if args[0] != "uninstall" {
		t.Fatalf("command %q", args[0])
	}
	keep, dropDB, resume := uninstallArgs(args[1:])
	if keep || dropDB || resume == nil || resume.Step != "uninstall" {
		t.Fatalf("keep %v database %v resume %+v", keep, dropDB, resume)
	}
	if keep, dropDB, resume := uninstallArgs([]string{"--keep-config", "--database"}); !keep || !dropDB || resume != nil {
		t.Fatalf("keep %v database %v resume %+v", keep, dropDB, resume)
	}
}

// Every administrator's setup, configure or restart of an installed bridge
// refreshes the Apps entry and its uninstaller; nothing else does (install
// itself, uninstall removes them, the service never).
func TestAnAdministratorsRunRefreshesTheAppsEntry(t *testing.T) {
	for _, cmd := range []string{"", "configure", "restart"} {
		if !refreshesApp(cmd, true, true) {
			t.Errorf("%q: not refreshed", cmd)
		}
		if refreshesApp(cmd, false, true) || refreshesApp(cmd, true, false) {
			t.Errorf("%q: refreshed without an administrator, or with nothing installed", cmd)
		}
	}
	for _, cmd := range []string{"install", "uninstall", "run", "status", "version"} {
		if refreshesApp(cmd, true, true) {
			t.Errorf("%q refreshed it", cmd)
		}
	}
}
