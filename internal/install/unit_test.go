//go:build linux

package install

import (
	"strings"
	"testing"
	"time"
)

func TestTheUnitsRestartWait(t *testing.T) {
	if !strings.Contains(Unit(0), "RestartSec=10\n") || !strings.Contains(Unit(2*time.Second), "RestartSec=2\n") {
		t.Fatal("RestartSec")
	}
}
