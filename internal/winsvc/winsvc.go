// Package winsvc runs the bridge as a Windows service: installed to start
// automatically, restarted on failure, running as its own virtual account
// (NT SERVICE\askchief-bridge) rather than LocalSystem, logging to the
// Windows Event Log and to a file beside its configuration.
//
// On other systems the bridge runs under Docker or systemd instead, and every
// function here reports ErrUnsupported (IsService is false).
package winsvc

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Name is the service's name; its virtual account is NT SERVICE\<Name>.
const Name = "askchief-bridge"

// Account is the virtual account the service runs as.
const Account = `NT SERVICE\` + Name

// ErrUnsupported is returned where there are no Windows services.
var ErrUnsupported = errors.New("Windows services are only available on Windows")

// LogPath is the service's log file, beside its configuration file.
func LogPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "bridge.log")
}

// maxLog is the size past which the log file is moved to bridge.log.1.
const maxLog = 10 << 20

// RotatingFile is an append-only log file kept under maxLog bytes: past it,
// the file becomes <path>.1 (replacing the previous one) and a new one
// starts.
type RotatingFile struct {
	path string
	mu   sync.Mutex
	f    *os.File
	size int64
}

// OpenLog opens (or creates) the log file at path.
func OpenLog(path string) (*RotatingFile, error) {
	r := &RotatingFile{path: path}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *RotatingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, st.Size()
	return nil
}

func (r *RotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.size+int64(len(p)) > maxLog {
		r.f.Close()
		os.Remove(r.path + ".1")
		os.Rename(r.path, r.path+".1") //nolint:errcheck // keep logging even if the move fails
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// Close closes the file.
func (r *RotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Close()
}

var _ io.WriteCloser = (*RotatingFile)(nil)
