package main

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/status"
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
	keep, dropDB, interactive := uninstallArgs(args[1:])
	if keep || dropDB || !interactive {
		t.Fatalf("keep %v database %v interactive %v", keep, dropDB, interactive)
	}
	if keep, dropDB, interactive := uninstallArgs([]string{"--keep-config", "--database"}); !keep || !dropDB || interactive {
		t.Fatalf("keep %v database %v interactive %v", keep, dropDB, interactive)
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

// The setup and the commands that change the machine run as an
// administrator on Windows and Linux; status, run and the rest never ask,
// and nothing does in a container.
func TestWhichCommandsRunAsAnAdministrator(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		for _, cmd := range []string{"", "configure", "install", "uninstall", "restart"} {
			if !adminCommand(cmd, goos, false) {
				t.Errorf("%s %q: not as an administrator", goos, cmd)
			}
			if adminCommand(cmd, goos, true) {
				t.Errorf("%s %q in a container: as an administrator", goos, cmd)
			}
		}
		for _, cmd := range []string{"status", "run", "version", "help"} {
			if adminCommand(cmd, goos, false) {
				t.Errorf("%s %q: as an administrator", goos, cmd)
			}
		}
	}
	if adminCommand("", "darwin", false) {
		t.Error("no service on macOS: nothing to elevate for")
	}
}

// Started otherwise, the program runs again as an administrator with the
// same arguments and ends with its exit code; a declined prompt or no sudo
// changes nothing and says so.
func TestStartingAgainAsAnAdministrator(t *testing.T) {
	var got []string
	var out strings.Builder
	var waited bool
	code := asAdministrator([]string{"uninstall", "--interactive"}, false, func(wait bool, args ...string) (int, error) { got, waited = args, wait; return 3, nil }, &out)
	if code != 3 || !waited || strings.Join(got, " ") != "uninstall --interactive" {
		t.Fatalf("code %d waited %v args %v", code, waited, got)
	}
	out.Reset()
	if code := asAdministrator(nil, false, func(bool, ...string) (int, error) { return 0, install.ErrDeclined }, &out); code != 1 || !strings.Contains(out.String(), "declined") {
		t.Fatalf("declined: %d %q", code, out.String())
	}
	out.Reset()
	if code := asAdministrator(nil, false, func(bool, ...string) (int, error) { return 0, install.ErrNoSudo }, &out); code != 1 || !strings.Contains(out.String(), "run it as root") {
		t.Fatalf("no sudo: %d %q", code, out.String())
	}
}

// Started in a window of its own (Explorer, the Apps entry), it hands over
// without waiting, so that window closes and only the administrator's stays.
func TestAWindowOfItsOwnClosesOnceHandedOver(t *testing.T) {
	var out strings.Builder
	waited := true
	code := asAdministrator(nil, true, func(wait bool, _ ...string) (int, error) { waited = wait; return 0, nil }, &out)
	if code != 0 || waited || strings.Contains(out.String(), "continues") {
		t.Fatalf("code %d waited %v out %q", code, waited, out.String())
	}
	out.Reset()
	if code := asAdministrator(nil, true, func(bool, ...string) (int, error) { return 0, install.ErrDeclined }, &out); code != 1 || !strings.Contains(out.String(), "declined") {
		t.Fatalf("declined: %d %q", code, out.String())
	}
}

// status reads the installed service's public status, which everyone may
// read; the service's own with -config, or when there is no public one.
func TestStatusReadsThePublicStatus(t *testing.T) {
	dir := t.TempDir()
	public := filepath.Join(dir, "public", "status.json")
	service := filepath.Join(dir, "etc", "config.json")
	os.MkdirAll(filepath.Dir(public), 0o755)  //nolint:errcheck
	os.MkdirAll(filepath.Dir(service), 0o700) //nolint:errcheck
	if err := status.WritePublic(public, status.Public{State: status.State{Connected: true, Version: "v1"}}); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(status.PathFor(service), status.State{Version: "v2"}); err != nil {
		t.Fatal(err)
	}
	if st, err := readStatus("", public, service); err != nil || st.Version != "v1" {
		t.Fatalf("public: %+v %v", st, err)
	}
	if st, err := readStatus(service, public, service); err != nil || st.Version != "v2" {
		t.Fatalf("-config: %+v %v", st, err)
	}
	if st, err := readStatus("", filepath.Join(dir, "none.json"), service); err != nil || st.Version != "v2" {
		t.Fatalf("no public status: %+v %v", st, err)
	}
}
