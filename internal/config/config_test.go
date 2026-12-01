package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const valid = `{
  "relay_url": "https://relay.example.com",
  "enrollment_token": "enr",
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
	c.EnrollmentToken = ""
	c.BridgeID, c.BridgeToken = "b1", "tok"
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	back, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if back.BridgeToken != "tok" || back.EnrollmentToken != "" || back.Connections[0].Password != "pw" {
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
		"no credential":  strings.Replace(valid, `"enrollment_token": "enr",`, "", 1),
		"bad type":       strings.Replace(valid, `"mssql"`, `"oracle"`, 1),
		"bad name":       strings.Replace(valid, `"erp"`, `"e r p"`, 1),
		"no server":      strings.Replace(valid, `"server": "db",`, "", 1),
		"unknown field":  strings.Replace(valid, `"enrollment_token"`, `"extra": 1, "enrollment_token"`, 1),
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
