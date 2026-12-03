package main

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

func removalConfig(t *testing.T, applied time.Time) (string, *config.Config) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "tok", Connections: []config.Connection{{
		Name: "BDEMO", Type: "mssql", Server: "s", Database: "BDEMO", Auth: "windows",
		Selection: &config.Selection{AppliedAt: applied, Objects: []config.Grant{
			{Schema: "dbo", Name: "WO", Kind: "table", Read: true},
			{Schema: "dbo", Name: "HLP_WORK_001", Kind: "table", Read: true},
		}},
	}}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	running, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, running
}

// An object the login lost is taken out of the saved selection, and only it.
func TestALostObjectIsRemovedFromTheSavedSelection(t *testing.T) {
	applied := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	path, running := removalConfig(t, applied)
	from := running.Connections[0].Selection
	lost := []config.Grant{from.Objects[1]}
	if err := removeLost(running, path, "BDEMO", from, lost); err != nil {
		t.Fatal(err)
	}
	after, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sel := after.Connections[0].Selection
	if len(sel.Objects) != 1 || sel.Objects[0].Name != "WO" || !sel.AppliedAt.Equal(applied) || after.BridgeToken != "tok" {
		t.Fatalf("%+v", after)
	}
}

// The setup applied another selection after the check read its own: the
// check's findings are about the old one, so nothing is removed.
func TestNothingIsRemovedFromASelectionTheSetupChanged(t *testing.T) {
	path, running := removalConfig(t, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	from := running.Connections[0].Selection
	setup, _ := config.Load(path)
	setup.Connections[0].Selection.AppliedAt = from.AppliedAt.Add(time.Hour)
	if err := setup.Save(path); err != nil {
		t.Fatal(err)
	}
	err := removeLost(running, path, "BDEMO", from, []config.Grant{from.Objects[1]})
	if !errors.Is(err, errSelectionChanged) {
		t.Fatalf("err %v", err)
	}
	after, _ := config.Load(path)
	if len(after.Connections[0].Selection.Objects) != 2 {
		t.Fatal("the setup's selection was narrowed")
	}
	// A database the setup removed meanwhile: nothing to narrow either.
	setup.Connections = nil
	if err := setup.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := removeLost(running, path, "BDEMO", from, nil); !errors.Is(err, errSelectionChanged) {
		t.Fatalf("err %v", err)
	}
}
