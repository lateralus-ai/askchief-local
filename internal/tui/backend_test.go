package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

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
