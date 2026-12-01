package winsvc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheLogFileRotatesPastItsSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.log")
	f, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := strings.Repeat("x", 1023) + "\n"
	for i := 0; i < (maxLog/len(line))+10; i++ {
		if _, err := f.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	cur, _ := os.Stat(path)
	old, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatal("no rotated file:", err)
	}
	if cur.Size() >= maxLog || old.Size() > maxLog {
		t.Fatalf("sizes: current %d, rotated %d", cur.Size(), old.Size())
	}
}

func TestTheLogSitsBesideTheConfiguration(t *testing.T) {
	if got := LogPath(filepath.Join("a", "b", "config.json")); got != filepath.Join("a", "b", "bridge.log") {
		t.Fatal(got)
	}
}

func TestTheServiceAccountIsTheScreensDefault(t *testing.T) {
	// configure.WindowsServiceAccount must name this service's account.
	if Account != `NT SERVICE\askchief-bridge` {
		t.Fatal(Account)
	}
}
