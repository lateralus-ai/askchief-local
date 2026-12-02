//go:build !windows

package config

import (
	"os"

	"golang.org/x/sys/unix"
)

// lockFile takes the lock the setup app and the service share for saving
// the configuration at path (a lock file beside it), waiting for the other
// to finish; the returned func releases it. The lock goes with the process
// if it ends holding it. The file is opened read-only: a lock file made by
// root's setup is still lockable by the service's own user.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(LockPath(path), os.O_RDONLY|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		unix.Flock(int(f.Fd()), unix.LOCK_UN) //nolint:errcheck
		f.Close()
	}, nil
}
