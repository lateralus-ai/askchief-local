//go:build windows || linux

package it

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The end-to-end test of automatic updates, as an installed service, run by
// hand (docs/integration-tests.md; ASKCHIEF_UPDATE_IT=1; it changes the machine as the install test
// does): with a release key made here, three bridge versions are built and
// two published on a local release server. v1 is installed; offered v2 it
// downloads, verifies, swaps itself and comes back healthy; Ask Chief's
// restart and diagnostics reach it; offered v3, which crashes at every start,
// it rolls back to v2 and refuses v3.

const updateModule = "github.com/lateralus-ai/askchief-local"

// careRelay is a fake relay that keeps the bridge's heartbeats and lets the
// test send it notifications.
type careRelay struct {
	mu      sync.Mutex
	conn    *websocket.Conn
	conns   int
	beats   chan map[string]any
	reports chan map[string]any
}

func (r *careRelay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	switch req.URL.Path {
	case "/bridges/enroll":
		json.NewEncoder(w).Encode(map[string]string{"bridge_id": "br_up", "token": "tok-up"}) //nolint:errcheck
	case "/bridges/connect":
		if req.Header.Get("Authorization") != "Bearer tok-up" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		c, err := (&websocket.Upgrader{}).Upgrade(w, req, nil)
		if err != nil {
			return
		}
		r.mu.Lock()
		r.conn = c
		r.conns++
		r.mu.Unlock()
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			var m map[string]any
			json.Unmarshal(msg, &m) //nolint:errcheck
			switch m["method"] {
			case "bridge/heartbeat":
				select {
				case r.beats <- m["params"].(map[string]any):
				default: // the test reads only the beats it waits for
				}
			case "bridge/diagnostics_report":
				r.reports <- m["params"].(map[string]any)
			}
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (r *careRelay) notify(t *testing.T, method string, params any) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err := r.conn.WriteMessage(websocket.TextMessage, b); err != nil {
		t.Fatal(err)
	}
}

func (r *careRelay) connections() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conns
}

// await reads heartbeats until one satisfies ok.
func (r *careRelay) await(t *testing.T, what string, within time.Duration, ok func(hb map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.After(within)
	var last map[string]any
	for {
		select {
		case hb := <-r.beats:
			last = hb
			if ok(hb) {
				return hb
			}
		case <-deadline:
			t.Fatalf("%s: not within %s; last heartbeat %v", what, within, last)
		}
	}
}

func updateOf(hb map[string]any) map[string]any {
	u, _ := hb["update"].(map[string]any)
	return u
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(strings.TrimSpace(string(out)))
}

// build builds the bridge at version, trusting key and the release server;
// broken builds one that panics once it has started (after the updater's
// probation check), as a bad release would.
func build(t *testing.T, root, out, version, key, prefix string, broken bool) {
	t.Helper()
	ldflags := fmt.Sprintf("-X main.version=%s -X %s/internal/update.releasePublicKey=%s -X %s/internal/update.releasePrefix=%s",
		version, updateModule, key, updateModule, prefix)
	args := []string{"build", "-trimpath", "-ldflags", ldflags, "-o", out}
	if broken {
		main := filepath.Join(root, "cmd", "askchief-bridge", "main.go")
		src, err := os.ReadFile(main)
		if err != nil {
			t.Fatal(err)
		}
		sig := "func serve(ctx context.Context,"
		i := bytes.Index(src, []byte(sig))
		if i < 0 {
			t.Fatal("serve not found in main.go")
		}
		j := i + bytes.IndexByte(src[i:], '\n') + 1
		patched := append(append(append([]byte{}, src[:j]...), []byte("\tpanic(\"broken on purpose: the update test's bad release\")\n")...), src[j:]...)
		dir := t.TempDir()
		pf := filepath.Join(dir, "main.go")
		os.WriteFile(pf, patched, 0o644) //nolint:errcheck
		overlay, _ := json.Marshal(map[string]any{"Replace": map[string]string{main: pf}})
		of := filepath.Join(dir, "overlay.json")
		os.WriteFile(of, overlay, 0o644) //nolint:errcheck
		args = append(args, "-overlay", of)
	}
	args = append(args, "./cmd/askchief-bridge")
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", version, err, out)
	}
}

// publish puts a release on the server: the binary, SHA256SUMS and its
// signature. It returns the offer the relay sends.
func publish(t *testing.T, dir, prefix, version, binary string, priv ed25519.PrivateKey) map[string]any {
	t.Helper()
	name := "askchief-bridge-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	rel := filepath.Join(dir, version)
	os.MkdirAll(rel, 0o755) //nolint:errcheck
	b, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(rel, name), b, 0o644) //nolint:errcheck
	sum := sha256.Sum256(b)
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	os.WriteFile(filepath.Join(rel, "SHA256SUMS"), sums, 0o644)                                                                                                                                //nolint:errcheck
	os.WriteFile(filepath.Join(rel, "SHA256SUMS.sig"), []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte("askchief-bridge release "+version+"\n"), sums...)))), 0o644) //nolint:errcheck
	base := prefix + version + "/"
	return map[string]any{
		"version": version, "url": base + name, "sha256": hex.EncodeToString(sum[:]),
		"sums_url": base + "SHA256SUMS", "sums_sig_url": base + "SHA256SUMS.sig",
	}
}

func installedBinary() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("ProgramData"), "AskChief", "Bridge", "bin", "askchief-bridge.exe")
	}
	return "/var/lib/askchief-bridge/bin/askchief-bridge"
}

func TestUpdatesAndRemoteCare(t *testing.T) {
	if os.Getenv("ASKCHIEF_UPDATE_IT") != "1" {
		t.Skip("ASKCHIEF_UPDATE_IT is not 1: this test installs a service")
	}
	// A throwaway release key, for this test only.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(pub)

	releases := t.TempDir()
	rl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(rl, http.StripPrefix("/download/", http.FileServer(http.Dir(releases)))) //nolint:errcheck
	prefix := "http://" + rl.Addr().String() + "/download/"

	root := moduleRoot(t)
	bins := t.TempDir()
	exe := func(v string) string {
		p := filepath.Join(bins, v, "askchief-bridge")
		if runtime.GOOS == "windows" {
			p += ".exe"
		}
		return p
	}
	build(t, root, exe("v9.0.1"), "v9.0.1", key, prefix, false)
	build(t, root, exe("v9.0.2"), "v9.0.2", key, prefix, false)
	build(t, root, exe("v9.0.3"), "v9.0.3", key, prefix, true)
	offer2 := publish(t, releases, prefix, "v9.0.2", exe("v9.0.2"), priv)
	offer3 := publish(t, releases, prefix, "v9.0.3", exe("v9.0.3"), priv)

	r := &careRelay{beats: make(chan map[string]any, 1), reports: make(chan map[string]any, 1)}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(ln, r) //nolint:errcheck
	relayURL := "http://" + ln.Addr().String()

	// v1, installed as a service with no databases.
	v1 := exe("v9.0.1")
	t.Cleanup(func() {
		exec.Command("sudo", v1, "uninstall").Run() //nolint:errcheck // Linux
		exec.Command(v1, "uninstall").Run()         //nolint:errcheck // Windows
	})
	work := t.TempDir()
	selection := filepath.Join(work, "selection.json")
	write(t, selection, map[string]any{"connections": []any{}})
	bridge(t, v1, true, "configure", "-code", "enr-up", "-relay", relayURL, "-selection", selection)
	// Waits of seconds, not minutes: the configuration's timings.
	var cfg map[string]any
	json.Unmarshal(serviceFile(t, nil), &cfg) //nolint:errcheck
	cfg["timings"] = map[string]int{
		"heartbeat_seconds": 2, "update_probation_seconds": 60, "update_stable_seconds": 4,
		"update_check_seconds": 1, "service_restart_seconds": 2,
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	serviceFile(t, b)
	t.Log(bridge(t, v1, true, "install"))

	hb := r.await(t, "v1 connects", 2*time.Minute, func(hb map[string]any) bool { return hb["version"] == "v9.0.1" })
	wantRuntime := "systemd"
	if runtime.GOOS == "windows" {
		wantRuntime = "windows-service"
	}
	if hb["runtime"] != wantRuntime || hb["platform"] != runtime.GOOS+"/"+runtime.GOARCH || hb["timezone"] == "" {
		t.Fatalf("v1's heartbeat: %v", hb)
	}

	// v2: downloaded, verified, swapped in; healthy once it stays connected.
	r.notify(t, "bridge/desired_version", offer2)
	r.await(t, "v2 is healthy", 8*time.Minute, func(hb map[string]any) bool {
		return hb["version"] == "v9.0.2" && updateOf(hb)["state"] == "healthy"
	})

	// Diagnostics: the log, without the bridge's token.
	r.notify(t, "bridge/diagnostics", map[string]any{"request_id": "d1", "max_bytes": 4 << 20})
	select {
	case rep := <-r.reports:
		raw, _ := base64.StdEncoding.DecodeString(rep["content_gzip_b64"].(string))
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(zr)
		if rep["request_id"] != "d1" || !strings.Contains(string(text), "askchief-bridge v9.0.2") ||
			!strings.Contains(string(text), "update installed") || strings.Contains(string(text), "tok-up") {
			t.Fatalf("diagnostics: %v\n%s", rep["request_id"], text)
		}
	case <-time.After(time.Minute):
		t.Fatal("no diagnostics")
	}

	// A restart: the service comes back on its own.
	before := r.connections()
	r.notify(t, "bridge/restart", map[string]any{})
	r.await(t, "back after a restart", 4*time.Minute, func(hb map[string]any) bool {
		return r.connections() > before && hb["version"] == "v9.0.2" && hb["crash_loop"] != true
	})

	// v3 crashes at every start: put back to v2, and refused from then on.
	r.notify(t, "bridge/desired_version", offer3)
	r.await(t, "v3 rolled back", 10*time.Minute, func(hb map[string]any) bool {
		u := updateOf(hb)
		return hb["version"] == "v9.0.2" && u["state"] == "rolled_back" && u["version"] == "v9.0.3"
	})
	if !sameBytes(t, installedBinary(), exe("v9.0.2")) {
		t.Fatal("the installed binary is not v2's")
	}
	// The service's own copy refuses to run as an administrator.
	if out, err := adminRun(installedBinary(), "version"); err == nil || !strings.Contains(out, "never runs as an administrator") {
		t.Fatalf("the service's copy ran elevated: %v\n%s", err, out)
	}
	r.notify(t, "bridge/desired_version", offer3)
	r.await(t, "v3 stays refused", 2*time.Minute, func(hb map[string]any) bool {
		return hb["version"] == "v9.0.2" && updateOf(hb)["state"] == "rolled_back"
	})

	out := bridge(t, v1, true, "uninstall")
	t.Log(out)
}

func sameBytes(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err := readAsAdmin(a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(ra, rb)
}

// readAsAdmin reads a file the service's folder may keep from the runner's
// user (Linux: through sudo).
func readAsAdmin(p string) ([]byte, error) {
	if runtime.GOOS == "linux" {
		return exec.Command("sudo", "cat", p).Output()
	}
	return os.ReadFile(p)
}

func adminRun(exe string, args ...string) (string, error) {
	name, argv := exe, args
	if runtime.GOOS == "linux" {
		name, argv = "sudo", append([]string{exe}, args...)
	}
	out, err := exec.Command(name, argv...).CombinedOutput()
	return string(out), err
}

// serviceFile reads the service's configuration (an administrator's file),
// or writes it when b is given (Linux: through sudo).
func serviceFile(t *testing.T, b []byte) []byte {
	t.Helper()
	path := filepath.Join(os.Getenv("ProgramData"), "AskChief", "Bridge", "config.json")
	if runtime.GOOS == "linux" {
		path = "/etc/askchief-bridge/config.json"
		cmd := exec.Command("sudo", "cat", path)
		if b != nil {
			cmd = exec.Command("sudo", "tee", path)
			cmd.Stdin = bytes.NewReader(b)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return out
	}
	if b != nil {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return b
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
