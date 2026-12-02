//go:build !windows

package install

// RegisterUninstall: the Apps entry is Windows'.
func RegisterUninstall(string) error { return nil }

// RefreshUninstallVersion: the Apps entry is Windows'.
func RefreshUninstallVersion(string) error { return nil }

// UnregisterUninstall: the Apps entry is Windows'.
func UnregisterUninstall() error { return nil }
