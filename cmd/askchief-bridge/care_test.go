package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/update"
)

func TestOnlyTheInstalledServiceUpdatesItself(t *testing.T) {
	dir := t.TempDir()
	installed := filepath.Join(dir, "askchief-bridge")
	other := filepath.Join(dir, "elsewhere")
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	none := func(string) bool { return false }
	docker := func(p string) bool { return p == "/.dockerenv" }

	if got := runtimeKind(true, env(nil), none, installed, installed); got != update.RuntimeWindowsService {
		t.Errorf("the service: %s", got)
	}
	if got := runtimeKind(true, env(nil), none, other, installed); got != update.RuntimeForeground {
		t.Errorf("a service running another copy: %s", got)
	}
	systemd := env(map[string]string{"INVOCATION_ID": "x"})
	want := update.RuntimeForeground
	if runtime.GOOS == "linux" {
		want = update.RuntimeSystemd
	}
	if got := runtimeKind(false, systemd, none, installed, installed); got != want {
		t.Errorf("the systemd unit: %s", got)
	}
	if got := runtimeKind(false, systemd, none, other, installed); got != update.RuntimeForeground {
		t.Errorf("a unit of the customer's own: %s", got)
	}
	if got := runtimeKind(false, env(nil), docker, other, installed); got != update.RuntimeDocker {
		t.Errorf("a container: %s", got)
	}
	if got := runtimeKind(false, env(map[string]string{"ASKCHIEF_BRIDGE_RUNTIME": "docker"}), none, other, installed); got != update.RuntimeDocker {
		t.Errorf("the image's own variable: %s", got)
	}
	if got := runtimeKind(false, env(nil), none, installed, installed); got != update.RuntimeForeground {
		t.Errorf("a window: %s", got)
	}
}

// One check says "a container": the runtime it reports, and the setup's
// "Run the bridge" screen, which offers no service there.
func TestOneContainerCheck(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	none := func(string) bool { return false }
	docker := func(p string) bool { return p == "/.dockerenv" }
	if !inContainer(env(nil), docker) || !inContainer(env(map[string]string{"ASKCHIEF_BRIDGE_RUNTIME": "docker"}), none) {
		t.Error("a container not seen")
	}
	if inContainer(env(nil), none) || inContainer(env(map[string]string{"ASKCHIEF_BRIDGE_RUNTIME": "systemd"}), none) {
		t.Error("a container seen where there is none")
	}
	path := serviceConfigPath()
	if service, install := serviceChoice(context.Background(), path, false, true); service != "" || install != nil {
		t.Errorf("a container offers %q", service)
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		if service, install := serviceChoice(context.Background(), path, false, false); service == "" || install == nil {
			t.Error("no service offered outside a container")
		}
	}
	// Installed already, or another configuration: nothing to install.
	if service, _ := serviceChoice(context.Background(), path, true, false); service != "" {
		t.Error("offered again once installed")
	}
	if service, _ := serviceChoice(context.Background(), filepath.Join(t.TempDir(), "config.json"), false, false); service != "" {
		t.Error("offered on another configuration")
	}
}

func TestTheDiagnosticsReportIsRedactedAndFits(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "bridge.log")
	var b strings.Builder
	for i := 0; i < 50000; i++ {
		b.WriteString("level=INFO msg=query took=12ms id=")
		b.WriteString(strings.Repeat("x", i%37))
		b.WriteString(" bridge-token-abc\n")
	}
	os.WriteFile(log, []byte(b.String()), 0o600)
	report, err := diagnosticsReport(diagnosticsRequest{RequestID: "d1", MaxBytes: 64 << 10}, log, "header", []string{"bridge-token-abc"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(report["content_gzip_b64"].(string))
	if len(raw) > 64<<10 {
		t.Fatalf("%d bytes over the size asked for", len(raw))
	}
	r, _ := gzip.NewReader(bytes.NewReader(raw))
	text, _ := io.ReadAll(r)
	if strings.Contains(string(text), "bridge-token-abc") || !strings.HasPrefix(string(text), "header\n") {
		t.Fatal("not redacted, or no header")
	}
	if report["request_id"] != "d1" || report["truncated"] != true {
		t.Fatalf("report %v", report)
	}
	if _, err := diagnosticsReport(diagnosticsRequest{}, log, "", nil); err == nil {
		t.Fatal("a request without an id was answered")
	}
}

func TestTimezoneFallsBackToTheOffset(t *testing.T) {
	t.Setenv("TZ", "")
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.FixedZone("", -(3*3600+30*60)))
	got := timezone(now)
	if runtime.GOOS == "windows" && got != "UTC-03:30" {
		t.Fatalf("got %q", got)
	}
	if got == "" {
		t.Fatal("no time zone")
	}
	t.Setenv("TZ", "Europe/Athens")
	if got := timezone(now); got != "Europe/Athens" {
		t.Fatalf("TZ: %q", got)
	}
}

func TestTheServiceCopyNeverRunsAsAnAdministrator(t *testing.T) {
	self, _ := os.Executable()
	if !serviceCopyElevated(true, self) {
		t.Fatal("an administrator's run of the installed binary was allowed")
	}
	if serviceCopyElevated(false, self) || serviceCopyElevated(true, filepath.Join(t.TempDir(), "other")) || serviceCopyElevated(true, "") {
		t.Fatal("refused a run that is not an administrator's of the installed binary")
	}
}
