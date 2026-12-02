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
func (f *fake) PrepareConfig() error { return f.step("prepare") }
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

// setUp leaves the setup's configuration where the service reads it, as
// the setup does.
func setUp(t *testing.T, f *fake) {
	t.Helper()
	os.MkdirAll(filepath.Dir(f.ConfigPath()), 0o700) //nolint:errcheck
	c := &config.Config{RelayURL: "https://relay.example", BridgeID: "br_1", BridgeToken: "tok",
		Connections: []config.Connection{{Name: "erp", Type: "mssql", Server: "db", Database: "ERP", User: "askchief", Password: "pw"}}}
	if err := c.Save(f.ConfigPath()); err != nil {
		t.Fatal(err)
	}
}

var quick = Options{Wait: 2 * time.Second, Poll: 10 * time.Millisecond}

func TestInstallRunsTheSetupsConfigurationAsAService(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true}
	setUp(t, f)
	o := quick
	o.Version = "v9.9.9"
	var out bytes.Buffer
	if err := Install(context.Background(), f, o, &out); err != nil {
		t.Fatal(err, out.String())
	}
	want := "binary account register secure app:v9.9.9 start"
	if got := strings.Join(f.steps, " "); got != want {
		t.Fatalf("steps %q, want %q", got, want)
	}
	if c, err := config.Load(f.ConfigPath()); err != nil || c.BridgeToken != "tok" || len(c.Connections) != 1 {
		t.Fatalf("service configuration %+v (%v)", c, err)
	}
}

func TestInstallNeedsAnAdministrator(t *testing.T) {
	f := &fake{dir: t.TempDir()}
	setUp(t, f)
	if err := Install(context.Background(), f, quick, &bytes.Buffer{}); err == nil {
		t.Fatal("installed without an administrator")
	}
	if len(f.steps) != 0 {
		t.Fatalf("steps taken: %v", f.steps)
	}
}

func TestARepairStopsTheServiceAndKeepsTheConfiguration(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true, installed: true, running: true}
	setUp(t, f)
	if err := Install(context.Background(), f, quick, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if f.steps[0] != "stop" {
		t.Fatalf("steps %v", f.steps)
	}
	if c, _ := config.Load(f.ConfigPath()); c.BridgeToken != "tok" {
		t.Fatal("the configuration changed")
	}
}

func TestNothingToInstallWithoutASetup(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true}
	if err := Install(context.Background(), f, quick, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "run the setup first") {
		t.Fatalf("installed with no configuration: %v", err)
	}
}

func TestAServiceThatDoesNotConnectIsReported(t *testing.T) {
	f := &fake{dir: t.TempDir(), elevated: true, failStart: errors.New("boom")}
	setUp(t, f)
	err := Install(context.Background(), f, quick, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error %v", err)
	}
	// Registered before it started: removable from Apps all the same.
	if !strings.Contains(strings.Join(f.steps, " "), "app:") {
		t.Fatalf("steps %v", f.steps)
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

// sudo keeps the ASKCHIEF_* variables set here, and asks for nothing more.
func TestSudoKeepsTheBridgesVariables(t *testing.T) {
	got := sudoArgs("/tmp/askchief-bridge", []string{"uninstall", "--database"},
		[]string{"HOME=/home/a", "ASKCHIEF_ADMIN_USER=sa", "ASKCHIEF_ADMIN_PASSWORD=pw=x", "PATH=/bin"})
	want := "--preserve-env=ASKCHIEF_ADMIN_USER,ASKCHIEF_ADMIN_PASSWORD -- /tmp/askchief-bridge uninstall --database"
	if strings.Join(got, " ") != want {
		t.Fatalf("sudo %v", got)
	}
	if got := sudoArgs("/x", []string{"configure"}, []string{"HOME=/h"}); strings.Join(got, " ") != "-- /x configure" {
		t.Fatalf("sudo %v", got)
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
