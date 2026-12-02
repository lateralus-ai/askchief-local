//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// lockFile takes the lock the setup app and the service share for saving
// the configuration at path (a lock file beside it), waiting for the other
// to finish; the returned func releases it. The lock goes with the process
// if it ends holding it. The file is opened read-only, and one root makes
// (sudo's setup, an installer) is given to its folder's owner, as the
// configuration is: the next save by that owner can still take it.
func lockFile(path string) (func(), error) {
	lock := LockPath(path)
	f, err := os.OpenFile(lock, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if os.Geteuid() == 0 {
		giveToFolderOwner(f, filepath.Dir(lock))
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

// giveToFolderOwner makes f its folder owner's, readable and writable by
// them alone, when it isn't already.
func giveToFolderOwner(f *os.File, dir string) {
	di, err1 := os.Stat(dir)
	fi, err2 := f.Stat()
	if err1 != nil || err2 != nil {
		return
	}
	if uid, gid, change := lockOwner(di, fi); change {
		f.Chown(uid, gid) //nolint:errcheck
		f.Chmod(0o600)    //nolint:errcheck
	}
}

// lockOwner is who the lock file should belong to (its folder's owner), and
// whether it doesn't yet.
func lockOwner(dir, lock os.FileInfo) (uid, gid int, change bool) {
	d, ok1 := dir.Sys().(*syscall.Stat_t)
	l, ok2 := lock.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return int(d.Uid), int(d.Gid), d.Uid != l.Uid || d.Gid != l.Gid
}
