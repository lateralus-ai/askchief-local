// Package status keeps the running bridge's connection state in a small file
// beside its configuration, so `askchief-bridge status` (and an installer
// waiting for the first connection) can tell whether it is connected.
package status

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// FreshFor is how recent a "connected" record must be to count: a connected
// bridge refreshes it with every heartbeat (30 s).
const FreshFor = 90 * time.Second

// State is what the file holds.
type State struct {
	Connected bool      `json:"connected"`
	Error     string    `json:"error,omitempty"`
	Version   string    `json:"version,omitempty"`
	At        time.Time `json:"at"`
}

// PathFor is the status file for a configuration file: status.json beside it.
func PathFor(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "status.json")
}

// renameTries is how often a write tries to put its file in place.
const renameTries = 10

// Write records the state (atomically, readable by the owner only).
func Write(path string, s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return place(path, b, 0o600)
}

// place writes b to path through a temporary file of its own, so a reader
// never sees half a file and two writers never collide.
func place(path string, b []byte, mode os.FileMode) error {
	// A name of its own for each write: two writers (a service and a bridge
	// run by hand, say) never write the same temporary file.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	f.Close()
	if err := os.WriteFile(tmp, b, mode); err != nil {
		os.Remove(tmp)
		return err
	}
	// Windows refuses to replace a file another rename (or a reader) holds
	// that instant ("Access is denied"): a moment later it can.
	for try := 1; ; try++ {
		err = os.Rename(tmp, path)
		if err == nil || try == renameTries {
			break
		}
		time.Sleep(time.Duration(try) * 10 * time.Millisecond)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Read reads the state; a missing file means the bridge never ran.
func Read(path string) (State, error) {
	var s State
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, fmt.Errorf("not running yet: no status at %s", path)
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("unreadable status file: %w", err)
	}
	return s, nil
}

// Healthy says whether the state shows a connected bridge as of now, and if
// not, why.
func Healthy(s State, now time.Time) (bool, string) {
	age := now.Sub(s.At).Round(time.Second)
	switch {
	case s.At.IsZero():
		return false, "not running yet"
	case !s.Connected && s.Error != "":
		return false, fmt.Sprintf("not connected (%s ago): %s", age, s.Error)
	case !s.Connected:
		return false, fmt.Sprintf("not connected (%s ago)", age)
	case age > FreshFor:
		return false, fmt.Sprintf("last connected %s ago: is the bridge running?", age)
	default:
		return true, fmt.Sprintf("connected (last heartbeat %s ago)", age)
	}
}

// Public is what anyone on the server may read about the installed bridge
// (no secrets): its name, its organization, its link to Ask Chief and the
// databases it reads. The service writes it beside its private status, so
// that `askchief-bridge status` works for anyone (the service's own files
// are readable only by administrators).
type Public struct {
	State
	Bridge       string           `json:"bridge,omitempty"`
	Organization string           `json:"organization,omitempty"`
	Databases    []PublicDatabase `json:"databases"`
}

// PublicDatabase is one database the bridge reads.
type PublicDatabase struct {
	Name     string `json:"name"`
	Server   string `json:"server"`
	Database string `json:"database"`
	Product  string `json:"product,omitempty"`
	Tables   int    `json:"tables"`
}

// WritePublic records p, readable by everyone.
func WritePublic(path string, p Public) error {
	if p.Databases == nil {
		p.Databases = []PublicDatabase{}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return place(path, b, 0o644)
}

// ReadPublic reads what WritePublic wrote.
func ReadPublic(path string) (Public, error) {
	var p Public
	b, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("unreadable public status file: %w", err)
	}
	return p, nil
}
