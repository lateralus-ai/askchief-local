package install

import "strings"

// UninstallKey is the bridge's entry in Windows' Apps (Programs and
// Features), under HKEY_LOCAL_MACHINE.
const UninstallKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\AskChiefBridge`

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
}

// UninstallValues are the Apps entry's values for the installed program at
// exe, of version, taking sizeKB: its name, version, publisher, where it is,
// its icon, how to uninstall it (the program itself, with its own screen;
// Windows runs it as an administrator), no Modify or Repair.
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

// WriteUninstallValues writes the values to the key.
func WriteUninstallValues(k RegistryKey, values []RegValue) error {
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
