package main

import (
	"path/filepath"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

func TestAFreshInstallStartsAnUnsavedConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Bridge", "config.json")
	cfg, fresh, err := loadConfig(path, "https://relay.example")
	if err != nil {
		t.Fatal(err)
	}
	if !fresh || cfg.RelayURL != "https://relay.example" || cfg.BridgeToken != "" {
		t.Fatalf("fresh=%v cfg=%+v", fresh, cfg)
	}
	if _, err := config.Load(path); err == nil {
		t.Fatal("saved before enrolling")
	}
}

func TestAnExistingConfigurationIsLoaded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	old := &config.Config{RelayURL: config.DefaultRelayURL, BridgeID: "br_1", BridgeToken: "tok", Connections: []config.Connection{}}
	if err := old.Save(path); err != nil {
		t.Fatal(err)
	}
	cfg, fresh, err := loadConfig(path, "")
	if err != nil || fresh || cfg.BridgeToken != "tok" {
		t.Fatalf("fresh=%v cfg=%+v (%v)", fresh, cfg, err)
	}
}
