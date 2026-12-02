package status

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWriteReadHealthy(t *testing.T) {
	dir := t.TempDir()
	p := PathFor(filepath.Join(dir, "config.json"))
	if p != filepath.Join(dir, "status.json") {
		t.Fatalf("PathFor = %s", p)
	}
	if _, err := Read(p); err == nil || !strings.Contains(err.Error(), "not running yet") {
		t.Fatalf("missing file: %v", err)
	}
	now := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if err := Write(p, State{Connected: true, Version: "v1", At: now}); err != nil {
		t.Fatal(err)
	}
	s, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		state State
		at    time.Time
		ok    bool
		want  string
	}{
		{s, now.Add(10 * time.Second), true, "connected"},
		{s, now.Add(2 * time.Minute), false, "is the bridge running"},
		{State{Connected: false, Error: "relay rejected", At: now}, now, false, "relay rejected"},
		{State{}, now, false, "not running yet"},
	}
	for _, c := range cases {
		ok, why := Healthy(c.state, c.at)
		if ok != c.ok || !strings.Contains(why, c.want) {
			t.Errorf("Healthy(%+v) = %v %q, want %v ~%q", c.state, ok, why, c.ok, c.want)
		}
	}
}

// Two writers (the service and a bridge run by hand) each write a
// temporary file of their own: one held open never stops the other, and
// none is left behind.
func TestWritersNeverShareATemporaryFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	held, err := os.Create(path + ".tmp") // what another writer used to hold
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- Write(path, State{Connected: i%2 == 0, Version: "v"})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Read(path); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "status.json.*.tmp"))
	if len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}
