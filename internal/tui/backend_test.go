package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/relay"
	"github.com/lateralus-ai/askchief-local/internal/status"
)

func liveWithStatus(t *testing.T, st *status.State) *Live {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if st != nil {
		if err := status.Write(status.PathFor(path), *st); err != nil {
			t.Fatal(err)
		}
	}
	return &Live{Path: path}
}

func TestLiveStatusReadsTheBridgesStatusFile(t *testing.T) {
	now := time.Now().UTC()
	if st := liveWithStatus(t, nil).Status(); st.Online || st.Revoked || st.Unreachable {
		t.Fatalf("never ran: %+v", st)
	}
	if st := liveWithStatus(t, &status.State{Connected: true, At: now}).Status(); !st.Online {
		t.Fatalf("connected: %+v", st)
	}
	rejected := fmt.Errorf("%w (403): revoked, or rotated without this bridge saving the new token", relay.ErrRejected)
	if st := liveWithStatus(t, &status.State{Error: rejected.Error(), At: now}).Status(); !st.Revoked || st.Online {
		t.Fatalf("rejected: %+v", st)
	}
	if st := liveWithStatus(t, &status.State{Error: "dial tcp: no such host", At: now}).Status(); !st.Unreachable || st.Revoked {
		t.Fatalf("unreachable: %+v", st)
	}
}

// files lists every file under dir.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error { //nolint:errcheck
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// resumeFile is the -resume argument's file, if any.
func resumeFile(at []string) string {
	for i, a := range at {
		if a == "-resume" && i+1 < len(at) {
			return at[i+1]
		}
	}
	return ""
}

// Continuing as administrator: the setup's state waits in the user's own
// folder (never beside the configuration: the service's can't be written
// from an ordinary window); the elevated run reads and deletes it; a run
// that never started leaves it, and that's a decline.
func TestContinueElevatedHandsOverTheState(t *testing.T) {
	cfgDir, mine := t.TempDir(), t.TempDir()
	path := filepath.Join(cfgDir, "config.json")
	r := Resume{Step: "inspect", Draft: configure.Draft{Server: "S", Database: "BDEMO", Auth: "windows"}}
	var got *Resume
	l := &Live{Path: path, HandoffDir: mine, Relaunch: func(at []string) error {
		file := resumeFile(at)
		if !strings.HasPrefix(file, mine) {
			t.Fatalf("handed over at %q, not in the user's folder", file)
		}
		var err error
		got, err = ReadResume(file)
		return err
	}}
	if err := l.ContinueElevated(r); err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Draft.Database != "BDEMO" {
		t.Fatalf("resumed %+v", got)
	}
	l.Relaunch = func([]string) error { return nil } // sudo refused: nothing ran
	if err := l.ContinueElevated(r); !errors.Is(err, ErrDeclined) {
		t.Fatalf("err %v", err)
	}
	if left := append(files(t, mine), files(t, cfgDir)...); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

// Windows: the administrator window opens on its own and this run ends at
// once. A started launch is success even though the state isn't read yet
// (the new window reads it); only a declined prompt is a decline.
func TestContinueElevatedDetachedEndsAtOnce(t *testing.T) {
	cfgDir, mine := t.TempDir(), t.TempDir()
	r := Resume{Step: "inspect", Draft: configure.Draft{Server: "S", Database: "BDEMO", Auth: "windows"}}
	var file string
	l := &Live{Path: filepath.Join(cfgDir, "config.json"), HandoffDir: mine, RelaunchDetached: true, Relaunch: func(at []string) error {
		file = resumeFile(at)
		return nil // started; the new window hasn't read the state yet
	}}
	if err := l.ContinueElevated(r); err != nil {
		t.Fatalf("started, but %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("the state the new window reads is gone")
	}
	os.Remove(file)
	l.Relaunch = func([]string) error { return ErrDeclined }
	if err := l.ContinueElevated(r); !errors.Is(err, ErrDeclined) {
		t.Fatalf("err %v", err)
	}
	if left := append(files(t, mine), files(t, cfgDir)...); len(left) != 0 {
		t.Fatalf("a declined launch left %v", left)
	}
}

// Every change chosen on Home goes to the administrator window the one way
// the setup's own state does: a file in the user's own folder (-resume),
// never anything beside the configuration (the service's folder is
// read-only from an ordinary window), read back and deleted there.
func TestAChangeOnHomeIsHandedOverInAResumeFile(t *testing.T) {
	cfgDir, mine := t.TempDir(), t.TempDir()
	steps := []Resume{{Step: "home"}, {Step: "add"}, {Step: "restart"}, {Step: "stop"}, {Step: "start"},
		{Step: "remove"}, {Step: "new-code"}, {Step: "db", Conn: "BDEMO"}, {Step: "remove-db", Conn: "BDEMO"},
		{Step: "edit-server", Conn: "BDEMO"}, {Step: "rotate", Conn: "BDEMO"}, {Step: "uninstall"}}
	var got []Resume
	l := &Live{Path: filepath.Join(cfgDir, "config.json"), HandoffDir: mine,
		Relaunch: func(at []string) error {
			if len(at) != 2 || at[0] != "-resume" {
				t.Fatalf("arguments %v", at)
			}
			r, err := ReadResume(at[1])
			if err == nil {
				got = append(got, *r)
			}
			return err
		}}
	for _, r := range steps {
		if err := l.ContinueElevated(r); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range steps {
		if got[i].Step != r.Step || got[i].Conn != r.Conn {
			t.Fatalf("%+v came back as %+v", r, got[i])
		}
	}
	if left := append(files(t, mine), files(t, cfgDir)...); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

// An ordinary window that can't read the service's configuration shows what
// the service publishes for everyone: the same Home as an administrator's.
func TestHomeReadsThePublicStatus(t *testing.T) {
	pub := &status.Public{State: status.State{Connected: true, Version: "v0.5.5", At: time.Now().UTC()},
		Bridge: "GCP Test", Organization: "Lateralus",
		Databases: []status.PublicDatabase{{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Product: "Benefit ERP", Tables: 87}}}
	l := &Live{Path: filepath.Join(t.TempDir(), "config.json"), Public: pub}
	m := New(context.Background(), Options{Backend: l, Enrolled: true, BridgeName: pub.Bridge, OrgName: pub.Organization,
		Windows: true, ServiceInstalled: true, ServiceConfig: true, ServiceState: func() string { return "running" },
		CanElevate: true, RestartService: func() error { return nil }})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	v := m.View()
	for _, want := range []string{"GCP Test", "Lateralus", "✓ running", "● online as a service", "v0.5.5",
		"BDEMO", "Benefit ERP", "87 tables", "+ Add a database", "[ Restart the service ]"} {
		if !strings.Contains(v, want) {
			t.Fatalf("Home lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "need an administrator") || strings.Contains(v, "This bridge") {
		t.Fatalf("Home says less than it can:\n%s", v)
	}
}

// Started as administrator: this run quits at once (nothing left for it).
func TestAStartedAdministratorWindowEndsThisOne(t *testing.T) {
	f := benefitHere()
	m := newApp(f, winOpts())
	press(t, m, "enter", "enter")
	signinWindows(t, m)
	press(t, m, "enter") // Continue as administrator
	_, cmd := m.Update(elevatedMsg{nil})
	if !m.Continued() || cmd == nil {
		t.Fatal("didn't end")
	}
	if !quits(cmd) {
		t.Fatal("not a quit")
	}
}

// An ordinary window on the service's public status has no token: Home's
// link check and Remove's revoke ask Ask Chief nothing (there is no
// stand-in token to send).
func TestThePublicStatusNeverReachesAskChief(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked++ }))
	defer srv.Close()
	cfg := &config.Config{RelayURL: srv.URL, Connections: []config.Connection{}}
	path := filepath.Join(t.TempDir(), "config.json")
	l := &Live{Path: path, Cfg: cfg, Session: &configure.Session{Path: path, Cfg: cfg},
		Public: &status.Public{Bridge: "GCP Test", Organization: "Lateralus"}}
	if err := l.CheckLink(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := l.SelfRevoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	if asked != 0 || cfg.BridgeToken != "" {
		t.Fatalf("asked Ask Chief %d times; token %q", asked, cfg.BridgeToken)
	}
}
