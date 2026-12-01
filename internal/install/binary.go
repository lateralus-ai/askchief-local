package install

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// placeBinary copies the running program to dest (atomically: a temporary
// file beside it, then a rename) unless dest is the running program or
// already holds the same bytes. It reports whether dest changed.
func placeBinary(dest string) (bool, error) {
	self, err := os.Executable()
	if err != nil {
		return false, err
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	if strings.EqualFold(filepath.Clean(self), filepath.Clean(dest)) {
		return false, nil
	}
	return copyBinary(self, dest)
}

func copyBinary(src, dest string) (bool, error) {
	if same, err := sameContent(src, dest); err == nil && same {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return false, err
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".askchief-bridge-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		// Windows will not replace a program that is running (a setup
		// window left open, say), but lets it be renamed: move it aside,
		// then put the new one in place. The old file goes when it is no
		// longer in use (removeAside, next time).
		aside := dest + ".old"
		os.Remove(aside) //nolint:errcheck
		if rerr := os.Rename(dest, aside); rerr != nil {
			return false, err
		}
		if err := os.Rename(tmp.Name(), dest); err != nil {
			os.Rename(aside, dest) //nolint:errcheck // put the old one back
			return false, err
		}
	}
	os.Remove(dest + ".old") //nolint:errcheck // a previous update's, once free
	return true, nil
}

func sameContent(a, b string) (bool, error) {
	ha, err := fileHash(a)
	if err != nil {
		return false, err
	}
	hb, err := fileHash(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ha, hb), nil
}

func fileHash(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
