//go:build windows

package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func programFiles() string {
	if p := os.Getenv("ProgramFiles"); p != "" {
		return p
	}
	return `C:\Program Files`
}

// UninstallerPath is the copy of the program the Apps entry runs: under
// Program Files, which only administrators may change (see uninstallreg.go).
func UninstallerPath() string {
	return filepath.Join(programFiles(), "AskChief", "Bridge", "askchief-bridge.exe")
}

// RegisterApp refreshes the uninstaller to this program and writes the Apps
// entry (as an administrator; never from the service's own copy).
func (w windowsPlatform) RegisterApp(version string) error {
	if !w.Elevated() {
		return errors.New("writing the Apps entry needs an administrator")
	}
	dest := UninstallerPath()
	if err := secureReadable(filepath.Dir(dest), false); err != nil {
		return fmt.Errorf("securing %s: %w", filepath.Dir(dest), err)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := placeUninstaller(self, w.BinaryPath(), dest); err != nil {
		return fmt.Errorf("copying the uninstaller to %s: %w", dest, err)
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, UninstallKey, registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("writing the Apps entry: %w", err)
	}
	defer k.Close()
	// The key's access first: before v0.6.4 the service's account could set
	// its values.
	if err := lockKey(); err != nil {
		return fmt.Errorf("securing the Apps entry: %w", err)
	}
	size := sizeKB(filepath.Dir(w.BinaryPath())) + sizeKB(filepath.Dir(dest))
	if err := WriteUninstallValues(k, UninstallValues(dest, version, size)); err != nil {
		return fmt.Errorf("writing the Apps entry: %w", err)
	}
	return nil
}

// lockKey gives the entry's key the access UninstallKeySDDL says.
func lockKey() error {
	sd, err := windows.SecurityDescriptorFromString(UninstallKeySDDL)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(`MACHINE\`+UninstallKey, windows.SE_REGISTRY_KEY,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// unregisterUninstall removes the entry.
func unregisterUninstall() error {
	err := registry.DeleteKey(registry.LOCAL_MACHINE, UninstallKey)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

// secureReadable makes dir SYSTEM's and Administrators' (owner and full
// control), the service's account Modify when withService, and everyone
// else (Users) read and run.
func secureReadable(dir string, withService bool) error {
	if err := secureFolder(dir, withService); err != nil {
		return err
	}
	if out, err := exec.Command("icacls", dir, "/grant", "*S-1-5-32-545:(OI)(CI)RX").CombinedOutput(); err != nil {
		return fmt.Errorf("icacls: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func sizeKB(dir string) uint32 {
	var total int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error { //nolint:errcheck
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return uint32(total / 1024)
}
