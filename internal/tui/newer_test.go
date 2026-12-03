package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/status"
	"github.com/lateralus-ai/askchief-local/internal/update"
)

// liveAt is a Live of version own whose installed bridge last reported
// running (status file, "" none) and was offered offer (update state).
func liveAt(t *testing.T, own, running string, us *update.State) *Live {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if running != "" {
		if err := status.Write(status.PathFor(path), status.State{Connected: true, Version: running, At: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	if us != nil {
		b, _ := json.Marshal(us)
		if err := os.WriteFile(update.StatePathFor(path), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &Live{Path: path, Version: own}
}

func TestHomeSaysAnOldDownloadIsOld(t *testing.T) {
	// The service updated itself past the program downloaded earlier.
	if got := liveAt(t, "v0.6.8", "v0.6.9", nil).Status().Newer; got != "v0.6.9" {
		t.Fatalf("installed newer: %q", got)
	}
	// Offered a newer one it hasn't installed yet (its window, say).
	us := &update.State{State: update.StateWaitingWindow, Version: "v0.7.0"}
	if got := liveAt(t, "v0.6.8", "v0.6.9", us).Status().Newer; got != "v0.7.0" {
		t.Fatalf("offered newer: %q", got)
	}
}

func TestHomeSaysNothingWhenThisProgramIsCurrent(t *testing.T) {
	cases := map[string]*Live{
		"same as installed":  liveAt(t, "v0.6.9", "v0.6.9", nil),
		"installed is older": liveAt(t, "v0.6.9", "v0.6.8", nil),
		"never ran":          liveAt(t, "v0.6.9", "", nil),
		"a dev build":        liveAt(t, "dev", "v0.6.9", nil),
		// Pinned to an older version: the relay offers that one, and the
		// download is not "old" for it.
		"pinned older": liveAt(t, "v0.6.9", "v0.6.9", &update.State{State: update.StateAvailable, Version: "v0.6.7"}),
		// A version rolled back from was refused: no reason to fetch it.
		"rolled back": liveAt(t, "v0.6.8", "v0.6.8", &update.State{State: update.StateRolledBack, Version: "v0.6.9"}),
	}
	for name, l := range cases {
		if got := l.Status().Newer; got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestHomeShowsTheNewerVersionLine(t *testing.T) {
	f := &fake{status: Status{Online: true, Version: "v0.6.9", Newer: "v0.6.9"}}
	m := newApp(f, Options{Enrolled: true})
	see(t, m, "A newer version (v0.6.9) is available. Download it from the Connectors page.")
	f.status.Newer = ""
	if v := newApp(f, Options{Enrolled: true}).View(); strings.Contains(v, "A newer version") {
		t.Fatalf("Home without one:\n%s", v)
	}
}
