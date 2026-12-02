package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/update"
)

// platform is a system with (or without) the bridge's service: only what
// these paths use is answered.
type platform struct {
	install.Platform
	installed, running, elevated bool
	dir                          string
	did                          []string
}

func (p *platform) Name() string       { return "Windows" }
func (p *platform) Installed() bool    { return p.installed }
func (p *platform) Running() bool      { return p.running }
func (p *platform) Elevated() bool     { return p.elevated }
func (p *platform) ConfigPath() string { return filepath.Join(p.dir, "config.json") }
func (p *platform) Stop() error        { p.did = append(p.did, "stop"); p.running = false; return nil }
func (p *platform) Start() error       { p.did = append(p.did, "start"); p.running = true; return nil }

// Configuring the installed service's settings ends with the service
// restarted, never with the bridge run in this window too.
func TestTheServicesSettingsRestartItAndNeverRunHere(t *testing.T) {
	p := &platform{installed: true, running: true, elevated: true, dir: t.TempDir()}
	if err := restartService(p); err != nil || strings.Join(p.did, ",") != "stop,start" {
		t.Fatalf("err %v did %v", err, p.did)
	}
	cfg := &config.Config{BridgeToken: "t", Connections: []config.Connection{{Name: "BDEMO"}}}
	if runsHere(true, "", true, cfg) || runsHere(false, "", true, cfg) {
		t.Fatal("runs in this window beside the installed service")
	}
	if !runsHere(false, "", false, cfg) {
		t.Fatal("a container's bridge should run here")
	}
	p.elevated = false
	if err := restartService(p); err == nil {
		t.Fatal("restarted without an administrator")
	}
}

// Running the bridge by hand on the configuration the service runs is
// refused while the service runs.
func TestARunBesideTheRunningServiceIsRefused(t *testing.T) {
	p := &platform{installed: true, running: true, dir: t.TempDir()}
	err := servedByService(p, p.ConfigPath(), update.RuntimeForeground)
	if err == nil || !strings.Contains(err.Error(), "already runs as a Windows service") || !strings.Contains(err.Error(), "askchief-bridge restart") {
		t.Fatalf("not refused: %v", err)
	}
	if servedByService(p, p.ConfigPath(), update.RuntimeWindowsService) != nil {
		t.Fatal("the service itself was refused")
	}
	if servedByService(p, filepath.Join(t.TempDir(), "config.json"), update.RuntimeForeground) != nil {
		t.Fatal("another configuration was refused")
	}
	p.running = false
	if servedByService(p, p.ConfigPath(), update.RuntimeForeground) != nil {
		t.Fatal("refused while the service is stopped")
	}
}
