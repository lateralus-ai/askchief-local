package update

import "testing"

func TestNewerComparesReleases(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.6.9", "v0.6.8", true},
		{"v0.6.8", "v0.6.9", false},
		{"v0.6.8", "v0.6.8", false},
		{"v0.10.0", "v0.9.9", true}, // numbers, not text
		{"v1.0.0", "v0.99.99", true},
		{"v0.6.9", "v0.6.9-rc.1", true}, // a release is newer than its pre-release
		{"v0.6.9-rc.1", "v0.6.9", false},
		{"v0.6.9-rc.1", "v0.6.8", true},
		{"dev", "v0.6.8", false}, // not a version: never newer, nor older
		{"v0.6.8", "dev", false},
		{"", "v0.6.8", false},
		{"0.6.9", "v0.6.8", false},
	}
	for _, c := range cases {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestOfferedIsAVersionNotReachedYet(t *testing.T) {
	for _, st := range []string{StateAvailable, StateWaitingWindow, StateDownloading, StateStaged, StateFailed} {
		if got := Offered(State{State: st, Version: "v0.6.9"}); got != "v0.6.9" {
			t.Errorf("%s: %q", st, got)
		}
	}
	// Idle, on probation (installed already) or rolled back from (refused):
	// no offer to point at.
	for _, st := range []string{StateIdle, StateProbation, StateRolledBack} {
		if got := Offered(State{State: st, Version: "v0.6.9"}); got != "" {
			t.Errorf("%s: %q", st, got)
		}
	}
}
