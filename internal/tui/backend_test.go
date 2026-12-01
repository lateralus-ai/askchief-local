package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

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

// Continuing as administrator: the elevated run reads (and deletes) the
// state; a run that never started leaves it, and that's a decline.
func TestContinueElevatedHandsOverTheState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "askchief-bridge.json")
	r := Resume{Step: "inspect", Draft: configure.Draft{Server: "S", Database: "BDEMO", Auth: "windows"}}
	var got *Resume
	l := &Live{Path: path, Relaunch: func(file string) error {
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
	l.Relaunch = func(string) error { return nil } // sudo refused: nothing ran
	if err := l.ContinueElevated(r); !errors.Is(err, ErrDeclined) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(ResumePath(path)); !os.IsNotExist(err) {
		t.Fatal("the state was left behind")
	}
}
