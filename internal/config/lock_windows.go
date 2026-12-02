package config

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFile takes the lock the setup app and the service share for saving
// the configuration at path (a lock file beside it), waiting for the other
// to finish; the returned func releases it. Windows releases it if the
// process ends holding it.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(LockPath(path), os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	h := windows.Handle(f.Fd())
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, ol); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		windows.UnlockFileEx(h, 0, 1, 0, ol) //nolint:errcheck
		f.Close()
	}, nil
}
