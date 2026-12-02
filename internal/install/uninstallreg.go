package install

import (
	"errors"
	"path/filepath"
	"strings"
)

// The Apps entry (Windows' Settings → Apps, Programs and Features) runs the
// uninstaller: a copy of the program under Program Files (UninstallerPath),
// which only administrators may change. It is never the service's own copy
// (BinaryPath), which the service's account may replace when it updates
// itself: an administrator running that copy would hand the account the
// administrator's rights (cmd's refusal).
//
// Every elevated run of the program refreshes the uninstaller to itself and
// writes the entry again (RegisterApp): `install`, the setup, `restart`. The
// service never touches either: it can't write Program Files, and the
// entry's key gives it no access (UninstallKeySDDL). So the uninstaller is
// the version of the last administrator's run, which may be older than the
// service after it updated itself. That is enough, as long as every version
// keeps this rule: the uninstall of any version since v0.6.4 removes what
// a later version made. That is, a later version keeps its files inside the
// service's folders (ProgramData\AskChief\Bridge, ProgramData\AskChief\Public)
// and the uninstaller's, under the same service name and Apps key; settings
// are read leniently (unknown fields ignored, unknown kinds of database set
// aside and reported by the uninstall).

// UninstallKey is the bridge's entry in Windows' Apps, under
// HKEY_LOCAL_MACHINE.
const UninstallKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\AskChiefBridge`

// UninstallKeySDDL is the entry's key's access: SYSTEM and Administrators
// full control, Users read, nothing else (protected: nothing inherited).
// Before v0.6.4 the service's account could set its values, so writing the
// entry replaces the key's access and every value in it.
const UninstallKeySDDL = "D:P(A;CI;KA;;;SY)(A;CI;KA;;;BA)(A;CI;KR;;;BU)"

// RegValue is one value of the Apps entry: a string, or a DWORD.
type RegValue struct {
	Name    string
	Str     string
	DWord   uint32
	IsDWord bool
}

// RegistryKey is what writing the entry needs of a registry key (Windows'
// registry.Key has exactly these).
type RegistryKey interface {
	SetStringValue(name, value string) error
	SetDWordValue(name string, value uint32) error
	ReadValueNames(n int) ([]string, error)
	DeleteValue(name string) error
}

// UninstallValues are the Apps entry's values for the uninstaller at exe, of
// version, taking sizeKB: its name, version, publisher, where it is, its
// icon, how to uninstall it (the uninstaller, with its own screen), no
// Modify or Repair.
func UninstallValues(exe, version string, sizeKB uint32) []RegValue {
	dir := exe
	if i := strings.LastIndexAny(exe, `\/`); i >= 0 {
		dir = exe[:i]
	}
	str := func(n, v string) RegValue { return RegValue{Name: n, Str: v} }
	dw := func(n string, v uint32) RegValue { return RegValue{Name: n, DWord: v, IsDWord: true} }
	return []RegValue{
		str("DisplayName", "Ask Chief bridge"),
		str("DisplayVersion", strings.TrimPrefix(version, "v")),
		str("Publisher", "Lateralus"),
		str("InstallLocation", dir),
		str("DisplayIcon", exe),
		str("UninstallString", `"`+exe+`" uninstall --interactive`),
		str("URLInfoAbout", "https://github.com/lateralus-ai/askchief-local"),
		dw("NoModify", 1),
		dw("NoRepair", 1),
		dw("EstimatedSize", sizeKB),
	}
}

// WriteUninstallValues replaces every value of the key with values: one
// left from before (an earlier version's, or one the service's account set
// while it could) is deleted first.
func WriteUninstallValues(k RegistryKey, values []RegValue) error {
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := k.DeleteValue(n); err != nil {
			return err
		}
	}
	for _, v := range values {
		var err error
		if v.IsDWord {
			err = k.SetDWordValue(v.Name, v.DWord)
		} else {
			err = k.SetStringValue(v.Name, v.Str)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// errServiceCopy: the uninstaller is never made from the service's own
// copy, which the service's account may have replaced.
var errServiceCopy = errors.New("the uninstaller is never copied from the service's own copy of the program")

// placeUninstaller copies self (the running program) to dest, the
// uninstaller, unless self is the service's own copy (serviceBinary).
func placeUninstaller(self, serviceBinary, dest string) (bool, error) {
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	self, serviceBinary = resolve(self), resolve(serviceBinary)
	if samePath(self, serviceBinary) {
		return false, errServiceCopy
	}
	if samePath(self, resolve(dest)) {
		return false, nil
	}
	return copyBinary(self, dest)
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// removalPlan splits the folders to delete into those deleted now and
// those deleted once this program, at self, has exited (a running program's
// file can't be deleted on Windows): any folder holding self.
func removalPlan(self string, dirs []string) (now, later []string) {
	for _, d := range dirs {
		inside := strings.HasPrefix(strings.ToLower(filepath.Clean(self)), strings.ToLower(filepath.Clean(d)+string(filepath.Separator)))
		if self != "" && inside {
			later = append(later, d)
		} else {
			now = append(now, d)
		}
	}
	return now, later
}

// removeLaterScript is cmd.exe's command line deleting dirs once this
// program has exited (a few seconds), then the folders in emptyParents if
// nothing else is left in them.
func removeLaterScript(dirs, emptyParents []string) string {
	s := "ping -n 4 127.0.0.1 >nul"
	for _, d := range dirs {
		s += ` & rmdir /S /Q "` + d + `"`
	}
	for _, d := range emptyParents {
		s += ` & rmdir "` + d + `" 2>nul`
	}
	return s
}
