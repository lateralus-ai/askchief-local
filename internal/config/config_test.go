package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const valid = `{
  "relay_url": "https://relay.example.com",
  "bridge_token": "enr",
  "connections": [{"name": "erp", "type": "mssql", "server": "db", "database": "ERP", "user": "askchief", "password": "pw"}]
}`

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadAndSave(t *testing.T) {
	p := write(t, valid)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	c.BridgeID, c.BridgeToken = "b1", "tok"
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	back, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if back.BridgeToken != "tok" || back.Connections[0].Password != "pw" {
		t.Fatalf("round trip: %+v", back)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v, want 0600", st.Mode().Perm())
		}
	}
}

func TestDefaultRelay(t *testing.T) {
	c, err := Load(write(t, strings.Replace(valid, `"relay_url": "https://relay.example.com",`, "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if c.RelayURL != DefaultRelayURL {
		t.Fatalf("relay %q", c.RelayURL)
	}
}

func TestInvalid(t *testing.T) {
	for name, body := range map[string]string{
		"http relay":     strings.Replace(valid, "https://relay.example.com", "http://relay.example.com", 1),
		"no credential":  strings.Replace(valid, `"bridge_token": "enr",`, "", 1),
		"bad name":       strings.Replace(valid, `"erp"`, `"e r p"`, 1),
		"no server":      strings.Replace(valid, `"server": "db",`, "", 1),
		"duplicate name": strings.Replace(valid, `}]`, `}, {"name": "erp", "type": "mssql", "server": "d", "database": "D", "user": "u"}]`, 1),
	} {
		if _, err := Load(write(t, body)); err == nil {
			t.Errorf("%s: loaded, want an error", name)
		}
	}
}

func TestWindowsAuthNeedsNoUser(t *testing.T) {
	c := Config{RelayURL: "https://r", BridgeToken: "t", Connections: []Connection{{Name: "erp", Type: "mssql", Server: "s", Database: "d", Auth: "windows"}}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Connections[0].Auth = "kerberos"
	if err := c.Validate(); err == nil {
		t.Error("unknown auth accepted")
	}
	c.Connections[0].Auth = "sql"
	if err := c.Validate(); err == nil {
		t.Error("sql auth needs a user")
	}
}

func TestPasswordRoundTrip(t *testing.T) {
	var c Connection
	if err := c.SetPassword("s3cret"); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Secret(); got != "s3cret" {
		t.Errorf("Secret: %q", got)
	}
	if err := c.SetNextPassword(""); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.NextSecret(); got != "" {
		t.Errorf("NextSecret: %q", got)
	}
}

func TestASharedLoginRotatesForEveryDatabaseUsingIt(t *testing.T) {
	mk := func(name, server, user string, created bool) Connection {
		return Connection{Name: name, Type: "mssql", Server: server, Database: name, Auth: "sql", User: user, CreatedLogin: created}
	}
	cfg := &Config{Connections: []Connection{
		mk("BDEMO", `localhost\SQLEXPRESS`, "askchief", true),
		mk("DANAOS", `LOCALHOST\sqlexpress`, "askchief", true),
		mk("OTHER", "DB-02", "askchief", true),                   // another server
		mk("DBAMADE", `localhost\SQLEXPRESS`, "askchief", false), // a DBA's login
	}}
	if !cfg.Connections[0].SharesLogin(cfg.Connections[1]) || cfg.Connections[0].SharesLogin(cfg.Connections[2]) ||
		cfg.Connections[0].SharesLogin(cfg.Connections[3]) || cfg.Connections[0].SharesLogin(cfg.Connections[0]) {
		t.Fatal("SharesLogin")
	}
	for i := range cfg.Connections {
		if err := cfg.Connections[i].SetPassword("old"); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.Connections[0].SetPassword("new"); err != nil {
		t.Fatal(err)
	}
	cfg.Connections[0].PasswordRotatedAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	got, err := cfg.ShareRotation(0)
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("shared %v %v", got, err)
	}
	if pw, _ := cfg.Connections[1].Secret(); pw != "new" || !cfg.Connections[1].PasswordRotatedAt.Equal(cfg.Connections[0].PasswordRotatedAt) {
		t.Fatalf("DANAOS %q", pw)
	}
	for _, i := range []int{2, 3} {
		if pw, _ := cfg.Connections[i].Secret(); pw != "old" {
			t.Fatalf("%s changed", cfg.Connections[i].Name)
		}
	}
}

func TestTimingsDefaultAndOverride(t *testing.T) {
	var none *Config
	c := &Config{}
	for _, cfg := range []*Config{none, c} {
		if cfg.Heartbeat() != 30*time.Second || cfg.UpdateProbation() != 5*time.Minute ||
			cfg.UpdateStable() != time.Minute || cfg.UpdateCheck() != 30*time.Second || cfg.ServiceRestart() != 0 {
			t.Fatal("defaults")
		}
	}
	c.Timings = &Timings{HeartbeatSeconds: 2, UpdateProbationSeconds: 20, UpdateStableSeconds: 3, UpdateCheckSeconds: 1, ServiceRestartSeconds: 2}
	if c.Heartbeat() != 2*time.Second || c.UpdateProbation() != 20*time.Second ||
		c.UpdateStable() != 3*time.Second || c.UpdateCheck() != time.Second || c.ServiceRestart() != 2*time.Second {
		t.Fatal("overrides")
	}
}

// The same server written two ways shares its login: with its port in the
// name or apart, as ".", or with its default instance named.
func TestSharesLoginAcrossServerForms(t *testing.T) {
	mk := func(name, server string, port int) Connection {
		return Connection{Name: name, Type: "mssql", Server: server, Port: port, Database: name, Auth: "sql", User: "askchief", CreatedLogin: true}
	}
	a := mk("BDEMO", `localhost\SQLEXPRESS`, 60002)
	for _, b := range []Connection{mk("B1", `localhost:60002\SQLEXPRESS`, 0), mk("B2", `.\SQLEXPRESS`, 60002), mk("B3", `127.0.0.1\SQLEXPRESS,60002`, 0)} {
		if !a.SharesLogin(b) {
			t.Errorf("%s at %s,%d: not shared", b.Name, b.Server, b.Port)
		}
	}
	if a.SharesLogin(mk("B4", `localhost\SQLEXPRESS`, 60003)) {
		t.Error("another port shared")
	}
	if !mk("C", "localhost", 0).SharesLogin(mk("D", `(local)\MSSQLSERVER`, 1433)) {
		t.Error("default instance not shared")
	}
}
