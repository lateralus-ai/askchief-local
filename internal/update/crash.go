package update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Crash-loop detection: each start is recorded with whether the run before it
// ended cleanly (a stop, a restart asked for, an update). Three unclean ends
// within CrashWindow make a crash loop: the heartbeat says so, and the bridge
// waits longer before each next try (CrashBackoff).
const (
	CrashWindow = 10 * time.Minute
	CrashLoopAt = 3
)

type runs struct {
	Running bool        `json:"running"` // a run started and has not ended cleanly
	Crashes []time.Time `json:"crashes,omitempty"`
}

// RunsPathFor is the start record's file, beside the configuration.
func RunsPathFor(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "runs.json")
}

func loadRuns(p string) runs {
	var r runs
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, &r) //nolint:errcheck // unreadable: start afresh
	}
	return r
}

func saveRuns(p string, r runs) {
	b, _ := json.Marshal(r)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, p) //nolint:errcheck
	}
}

// MarkStart records a start. It returns how many unclean ends happened within
// CrashWindow (counting the one just before this start, if the last run did
// not end cleanly).
func MarkStart(p string, now time.Time) int {
	r := loadRuns(p)
	if r.Running {
		r.Crashes = append(r.Crashes, now)
	}
	kept := r.Crashes[:0]
	for _, t := range r.Crashes {
		if now.Sub(t) < CrashWindow {
			kept = append(kept, t)
		}
	}
	r.Crashes = kept
	r.Running = true
	saveRuns(p, r)
	return len(r.Crashes)
}

// MarkClean records that this run is ending on purpose.
func MarkClean(p string) {
	r := loadRuns(p)
	r.Running = false
	saveRuns(p, r)
}

// CrashLoop reports whether a count from MarkStart is a crash loop.
func CrashLoop(crashes int) bool { return crashes >= CrashLoopAt }

// CrashBackoff is how long to wait before running after `crashes` unclean
// ends: nothing below the loop threshold, then 30 s more per crash, at most
// 10 minutes.
func CrashBackoff(crashes int) time.Duration {
	if !CrashLoop(crashes) {
		return 0
	}
	d := time.Duration(crashes-CrashLoopAt+1) * 30 * time.Second
	return min(d, 10*time.Minute)
}
