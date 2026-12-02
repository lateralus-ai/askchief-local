package update

import (
	"path/filepath"
	"testing"
	"time"
)

func TestThreeUncleanEndsInTenMinutesAreACrashLoop(t *testing.T) {
	p := filepath.Join(t.TempDir(), "runs.json")
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if n := MarkStart(p, now); n != 0 {
		t.Fatalf("first start: %d crashes", n)
	}
	for i, want := range []int{1, 2, 3} {
		now = now.Add(time.Minute)
		n := MarkStart(p, now) // the run before did not end cleanly
		if n != want {
			t.Fatalf("start %d: %d crashes, want %d", i+2, n, want)
		}
	}
	if !CrashLoop(3) || CrashLoop(2) {
		t.Fatal("the loop threshold is three")
	}
	if CrashBackoff(2) != 0 || CrashBackoff(3) != 30*time.Second || CrashBackoff(100) != 10*time.Minute {
		t.Fatal("backoff")
	}
}

func TestCleanEndsAreNotCrashes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "runs.json")
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if n := MarkStart(p, now); n != 0 {
			t.Fatalf("start %d: %d crashes", i, n)
		}
		MarkClean(p)
		now = now.Add(time.Minute)
	}
}

func TestCrashesOlderThanTheWindowAreForgotten(t *testing.T) {
	p := filepath.Join(t.TempDir(), "runs.json")
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	MarkStart(p, now)
	MarkStart(p, now.Add(time.Minute))
	MarkStart(p, now.Add(2*time.Minute))
	if n := MarkStart(p, now.Add(2*time.Minute+CrashWindow)); n != 1 {
		t.Fatalf("%d crashes in the window, want 1", n)
	}
}
