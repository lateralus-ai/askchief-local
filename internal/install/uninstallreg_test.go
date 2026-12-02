package install

import (
	"strings"
	"testing"
)

// fakeKey is a registry key that keeps what is written.
type fakeKey struct {
	strs   map[string]string
	dwords map[string]uint32
}

func (k *fakeKey) SetStringValue(n, v string) error       { k.strs[n] = v; return nil }
func (k *fakeKey) SetDWordValue(n string, v uint32) error { k.dwords[n] = v; return nil }

// The Apps entry: Windows shows it as Ask Chief bridge by Lateralus, with its
// version and icon, and uninstalls with the program's own screen.
func TestTheAppsEntry(t *testing.T) {
	k := &fakeKey{map[string]string{}, map[string]uint32{}}
	exe := `C:\ProgramData\AskChief\Bridge\bin\askchief-bridge.exe`
	if err := WriteUninstallValues(k, UninstallValues(exe, "v0.5.6", 21480)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"DisplayName":     "Ask Chief bridge",
		"DisplayVersion":  "0.5.6",
		"Publisher":       "Lateralus",
		"InstallLocation": `C:\ProgramData\AskChief\Bridge\bin`,
		"DisplayIcon":     exe,
		"UninstallString": `"` + exe + `" uninstall --interactive`,
		"URLInfoAbout":    "https://github.com/lateralus-ai/askchief-local",
	}
	for n, v := range want {
		if k.strs[n] != v {
			t.Errorf("%s = %q, want %q", n, k.strs[n], v)
		}
	}
	if k.dwords["NoModify"] != 1 || k.dwords["NoRepair"] != 1 || k.dwords["EstimatedSize"] != 21480 {
		t.Errorf("dwords %v", k.dwords)
	}
	if !strings.HasPrefix(UninstallKey, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\`) {
		t.Fatal(UninstallKey)
	}
}
