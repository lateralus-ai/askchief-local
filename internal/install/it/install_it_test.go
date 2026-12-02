//go:build windows || linux

// Package it is the end-to-end test of the self-installing bridge, run in CI
// on Windows (SQL Server Express) and Linux (SQL Server in a container,
// systemd): the setup with a setup code against a fake relay (as an
// administrator, on the service's configuration), `install` (starting the
// service; on Windows its Apps entry, run from the copy under Program
// Files), queries through the service, a repair, `uninstall --database`.
//
// It changes the machine (a service, its files and account, SQL Server
// logins, a database), so it runs only with ASKCHIEF_INSTALL_IT=1 and:
// ASKCHIEF_BRIDGE_EXE (the built bridge), ASKCHIEF_IT_SERVER (e.g.
// localhost\SQLEXPRESS or localhost), ASKCHIEF_IT_SA_PASSWORD. On Windows
// it runs in an administrator's terminal; on Linux the setup, install and
// uninstall run under sudo.
package it

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	_ "github.com/microsoft/go-mssqldb"
)

const database = "AskChiefIT"

func env(t *testing.T, k string) string {
	t.Helper()
	v := os.Getenv(k)
	if v == "" {
		t.Skipf("%s not set", k)
	}
	return v
}

// relay is a fake relay: it enrolls the bridge, keeps its tunnel, and sends
// it MCP requests.
type relay struct {
	mu    sync.Mutex
	conn  *websocket.Conn
	conns chan struct{}
	resp  map[string]chan map[string]any
}

func (r *relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	switch req.URL.Path {
	case "/bridges/enroll":
		json.NewEncoder(w).Encode(map[string]string{"bridge_id": "br_it", "token": "tok-it"}) //nolint:errcheck
	case "/bridges/connect":
		if req.Header.Get("Authorization") != "Bearer tok-it" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		c, err := (&websocket.Upgrader{}).Upgrade(w, req, nil)
		if err != nil {
			return
		}
		r.mu.Lock()
		r.conn = c
		r.mu.Unlock()
		select {
		case r.conns <- struct{}{}:
		default:
		}
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			var m map[string]any
			json.Unmarshal(msg, &m) //nolint:errcheck
			if id, ok := m["id"].(string); ok {
				r.mu.Lock()
				ch := r.resp[id]
				r.mu.Unlock()
				if ch != nil {
					ch <- m
				}
			}
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (r *relay) query(t *testing.T, id, connection, q string) map[string]any {
	t.Helper()
	ch := make(chan map[string]any, 1)
	r.mu.Lock()
	r.resp[id] = ch
	c := r.conn
	r.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": "query", "arguments": map[string]any{"connection": connection, "sql": q}}})
	if err := c.WriteMessage(websocket.TextMessage, b); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-ch:
		return m["result"].(map[string]any)
	case <-time.After(60 * time.Second):
		t.Fatalf("no answer to %s", id)
	}
	return nil
}

// bridge runs the bridge (under sudo on Linux when admin), without the
// PowerShell 7 module path CI's shell may carry.
func bridge(t *testing.T, exe string, admin bool, args ...string) string {
	t.Helper()
	name, argv := exe, args
	if admin && runtime.GOOS == "linux" {
		name, argv = "sudo", append([]string{"--preserve-env=ASKCHIEF_ADMIN_USER,ASKCHIEF_ADMIN_PASSWORD,ASKCHIEF_IT_SA_PASSWORD", exe}, args...)
	}
	cmd := exec.Command(name, argv...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "PSMODULEPATH=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("askchief-bridge %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestInstallAsAService(t *testing.T) {
	if os.Getenv("ASKCHIEF_INSTALL_IT") != "1" {
		t.Skip("ASKCHIEF_INSTALL_IT is not 1: this test installs a service")
	}
	exe := env(t, "ASKCHIEF_BRIDGE_EXE")
	server := env(t, "ASKCHIEF_IT_SERVER")
	sa := env(t, "ASKCHIEF_IT_SA_PASSWORD")

	// The database, as the SQL Server administrator.
	host, instance, _ := strings.Cut(server, `\`)
	u := url.URL{Scheme: "sqlserver", User: url.UserPassword("sa", sa), Host: host, RawQuery: "database=master&encrypt=disable"}
	if instance != "" {
		u.Path = "/" + instance
	}
	mdb, err := sql.Open("sqlserver", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer mdb.Close()
	for _, q := range []string{
		"IF DB_ID('" + database + "') IS NOT NULL BEGIN ALTER DATABASE [" + database + "] SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE [" + database + "] END",
		"CREATE DATABASE [" + database + "]",
		"USE [" + database + "]; CREATE TABLE dbo.orders (ID int); INSERT dbo.orders VALUES (1),(2),(3); CREATE TABLE dbo.payroll (ID int, IBAN nvarchar(40))",
	} {
		if _, err := mdb.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	r := &relay{conns: make(chan struct{}, 4), resp: map[string]chan map[string]any{}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(ln, r) //nolint:errcheck
	relayURL := "http://" + ln.Addr().String()

	// The setup, as an administrator: a SQL-login connection (and on
	// Windows a Windows-authentication one, granted to the service's
	// account).
	work := t.TempDir()
	conns := []any{map[string]any{"name": "sql", "server": server, "database": database, "encrypt": "disable",
		"auth": "sql", "mode": "create", "admin_user": "sa", "admin_password_env": "ASKCHIEF_IT_SA_PASSWORD",
		"objects": []map[string]any{{"key": "dbo.orders"}}}}
	names := []string{"sql"}
	t.Cleanup(func() {
		exec.Command("sudo", exe, "uninstall").Run() //nolint:errcheck // Linux leftovers
		exec.Command(exe, "uninstall").Run()         //nolint:errcheck // Windows leftovers
	})
	if runtime.GOOS == "windows" {
		// The Windows login is created from the service's account, which
		// exists once the service is registered: a first install registers
		// it with the SQL connection alone, then the setup adds this one.
		conns = append(conns, map[string]any{"name": "win", "server": server, "database": database, "encrypt": "disable",
			"auth": "windows", "mode": "create", "objects": []map[string]any{{"key": "dbo.orders"}}})
		names = append(names, "win")
	}
	first := filepath.Join(work, "selection-sql.json")
	write(t, first, map[string]any{"connections": conns[:1]})
	bridge(t, exe, true, "configure", "-code", "enr-it", "-relay", relayURL, "-selection", first)
	out := bridge(t, exe, true, "install")
	t.Log(out)
	if runtime.GOOS == "windows" {
		appsEntryRunsTheUninstaller(t)
	}
	select {
	case <-r.conns:
	case <-time.After(60 * time.Second):
		t.Fatal("the service never connected")
	}

	if runtime.GOOS == "windows" {
		// Add the Windows-authentication connection to the installed
		// configuration (an administrator), then repair: the service
		// restarts with it.
		second := filepath.Join(work, "selection-win.json")
		write(t, second, map[string]any{"connections": conns[1:]})
		bridge(t, exe, true, "configure", "-selection", second)
		bridge(t, exe, true, "install")
		select {
		case <-r.conns:
		case <-time.After(60 * time.Second):
			t.Fatal("the service did not reconnect after the repair")
		}
	}

	// Each connection reads the granted table, as the service, and nothing
	// else.
	for i, name := range names {
		res := r.query(t, fmt.Sprint("q", i), name, "SELECT ID FROM dbo.orders")
		if res["isError"] == true {
			t.Fatalf("%s: %v", name, res)
		}
		if n := res["structuredContent"].(map[string]any)["row_count"].(float64); n != 3 {
			t.Fatalf("%s: %v rows", name, n)
		}
		if denied := r.query(t, fmt.Sprint("d", i), name, "SELECT ID FROM dbo.payroll"); denied["isError"] != true {
			t.Fatalf("%s read payroll: %v", name, denied)
		}
	}
	if st := bridge(t, exe, true, "status"); !strings.Contains(st, "connected") {
		t.Fatalf("status: %s", st)
	}

	// Uninstall, dropping the logins the setup created.
	os.Setenv("ASKCHIEF_ADMIN_USER", "sa")
	os.Setenv("ASKCHIEF_ADMIN_PASSWORD", sa)
	out = bridge(t, exe, true, "uninstall", "--database")
	t.Log(out)
	var logins int
	if err := mdb.QueryRow("SELECT COUNT(*) FROM sys.server_principals WHERE name IN ('askchief', 'NT SERVICE\\askchief-bridge')").Scan(&logins); err != nil {
		t.Fatal(err)
	}
	if logins != 0 {
		t.Fatalf("%d logins left after uninstall --database", logins)
	}
	time.Sleep(6 * time.Second) // Windows deletes the program's folder once the uninstaller exits
	for _, p := range leftovers() {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s is still there after uninstall", p)
		}
	}
}

// appsEntryRunsTheUninstaller: the Apps entry runs the copy under Program
// Files (only administrators may change it), never the service's own.
func appsEntryRunsTheUninstaller(t *testing.T) {
	t.Helper()
	uninstaller := filepath.Join(os.Getenv("ProgramFiles"), "AskChief", "Bridge", "askchief-bridge.exe")
	out, err := exec.Command("reg", "query", `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\AskChiefBridge`, "/v", "UninstallString").CombinedOutput()
	if err != nil || !strings.Contains(string(out), `"`+uninstaller+`" uninstall --interactive`) {
		t.Fatalf("the Apps entry: %v\n%s", err, out)
	}
	if _, err := os.Stat(uninstaller); err != nil {
		t.Fatalf("the uninstaller: %v", err)
	}
}

func leftovers() []string {
	if runtime.GOOS == "windows" {
		return []string{filepath.Join(os.Getenv("ProgramFiles"), "AskChief", "Bridge"), filepath.Join(os.Getenv("ProgramData"), "AskChief", "Bridge")}
	}
	return []string{"/usr/local/bin/askchief-bridge", "/var/lib/askchief-bridge", "/etc/askchief-bridge", "/etc/systemd/system/askchief-bridge.service"}
}

func write(t *testing.T, path string, v any) {
	t.Helper()
	b, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
