//go:build windows

// Package it is the Windows installer's end-to-end test: install.ps1 with a
// real SQL Server (Express, in CI), a fake relay, the service running as its
// virtual account, a Windows-authentication connection and a SQL-login one
// (its password protected with DPAPI), a repeat install, then uninstall.ps1.
//
// It changes the machine (a service, C:\Program Files, C:\ProgramData, SQL
// Server logins and a database), so it runs only when ASKCHIEF_WINDOWS_IT=1,
// with ASKCHIEF_BRIDGE_EXE (the built bridge), ASKCHIEF_IT_SERVER (e.g.
// localhost\SQLEXPRESS) and ASKCHIEF_IT_SA_PASSWORD (for the SQL-login path).
package it

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	_ "github.com/microsoft/go-mssqldb"
	"golang.org/x/sys/windows/svc/mgr"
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
	ready chan struct{}
	resp  map[string]chan map[string]any
	once  sync.Once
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
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, req, nil)
		if err != nil {
			return
		}
		r.mu.Lock()
		r.conn = c
		r.mu.Unlock()
		r.once.Do(func() { close(r.ready) })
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

func (r *relay) call(t *testing.T, id string, params map[string]any) map[string]any {
	t.Helper()
	ch := make(chan map[string]any, 1)
	r.mu.Lock()
	r.resp[id] = ch
	c := r.conn
	r.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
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

func ps(t *testing.T, dir, script string, args ...string) string {
	t.Helper()
	cmd := exec.Command("powershell", append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(dir, script)}, args...)...)
	cmd.Dir = dir
	// Windows PowerShell, as an administrator runs it: not with a PowerShell
	// 7 module path inherited from CI's shell.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "PSMODULEPATH=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", script, args, err, out)
	}
	return string(out)
}

func TestInstallOnWindows(t *testing.T) {
	if os.Getenv("ASKCHIEF_WINDOWS_IT") != "1" {
		t.Skip("ASKCHIEF_WINDOWS_IT is not 1: this test installs a service")
	}
	exe := env(t, "ASKCHIEF_BRIDGE_EXE")
	server := env(t, "ASKCHIEF_IT_SERVER")
	env(t, "ASKCHIEF_IT_SA_PASSWORD") // read by install.ps1 for the SQL-login connection

	// The database, as the account running the test (Windows authentication).
	host, instance, _ := strings.Cut(server, `\`)
	admin := url.URL{Scheme: "sqlserver", Host: host, Path: "/" + instance, RawQuery: "database=master&encrypt=disable"}
	mdb, err := sql.Open("sqlserver", admin.String())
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

	// The fake relay and the download's folder.
	r := &relay{ready: make(chan struct{}), resp: map[string]chan map[string]any{}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(ln, r) //nolint:errcheck
	bundle := t.TempDir()
	relayURL := "http://" + ln.Addr().String()
	for _, f := range []string{"install.ps1", "uninstall.ps1"} {
		b, err := os.ReadFile(filepath.Join("..", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundle, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	objects := []map[string]any{{"key": "dbo.orders"}}
	conn := func(name, auth string) map[string]any {
		c := map[string]any{"name": name, "server": server, "database": database, "encrypt": "disable",
			"auth": auth, "mode": "create", "objects": objects}
		if auth == "sql" {
			c["admin_user"] = "sa"
			c["admin_password_env"] = "ASKCHIEF_IT_SA_PASSWORD"
		}
		return c
	}
	sel := filepath.Join(bundle, "selection.json")
	write(t, sel, map[string]any{"connections": []any{conn("win", "windows"), conn("sql", "sql")}})
	sum := sha256.Sum256(must(os.ReadFile(exe)))
	hash := hex.EncodeToString(sum[:])
	t.Cleanup(func() {
		exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(bundle, "uninstall.ps1"), "-RemoveData").Run() //nolint:errcheck
	})

	// Install.
	out := ps(t, bundle, "install.ps1", "-ExePath", exe, "-ExpectedSha256", hash,
		"-Code", "enr-it", "-Relay", relayURL, "-Selection", sel)
	t.Log(out)
	select {
	case <-r.ready:
	case <-time.After(60 * time.Second):
		t.Fatal("the service never connected to the relay")
	}

	// The service runs as its virtual account.
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.OpenService("askchief-bridge")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := s.Config()
	s.Close()
	m.Disconnect()
	if err != nil || sc.ServiceStartName != `NT SERVICE\askchief-bridge` || sc.StartType != mgr.StartAutomatic {
		t.Fatalf("service config %+v (%v)", sc, err)
	}

	// Both connections read the granted table, as the service.
	for i, name := range []string{"win", "sql"} {
		res := r.call(t, fmt.Sprint("q", i), map[string]any{"name": "query",
			"arguments": map[string]any{"connection": name, "sql": "SELECT ID FROM dbo.orders"}})
		if res["isError"] == true {
			t.Fatalf("%s: %v", name, res)
		}
		if n := res["structuredContent"].(map[string]any)["row_count"].(float64); n != 3 {
			t.Fatalf("%s: %v rows", name, n)
		}
		// … and nothing else.
		denied := r.call(t, fmt.Sprint("d", i), map[string]any{"name": "query",
			"arguments": map[string]any{"connection": name, "sql": "SELECT ID FROM dbo.payroll"}})
		if denied["isError"] != true {
			t.Fatalf("%s read payroll: %v", name, denied)
		}
	}

	// The SQL login's password is protected with DPAPI in the file.
	raw := string(must(os.ReadFile(`C:\ProgramData\AskChief\Bridge\config.json`)))
	if !strings.Contains(raw, "password_dpapi") || strings.Contains(raw, `"password":`) {
		t.Fatal("the SQL login's password is not DPAPI-protected in the configuration")
	}

	// A repeat install keeps the configuration and reconnects.
	out = ps(t, bundle, "install.ps1", "-ExePath", exe, "-ExpectedSha256", hash, "-SkipConfigure")
	if !strings.Contains(out, "Keeping the existing configuration") {
		t.Fatalf("repeat install:\n%s", out)
	}

	// Uninstall removes the service.
	ps(t, bundle, "uninstall.ps1", "-RemoveData")
	m, _ = mgr.Connect()
	defer m.Disconnect()
	if s, err := m.OpenService("askchief-bridge"); err == nil {
		s.Close()
		t.Fatal("the service is still installed")
	}
}

func write(t *testing.T, path string, v any) {
	t.Helper()
	b, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
