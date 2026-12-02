package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

// The local state's failure matrix (docs/failure-matrix.md, "Local state").

func TestConfigurationStates(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "none", "config.json")
	if _, fresh, err := loadConfig(missing, ""); err != nil || !fresh {
		t.Errorf("missing: fresh %v %v", fresh, err)
	}
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte(`{"relay_url":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadConfig(corrupt, ""); err == nil || !strings.Contains(err.Error(), corrupt) {
		t.Errorf("corrupt: %v (the error names the file)", err)
	}
	// A folder where the file should be: unreadable, never "fresh".
	unreadable := filepath.Join(dir, "unreadable.json")
	if err := os.Mkdir(unreadable, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, fresh, err := loadConfig(unreadable, ""); err == nil || fresh {
		t.Errorf("unreadable: fresh %v %v", fresh, err)
	}
}

// A desired version from a newer relay (fields this bridge doesn't know) is
// still read.
func TestADesiredVersionWithNewerFieldsIsRead(t *testing.T) {
	o, err := offerFrom(json.RawMessage(`{"version":"v2.0.0","url":"u","sha256":"s","rollout_stage":3,"notes":"x"}`))
	if err != nil || o.Version != "v2.0.0" || o.URL != "u" {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := offerFrom(json.RawMessage(`"nonsense"`)); err == nil {
		t.Fatal("a malformed offer was read")
	}
}

// A configuration saved by a newer bridge (a field added since) is read by
// an older one, after an update's rollback, and the field is kept when the
// older one saves (here: Ask Chief renames the bridge).
func TestAConfigurationFromANewerBridgeIsRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"relay_url":"https://relay.example","bridge_token":"tok","connections":[],"added_in_v9":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := loadConfig(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := (&fileCredentials{path: path, cfg: cfg}).Named("Office server", ""); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"added_in_v9": true`) || !strings.Contains(string(b), "Office server") {
		t.Fatalf("%s", b)
	}
}

// A corrupt configuration says plainly that the settings can't be read and
// what to do, the decoder's words on a details line: the setup app and
// configure (which print it), and the service's log (serve's error).
func TestACorruptConfigurationSaysWhatToDo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"relay_url":`), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "The bridge's settings at " + path + " can't be read: restore them, or remove the bridge and set it up again.\nDetails: unexpected end of JSON input"
	if _, _, err := loadConfig(path, ""); err == nil || err.Error() != want {
		t.Fatalf("setup: %v", err)
	}
	if err := serve(context.Background(), path, quietLog(), "", nil, nil, 0); err == nil || err.Error() != want {
		t.Fatalf("service: %v", err)
	}
}

// The running service saves when Ask Chief renames the bridge or rotates its
// token; a database the setup saved in the meantime (before the service
// restarts) stays, and the setup saving again keeps the service's token.
func TestTheServiceNeverOverwritesTheSetupsChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "tok", Connections: []config.Connection{}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	running, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	creds := &fileCredentials{path: path, cfg: running}
	// The setup app adds a database.
	setup, _ := config.Load(path)
	setup.Connections = append(setup.Connections, config.Connection{Name: "BDELIA", Type: "mssql", Server: "s", Database: "BDELIA", Auth: "windows"})
	if err := setup.Save(path); err != nil {
		t.Fatal(err)
	}
	// Ask Chief renames the bridge.
	if err := creds.Named("Office server", "Delia"); err != nil {
		t.Fatal(err)
	}
	after, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Connections) != 1 || after.BridgeName != "Office server" {
		t.Fatal(errors.New("the setup's database was lost"))
	}
	// Ask Chief rotates the token; the setup then changes its database.
	if err := creds.Rotated("tok2"); err != nil {
		t.Fatal(err)
	}
	setup.Connections[0].Server = "s2"
	if err := setup.Save(path); err != nil {
		t.Fatal(err)
	}
	after, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.BridgeToken != "tok2" || after.BridgeName != "Office server" || len(after.Connections) != 1 || after.Connections[0].Server != "s2" {
		t.Fatalf("%+v", after)
	}
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// The lock file an elevated setup made is given back with the settings.
func TestGiveBackCoversTheLockFile(t *testing.T) {
	path := filepath.Join("home", "config.json")
	if got := setupFiles(path); len(got) != 3 || got[1] != config.LockPath(path) {
		t.Fatalf("%v", got)
	}
}

// A connection of a type or sign-in this version doesn't know (a newer
// bridge's, after a rollback) never stops the bridge: it is set aside, the
// others load.
func TestAConnectionFromANewerBridgeDoesNotStopTheBridge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"relay_url":"https://relay.example","bridge_token":"tok","connections":[
	  {"name":"A","type":"mssql","server":"s","database":"A","auth":"windows"},
	  {"name":"O","type":"oracle","server":"o","database":"ORCL","user":"u"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := loadConfig(path, "")
	if err != nil || len(cfg.Connections) != 1 || len(cfg.Skipped) != 1 {
		t.Fatalf("%v %v", cfg, err)
	}
}

// A rotation of a login two databases share, with the setup removing the
// rotated one between the server's change and the last save: the other
// already held the next password, and still gets the new one, so it always
// has the password the login has.
func TestASharedLoginRotationSurvivesARemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "tok", Connections: []config.Connection{
		{Name: "A", Type: "mssql", Server: "s", Database: "A", User: "askchief", CreatedLogin: true},
		{Name: "B", Type: "mssql", Server: "s", Database: "B", User: "askchief", CreatedLogin: true}}}
	for i := range cfg.Connections {
		cfg.Connections[i].SetPassword("old") //nolint:errcheck
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	service, _ := config.Load(path)
	conn := service.Connections[0]
	// Before the server's change: the next password, to both.
	conn.SetNextPassword("new") //nolint:errcheck
	if shared, err := saveRotation(service, path, conn); err != nil || len(shared) != 1 || shared[0] != "B" {
		t.Fatalf("%v %v", shared, err)
	}
	disk, _ := config.Load(path)
	if next, _ := disk.Connections[1].NextSecret(); next != "new" {
		t.Fatalf("B's next %q", next)
	}
	// The setup removes A while the server changes the password.
	setup, _ := config.Load(path)
	setup.Connections = setup.Connections[1:]
	if err := setup.Save(path); err != nil {
		t.Fatal(err)
	}
	// After it: the new password, to B though A is gone.
	conn.SetPassword("new")  //nolint:errcheck
	conn.SetNextPassword("") //nolint:errcheck
	conn.PasswordRotatedAt = time.Now().UTC()
	if shared, err := saveRotation(service, path, conn); err != nil || len(shared) != 1 {
		t.Fatalf("%v %v", shared, err)
	}
	disk, _ = config.Load(path)
	if len(disk.Connections) != 1 || disk.Connections[0].Name != "B" {
		t.Fatalf("%+v", disk.Connections)
	}
	pw, _ := disk.Connections[0].Secret()
	next, _ := disk.Connections[0].NextSecret()
	if pw != "new" || next != "" || disk.Connections[0].PasswordRotatedAt.IsZero() {
		t.Fatalf("B: %q next %q", pw, next)
	}
	// With none of them left, nothing is saved (and, before the server's
	// change, the login isn't rotated).
	setup, _ = config.Load(path)
	setup.Connections = nil
	if err := setup.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := saveRotation(service, path, conn); err == nil {
		t.Fatal("saved a rotation nothing uses")
	}
}

// A rotation left unsettled (the server's answer lost) is settled by the
// daily check, for every database sharing the login: the new password when
// the server has it, the old one kept when it doesn't; neither signing in
// leaves it pending.
func TestAnUnsettledRotationIsSettledForEveryDatabaseSharingTheLogin(t *testing.T) {
	for _, applied := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "config.json")
		cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "tok", Connections: []config.Connection{
			{Name: "A", Type: "mssql", Server: "s", Database: "A", User: "askchief", CreatedLogin: true},
			{Name: "B", Type: "mssql", Server: "s", Database: "B", User: "askchief", CreatedLogin: true}}}
		for i := range cfg.Connections {
			cfg.Connections[i].SetPassword("old")     //nolint:errcheck
			cfg.Connections[i].SetNextPassword("new") //nolint:errcheck
		}
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		service, _ := config.Load(path)
		conn := service.Connections[0]
		save := func(c config.Connection) ([]string, error) { return saveRotation(service, path, c) }
		// The server out of reach: still pending, nothing saved.
		pending, pw, _, err := settleRotation(&conn, func(*config.Connection) (bool, error) { return false, nil }, save)
		if !pending || err == nil || pw != "" {
			t.Fatalf("out of reach: %v %q %v", pending, pw, err)
		}
		// Then: whichever the server has.
		pending, pw, shared, err := settleRotation(&conn, func(c *config.Connection) (bool, error) {
			if applied {
				c.SetPassword("new") //nolint:errcheck
				c.PasswordRotatedAt = time.Now().UTC()
			}
			c.SetNextPassword("") //nolint:errcheck
			return true, nil
		}, save)
		if !pending || err != nil || len(shared) != 1 || shared[0] != "B" {
			t.Fatalf("applied %v: %v %v %v", applied, pending, shared, err)
		}
		want := "old"
		if applied {
			want = "new"
			if pw != "new" {
				t.Fatalf("the pools aren't told: %q", pw)
			}
		} else if pw != "" {
			t.Fatalf("no change, yet %q", pw)
		}
		disk, _ := config.Load(path)
		for _, c := range disk.Connections {
			got, _ := c.Secret()
			next, _ := c.NextSecret()
			if got != want || next != "" {
				t.Fatalf("applied %v: %s has %q next %q", applied, c.Name, got, next)
			}
		}
		// Settled: nothing pending any more.
		if pending, _, _, _ := settleRotation(&disk.Connections[1], nil, nil); pending {
			t.Fatal("still pending")
		}
	}
}
