package status

import (
	"path/filepath"
	"strings"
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
