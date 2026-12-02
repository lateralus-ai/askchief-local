//go:build windows

package install

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/lateralus-ai/askchief-local/internal/winsvc"
)

// RegisterUninstall writes the bridge's Apps entry (as an administrator),
// and lets the service's account update its version (a self-update).
func RegisterUninstall(version string) error {
	exe := windowsPlatform{}.BinaryPath()
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, UninstallKey, registry.ALL_ACCESS)
	if err != nil {
		return fmt.Errorf("writing the Apps entry: %w", err)
	}
	defer k.Close()
	if err := WriteUninstallValues(k, UninstallValues(exe, version, sizeKB(filepath.Dir(exe)))); err != nil {
		return fmt.Errorf("writing the Apps entry: %w", err)
	}
	return allowService()
}

// allowService gives the service's account the right to set the entry's
// values (SYSTEM and Administrators keep full control, Users read).
func allowService() error {
	sid, _, _, err := windows.LookupSID("", winsvc.Account)
	if err != nil {
		return nil // the service isn't registered yet: its next install grants it
	}
	sddl := fmt.Sprintf("D:P(A;CI;KA;;;SY)(A;CI;KA;;;BA)(A;CI;KR;;;BU)(A;CI;0x2001b;;;%s)", sid.String())
	sd, err := windows.SecurityDescriptorFromString(sddl)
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

// RefreshUninstallVersion updates the entry's version and size (the
// service, after a self-update); an entry not there yet is no error.
func RefreshUninstallVersion(version string) error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, UninstallKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	exe := windowsPlatform{}.BinaryPath()
	for _, v := range UninstallValues(exe, version, sizeKB(filepath.Dir(exe))) {
		if v.Name == "DisplayVersion" || v.Name == "EstimatedSize" {
			if err := WriteUninstallValues(k, []RegValue{v}); err != nil {
				return err
			}
		}
	}
	return nil
}

// UnregisterUninstall removes the entry.
func UnregisterUninstall() error {
	err := registry.DeleteKey(registry.LOCAL_MACHINE, UninstallKey)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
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
