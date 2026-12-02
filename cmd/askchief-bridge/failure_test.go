package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// GAP: the configuration is read strictly (unknown fields refused), so a
// configuration saved by a newer bridge (a field added since) stops an older
// one: after an update's rollback, the rolled-back bridge can't start.
func TestAConfigurationFromANewerBridgeIsRead(t *testing.T) {
	t.Skip("GAP: config.Load refuses unknown fields; a rollback after a newer version saved a new field leaves the bridge unable to start (docs/failure-matrix.md)")
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"relay_url":"https://relay.example","bridge_token":"tok","connections":[],"added_in_v9":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadConfig(path, ""); err != nil {
		t.Fatal(err)
	}
}

// GAP: a corrupt configuration ends the setup with the JSON decoder's words;
// it should say plainly that the settings can't be read and what to do.
func TestACorruptConfigurationSaysWhatToDo(t *testing.T) {
	t.Skip("GAP: a corrupt config.json ends configure with the decoder's error, not a plain sentence and a way on (docs/failure-matrix.md)")
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"relay_url":`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := loadConfig(path, "")
	if err == nil || !strings.Contains(err.Error(), "can't be read") {
		t.Fatalf("%v", err)
	}
}

// GAP: the running service saves its own copy of the settings when Ask Chief
// renames the bridge or rotates its token; a database the setup saved in the
// meantime (before the service restarts) is lost.
func TestTheServiceNeverOverwritesTheSetupsChanges(t *testing.T) {
	t.Skip("GAP: fileCredentials.Named/Rotated save the service's in-memory settings over the file; a database the setup app saved meanwhile is dropped (docs/failure-matrix.md)")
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
}
