//go:build !windows

package config

import (
	"os"
	"syscall"
	"testing"
	"time"
)

type statInfo struct{ st syscall.Stat_t }

func (s statInfo) Name() string       { return "x" }
func (s statInfo) Size() int64        { return 0 }
func (s statInfo) Mode() os.FileMode  { return 0o600 }
func (s statInfo) ModTime() time.Time { return time.Time{} }
func (s statInfo) IsDir() bool        { return false }
func (s statInfo) Sys() any           { return &s.st }

// A lock file root made (sudo's setup resumed in the user's folder, an
// installer in /etc) goes to the folder's owner, so their own next save can
// take it even under umask 077.
func TestALockRootMadeGoesToTheFolderOwner(t *testing.T) {
	folder := statInfo{syscall.Stat_t{Uid: 1000, Gid: 1000}}
	if uid, gid, change := lockOwner(folder, statInfo{syscall.Stat_t{Uid: 0, Gid: 0}}); !change || uid != 1000 || gid != 1000 {
		t.Fatalf("root's: %d %d %v", uid, gid, change)
	}
	if _, _, change := lockOwner(folder, statInfo{syscall.Stat_t{Uid: 1000, Gid: 1000}}); change {
		t.Fatal("already the owner's")
	}
}
