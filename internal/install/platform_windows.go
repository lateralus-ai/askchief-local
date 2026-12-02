//go:build windows

package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/secret"
	"github.com/lateralus-ai/askchief-local/internal/winsvc"
)

// UserConfigPath is the setup's configuration, in the user's profile.
func UserConfigPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base, _ = os.UserConfigDir()
	}
	return filepath.Join(base, "AskChief", "Bridge", "config.json")
}

func programFiles() string {
	if p := os.Getenv("ProgramFiles"); p != "" {
		return p
	}
	return `C:\Program Files`
}

func programData() string {
	if p := os.Getenv("ProgramData"); p != "" {
		return p
	}
	return `C:\ProgramData`
}

// System is this machine's platform.
func System() Platform { return windowsPlatform{} }

type windowsPlatform struct{}

func (windowsPlatform) Name() string { return "Windows" }

func (windowsPlatform) Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// BinaryPath is inside the configuration's folder (bin\), which the service's
// account may change: it replaces its own binary on updates. (Versions
// without automatic updates kept it under Program Files; installing removes
// that folder, legacyBinaryDir.)
func (windowsPlatform) BinaryPath() string {
	return filepath.Join(programData(), "AskChief", "Bridge", "bin", "askchief-bridge.exe")
}

func legacyBinaryDir() string { return filepath.Join(programFiles(), "AskChief", "Bridge") }

func (windowsPlatform) ConfigPath() string {
	return filepath.Join(programData(), "AskChief", "Bridge", "config.json")
}

func (windowsPlatform) Installed() bool { st, err := winsvc.State(); return err == nil && st != "" }

func (windowsPlatform) Running() bool { st, _ := winsvc.State(); return st == "running" }

func (w windowsPlatform) PlaceBinary() (bool, error) {
	// Its folder secured first (owner and access; the service's account,
	// which may not exist yet, is granted later by SecureData): the binary is
	// never written into a folder someone else made or may change.
	st, err := winsvc.State() // the service's account exists with the service
	if err := secureFolder(filepath.Dir(w.ConfigPath()), err == nil && st != ""); err != nil {
		return false, err
	}
	changed, err := placeBinary(w.BinaryPath())
	if err == nil {
		removeAll(legacyBinaryDir()) //nolint:errcheck // an older install's, best effort
	}
	return changed, err
}

func (windowsPlatform) PrepareAccount() error { return nil }

func (w windowsPlatform) RegisterService(restart time.Duration) error {
	return winsvc.Install(w.BinaryPath(), w.ConfigPath(), restart)
}

// SecureData gives the folder to SYSTEM, Administrators and the service's
// account alone (no inherited access), and resets what is in it to inherit
// that.
func (w windowsPlatform) SecureData() error {
	return secureFolder(filepath.Dir(w.ConfigPath()), true)
}

// secureFolder gives dir and all in it to SYSTEM and Administrators (owner
// and full control), and the service's account Modify when withService.
func secureFolder(dir string, withService bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	grants := []string{"*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F"}
	if withService {
		grants = append(grants, winsvc.Account+":(OI)(CI)M")
	}
	args := append([]string{dir, "/inheritance:r", "/grant:r"}, grants...)
	if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("icacls: %v: %s", err, strings.TrimSpace(string(out)))
	}
	// Administrators own all of it (a folder made before by someone else
	// keeps its owner otherwise).
	if out, err := exec.Command("icacls", dir, "/setowner", "*S-1-5-32-544", "/T", "/C", "/Q").CombinedOutput(); err != nil {
		return fmt.Errorf("icacls: %v: %s", err, strings.TrimSpace(string(out)))
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) > 0 {
		if out, err := exec.Command("icacls", filepath.Join(dir, "*"), "/reset", "/T", "/C", "/Q").CombinedOutput(); err != nil {
			return fmt.Errorf("icacls: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// ProtectForService re-protects the passwords with DPAPI machine scope: the
// setup protected them for the user, whom the service is not.
func (windowsPlatform) ProtectForService(c *config.Config) error {
	secret.UseMachineScope()
	for i := range c.Connections {
		conn := &c.Connections[i]
		pw, err := conn.Secret()
		if err != nil {
			return fmt.Errorf("connection %q: %w", conn.Name, err)
		}
		if err := conn.SetPassword(pw); err != nil {
			return err
		}
		next, err := conn.NextSecret()
		if err != nil {
			return fmt.Errorf("connection %q: %w", conn.Name, err)
		}
		if err := conn.SetNextPassword(next); err != nil {
			return err
		}
	}
	return nil
}

func (windowsPlatform) Start() error { return winsvc.Start() }

func (windowsPlatform) Stop() error { return winsvc.Stop() }

func (windowsPlatform) RemoveService() error { return winsvc.Uninstall() }

// RemoveFiles deletes the configuration's folder (unless keepConfig) and the
// program's. A program cannot delete its own file while it runs: when this
// is the installed program, its folder is deleted by a short-lived cmd.exe
// once this process has exited.
func (w windowsPlatform) RemoveFiles(keepConfig bool) error {
	removeAll(legacyBinaryDir()) //nolint:errcheck
	// The Apps entry and the public status go with the program.
	UnregisterUninstall()                       //nolint:errcheck
	removeAll(filepath.Dir(PublicStatusPath())) //nolint:errcheck
	// The binary's folder is inside the configuration's: without keepConfig
	// the whole folder goes.
	target := filepath.Dir(w.BinaryPath())
	if !keepConfig {
		target = filepath.Dir(w.ConfigPath())
	}
	self, _ := os.Executable()
	if strings.EqualFold(filepath.Clean(self), filepath.Clean(w.BinaryPath())) {
		cmd := exec.Command("cmd.exe", "/C", "ping -n 4 127.0.0.1 >nul & rmdir /S /Q \""+target+"\"")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
		return cmd.Start()
	}
	return removeAll(target)
}

func (windowsPlatform) RemoveAccount() error { return nil }

// removeAll retries for a few seconds: the stopped service's process may
// still be releasing its files.
func removeAll(path string) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = os.RemoveAll(path); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("deleting %s: %w", path, err)
}

// Elevate runs `<this program> <args>` as an administrator (a UAC prompt)
// and waits for it, returning its exit code; ErrDeclined when the prompt was
// declined. Its window shows its own output.
func Elevate(args ...string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	params := make([]string, len(args))
	for i, a := range args {
		params[i] = syscall.EscapeArg(a)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	ps, _ := windows.UTF16PtrFromString(strings.Join(params, " "))
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	info := shellExecuteInfo{
		fMask:        seeMaskNoCloseProcess | seeMaskNoAsync,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: ps,
		lpDirectory:  dir,
		nShow:        windows.SW_SHOWNORMAL,
	}
	info.cbSize = uint32(unsafe.Sizeof(info))
	if r, _, e := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(e, windows.ERROR_CANCELLED) {
			return 0, ErrDeclined
		}
		return 0, fmt.Errorf("starting it as an administrator: %w", e)
	}
	if info.hProcess == 0 {
		return 0, errors.New("no process to wait for")
	}
	defer windows.CloseHandle(info.hProcess)
	if _, err := windows.WaitForSingleObject(info.hProcess, windows.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &code); err != nil {
		return 0, err
	}
	return int(code), nil
}

// StartElevated starts `<this program> <args>` as an administrator (a UAC
// prompt) in a window of its own and returns as soon as it has started,
// without waiting for it; ErrDeclined when the prompt was declined.
func StartElevated(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	params := make([]string, len(args))
	for i, a := range args {
		params[i] = syscall.EscapeArg(a)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	ps, _ := windows.UTF16PtrFromString(strings.Join(params, " "))
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	info := shellExecuteInfo{
		fMask:        seeMaskNoAsync,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: ps,
		lpDirectory:  dir,
		nShow:        windows.SW_SHOWNORMAL,
	}
	info.cbSize = uint32(unsafe.Sizeof(info))
	if r, _, e := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(e, windows.ERROR_CANCELLED) {
			return ErrDeclined
		}
		return fmt.Errorf("starting it as an administrator: %w", e)
	}
	return nil
}

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
)

var procShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	cbSize         uint32
	fMask          uint32
	hwnd           windows.Handle
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       windows.Handle
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      windows.Handle
	dwHotKey       uint32
	hIconOrMonitor windows.Handle
	hProcess       windows.Handle
}

// OwnWindow reports whether this process has a console window of its own
// (the window a UAC relaunch opens), which closes when it exits.
func OwnWindow() bool {
	ids := make([]uint32, 4)
	n, err := getConsoleProcessList(&ids[0], uint32(len(ids)))
	return err == nil && n == 1
}

var procGetConsoleProcessList = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")

func getConsoleProcessList(ids *uint32, count uint32) (uint32, error) {
	r, _, e := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(ids)), uintptr(count))
	if r == 0 {
		return 0, e
	}
	return uint32(r), nil
}

// PublicStatusPath is the status file everyone on the server may read (no
// secrets): ProgramData\AskChief\Public, beside the service's own folder,
// which only administrators and the service can open.
func PublicStatusPath() string {
	return filepath.Join(programData(), "AskChief", "Public", "status.json")
}

// PreparePublic makes the public status folder: SYSTEM and Administrators
// own it, the service may write in it, everyone else (Users) may only read.
func PreparePublic() error {
	dir := filepath.Dir(PublicStatusPath())
	if err := secureFolder(dir, true); err != nil {
		return err
	}
	if out, err := exec.Command("icacls", dir, "/grant", "*S-1-5-32-545:(OI)(CI)RX").CombinedOutput(); err != nil {
		return fmt.Errorf("icacls: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
