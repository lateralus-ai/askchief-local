package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/status"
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

// The name Ask Chief has now is kept in the settings (Home and the public
// status show it); unchanged, nothing is written.
func TestTheNameFromAskChiefIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "t", BridgeName: "GCP Test", OrgName: "Lateralus",
		Connections: []config.Connection{}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	f := &fileCredentials{path: path, cfg: cfg}
	if err := f.Named("Office server", ""); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.BridgeName != "Office server" || saved.OrgName != "Lateralus" {
		t.Fatalf("saved %q %q", saved.BridgeName, saved.OrgName)
	}
	if p := f.public(status.State{}); p.Bridge != "Office server" {
		t.Fatalf("public %q", p.Bridge)
	}
}

// The command-line uninstall revokes the bridge on Ask Chief first; Ask
// Chief unreachable, it says so and goes on.
func TestUninstallRevokesTheBridgeFirst(t *testing.T) {
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "tok"}
	var asked []string
	var out strings.Builder
	revokeBeforeUninstall(cfg, func(_ context.Context, relayURL, _, token string) error {
		asked = append(asked, relayURL+" "+token)
		return nil
	}, &out)
	if strings.Join(asked, ",") != "https://relay.example tok" || !strings.Contains(out.String(), "Ask Chief revoked the bridge.") {
		t.Fatalf("asked %v said %q", asked, out.String())
	}
	out.Reset()
	revokeBeforeUninstall(cfg, func(context.Context, string, string, string) error { return errors.New("no route to host") }, &out)
	if !strings.Contains(out.String(), "Couldn't reach Ask Chief") || !strings.Contains(out.String(), "no route to host") {
		t.Fatalf("said %q", out.String())
	}
	out.Reset()
	revokeBeforeUninstall(&config.Config{}, func(context.Context, string, string, string) error {
		t.Fatal("revoked a bridge that never enrolled")
		return nil
	}, &out)
}

// configure -remove NAME -sql-only on a server without a desktop: the SQL
// for a DBA, the database gone from the settings, the service restarted.
func TestRemovingADatabaseFromTheCommandLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	sel := &config.Selection{Objects: []config.Grant{{Schema: "dbo", Name: "PLWO", Kind: "table", Read: true}}}
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "t", Connections: []config.Connection{
		{Type: "mssql", Name: "BDEMO", Server: "OFFICE", Database: "BDEMO", User: "askchief", CreatedLogin: true, Selection: sel},
		{Type: "mssql", Name: "DANAOS", Server: "DB-02", Database: "DANAOS", User: "reader", Selection: sel},
	}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	s := &configure.Session{Path: path, Cfg: cfg}
	restarted := 0
	var out strings.Builder
	err := removeDatabaseCmd(context.Background(), s, "BDEMO", true, func(string) (string, string) {
		t.Fatal("signed in for the SQL only")
		return "", ""
	}, func() error { restarted++; return nil }, &out)
	if err != nil {
		t.Fatal(err)
	}
	said := out.String()
	for _, want := range []string{"REVOKE SELECT ON OBJECT::[dbo].[PLWO] FROM [askchief];", "DROP USER [askchief]", "DROP LOGIN [askchief]",
		"Ask Chief no longer reads BDEMO.", "The service was restarted."} {
		if !strings.Contains(said, want) {
			t.Fatalf("lacks %q:\n%s", want, said)
		}
	}
	saved, _ := config.Load(path)
	if len(saved.Connections) != 1 || saved.Connections[0].Name != "DANAOS" || restarted != 1 {
		t.Fatalf("saved %+v restarted %d", saved.Connections, restarted)
	}
	if err := removeDatabaseCmd(context.Background(), s, "NOPE", true, nil, nil, &out); err == nil {
		t.Fatal("removed a database that isn't there")
	}
}
