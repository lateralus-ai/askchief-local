package install

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/status"
)

// fake records the steps; the service "connects" when started.
type fake struct {
	dir       string
	elevated  bool
	installed bool
	running   bool
	failStart error
	steps     []string
	protected *config.Config
}

func (f *fake) Name() string       { return "Test" }
func (f *fake) Elevated() bool     { return f.elevated }
func (f *fake) BinaryPath() string { return filepath.Join(f.dir, "bin", "askchief-bridge") }
func (f *fake) ConfigPath() string { return filepath.Join(f.dir, "etc", "config.json") }
func (f *fake) Installed() bool    { return f.installed }
func (f *fake) Running() bool      { return f.running }
func (f *fake) step(s string) error {
	f.steps = append(f.steps, s)
	return nil
}
func (f *fake) PlaceBinary() (bool, error)          { return true, f.step("binary") }
func (f *fake) PrepareAccount() error               { return f.step("account") }
func (f *fake) RegisterService(time.Duration) error { f.installed = true; return f.step("register") }
func (f *fake) SecureData() error {
	os.MkdirAll(filepath.Dir(f.ConfigPath()), 0o700) //nolint:errcheck
	return f.step("secure")
}
func (f *fake) ProtectForService(c *config.Config) error { f.protected = c; return f.step("protect") }
func (f *fake) Start() error {
	if f.failStart != nil {
		return f.failStart
	}
	f.running = true
	status.Write(status.PathFor(f.ConfigPath()), status.State{Connected: true, At: time.Now().UTC()}) //nolint:errcheck
	return f.step("start")
}
func (f *fake) Stop() error                 { f.running = false; return f.step("stop") }
func (f *fake) RemoveService() error        { f.installed = false; return f.step("remove-service") }
func (f *fake) RemoveFiles(keep bool) error { return f.step("remove-files") }
func (f *fake) RemoveAccount() error        { return f.step("remove-account") }
func (f *fake) RegisterApp(v string) error  { return f.step("app:" + v) }

func setupFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "user", "config.json")
	os.MkdirAll(filepath.Dir(path), 0o700) //nolint:errcheck
	c := &config.Config{RelayURL: "https://relay.example", BridgeID: "br_1", BridgeToken: "tok",
		Connections: []config.Connection{{Name: "erp", Type: "mssql", Server: "db", Database: "ERP", User: "askchief", Password: "pw"}}}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	return path
}

var quick = Options{Wait: 2 * time.Second, Poll: 10 * time.Millisecond}

func TestInstallFromSetupMovesTheConfigurationIn(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true}
	setup := setupFile(t)
	o := quick
	o.FromSetup, o.Version = setup, "v9.9.9"
	var out bytes.Buffer
	if err := Install(context.Background(), f, o, &out); err != nil {
		t.Fatal(err, out.String())
	}
	want := "binary account register secure protect secure app:v9.9.9 start"
	if got := strings.Join(f.steps, " "); got != want {
		t.Fatalf("steps %q, want %q", got, want)
	}
	moved, err := config.Load(f.ConfigPath())
	if err != nil || moved.BridgeToken != "tok" || len(moved.Connections) != 1 {
		t.Fatalf("service configuration %+v (%v)", moved, err)
	}
	if _, err := os.Stat(setup); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the user's copy, with its credentials, was left behind")
	}
	r, err := ReadResult(setup)
	if err != nil || !r.OK {
		t.Fatalf("result %+v (%v)", r, err)
	}
}

func TestInstallNeedsAnAdministrator(t *testing.T) {
	f := &fake{dir: t.TempDir()}
	setup := setupFile(t)
	o := quick
	o.FromSetup = setup
	if err := Install(context.Background(), f, o, &bytes.Buffer{}); err == nil {
		t.Fatal("installed without an administrator")
	}
	if len(f.steps) != 0 {
		t.Fatalf("steps taken: %v", f.steps)
	}
	if _, err := os.Stat(setup); err != nil {
		t.Fatal("the setup's configuration was touched")
	}
	if r, err := ReadResult(setup); err != nil || r.OK || r.Error == "" {
		t.Fatalf("result %+v (%v)", r, err)
	}
}

func TestARepairStopsTheServiceAndKeepsTheConfiguration(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true, installed: true, running: true}
	os.MkdirAll(filepath.Dir(f.ConfigPath()), 0o700) //nolint:errcheck
	keep := &config.Config{RelayURL: "https://relay.example", BridgeToken: "kept", Connections: []config.Connection{}}
	if err := keep.Save(f.ConfigPath()); err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), f, quick, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if f.steps[0] != "stop" || f.protected != nil {
		t.Fatalf("steps %v, protected %v", f.steps, f.protected)
	}
	if c, _ := config.Load(f.ConfigPath()); c.BridgeToken != "kept" {
		t.Fatal("the configuration changed")
	}
}

func TestNothingToInstallWithoutASetup(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true}
	if err := Install(context.Background(), f, quick, &bytes.Buffer{}); err == nil {
		t.Fatal("installed with no configuration")
	}
}

func TestAServiceThatDoesNotConnectIsReported(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true, failStart: errors.New("boom")}
	o := quick
	o.FromSetup = setupFile(t)
	err := Install(context.Background(), f, o, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error %v", err)
	}
	if r, _ := ReadResult(o.FromSetup); r == nil || r.OK {
		t.Fatalf("result %+v", r)
	}
}

func TestUninstall(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true, installed: true, running: true}
	var out bytes.Buffer
	if err := Uninstall(f, false, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.steps, " "); got != "stop remove-service remove-files remove-account" {
		t.Fatalf("steps %q", got)
	}
	if err := Uninstall(&fake{dir: t.TempDir()}, false, &out); err == nil {
		t.Fatal("uninstalled without an administrator")
	}
}

func TestCopyBinary(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "bin", "dst")
	os.WriteFile(src, []byte("v1"), 0o755) //nolint:errcheck
	if changed, err := copyBinary(src, dst); err != nil || !changed {
		t.Fatalf("first copy %v %v", changed, err)
	}
	if changed, err := copyBinary(src, dst); err != nil || changed {
		t.Fatalf("same bytes copied again: %v %v", changed, err)
	}
	os.WriteFile(src, []byte("v2"), 0o755) //nolint:errcheck
	if changed, _ := copyBinary(src, dst); !changed {
		t.Fatal("a new version was not copied")
	}
	if b, _ := os.ReadFile(dst); string(b) != "v2" {
		t.Fatalf("dest holds %q", b)
	}
}
