package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

func TestSetupCodeCreatesTheConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Bridge", "config.json")
	var out bytes.Buffer
	cfg, err := setupConfig(path, "", "https://relay.example", strings.NewReader(" code-1 \n"), &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Setup code") {
		t.Fatalf("not asked: %q", out.String())
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EnrollmentToken != "code-1" || saved.EnrollmentToken != "code-1" || saved.RelayURL != "https://relay.example" {
		t.Fatalf("saved %+v", saved)
	}
}

func TestNoCodeNoConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := setupConfig(path, "", "", strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("configured without a code")
	}
}

func TestANewCodeReplacesTheCredential(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	old := &config.Config{RelayURL: config.DefaultRelayURL, BridgeID: "br_1", BridgeToken: "tok", Connections: []config.Connection{}}
	if err := old.Save(path); err != nil {
		t.Fatal(err)
	}
	same, err := setupConfig(path, "", "", strings.NewReader(""), &bytes.Buffer{})
	if err != nil || same.BridgeToken != "tok" {
		t.Fatalf("kept %+v (%v)", same, err)
	}
	cfg, err := setupConfig(path, "code-2", "", strings.NewReader(""), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EnrollmentToken != "code-2" || cfg.BridgeToken != "" || cfg.BridgeID != "" {
		t.Fatalf("credential %+v", cfg)
	}
}
