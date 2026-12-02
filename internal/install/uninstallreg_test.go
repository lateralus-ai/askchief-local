package install

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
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
func (k *fakeKey) ReadValueNames(int) ([]string, error) {
	var out []string
	for n := range k.strs {
		out = append(out, n)
	}
	for n := range k.dwords {
		out = append(out, n)
	}
	return out, nil
}
func (k *fakeKey) DeleteValue(n string) error { delete(k.strs, n); delete(k.dwords, n); return nil }

// The Apps entry: Windows shows it as Ask Chief bridge by Lateralus, with its
// version and icon, and uninstalls with the uninstaller under Program Files,
// never the service's own copy.
func TestTheAppsEntry(t *testing.T) {
	k := &fakeKey{map[string]string{}, map[string]uint32{}}
	exe := `C:\Program Files\AskChief\Bridge\askchief-bridge.exe`
	if err := WriteUninstallValues(k, UninstallValues(exe, "v0.6.4", 21480)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"DisplayName":     "Ask Chief bridge",
		"DisplayVersion":  "0.6.4",
		"Publisher":       "Lateralus",
		"InstallLocation": `C:\Program Files\AskChief\Bridge`,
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

// An entry written before v0.6.4 (its key settable by the service's
// account): every value is replaced, and one the account may have added
// (a quiet uninstall command, say) goes.
func TestWritingTheEntryReplacesEveryValue(t *testing.T) {
	k := &fakeKey{map[string]string{
		"UninstallString":      `"C:\ProgramData\AskChief\Bridge\bin\askchief-bridge.exe" uninstall --interactive`,
		"QuietUninstallString": `C:\ProgramData\AskChief\Bridge\evil.exe`,
		"ModifyPath":           `C:\ProgramData\AskChief\Bridge\evil.exe`,
	}, map[string]uint32{"NoRemove": 1}}
	exe := `C:\Program Files\AskChief\Bridge\askchief-bridge.exe`
	if err := WriteUninstallValues(k, UninstallValues(exe, "v0.6.4", 1)); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"QuietUninstallString", "ModifyPath"} {
		if _, ok := k.strs[gone]; ok {
			t.Errorf("%s left", gone)
		}
	}
	if _, ok := k.dwords["NoRemove"]; ok {
		t.Error("NoRemove left")
	}
	if !strings.Contains(k.strs["UninstallString"], `Program Files`) {
		t.Fatalf("UninstallString %q", k.strs["UninstallString"])
	}
}

// The key's access: SYSTEM and Administrators, Users read, protected; the
// service's account (or any other) has none.
func TestTheEntrysKeyGivesTheServiceNothing(t *testing.T) {
	aces := strings.Split(strings.TrimPrefix(UninstallKeySDDL, "D:P"), ")(")
	if !strings.HasPrefix(UninstallKeySDDL, "D:P(") || len(aces) != 3 {
		t.Fatal(UninstallKeySDDL)
	}
	for _, a := range aces {
		trustee := a[strings.LastIndex(a, ";")+1:]
		trustee = strings.TrimSuffix(trustee, ")")
		if !slices.Contains([]string{"SY", "BA", "BU"}, trustee) {
			t.Fatalf("access for %q", trustee)
		}
		if trustee == "BU" && !strings.Contains(a, ";KR;") {
			t.Fatalf("Users: %q", a)
		}
	}
}

// The uninstaller is a copy of the running program, refreshed to it; never
// a copy of the service's own (which its account may have replaced), and
// nothing to do when it is the running program.
func TestTheUninstallerIsNeverTheServicesCopy(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "Downloads", "askchief-bridge.exe")
	service := filepath.Join(dir, "ProgramData", "bin", "askchief-bridge.exe")
	dest := filepath.Join(dir, "Program Files", "askchief-bridge.exe")
	for _, p := range []string{self, service} {
		os.MkdirAll(filepath.Dir(p), 0o755) //nolint:errcheck
	}
	os.WriteFile(self, []byte("v0.6.4"), 0o755)     //nolint:errcheck
	os.WriteFile(service, []byte("planted"), 0o755) //nolint:errcheck
	if changed, err := placeUninstaller(self, service, dest); err != nil || !changed {
		t.Fatalf("placed %v %v", changed, err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "v0.6.4" {
		t.Fatalf("uninstaller %q", b)
	}
	if _, err := placeUninstaller(service, service, dest); !errors.Is(err, errServiceCopy) {
		t.Fatalf("copied from the service's copy: %v", err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "v0.6.4" {
		t.Fatalf("uninstaller %q", b)
	}
	if changed, err := placeUninstaller(dest, service, dest); err != nil || changed {
		t.Fatalf("the uninstaller itself: %v %v", changed, err)
	}
	// An older program run by an administrator refreshes it too: the rule
	// is the last administrator's run (see uninstallreg.go).
	os.WriteFile(self, []byte("v0.6.3"), 0o755) //nolint:errcheck
	if changed, _ := placeUninstaller(self, service, dest); !changed {
		t.Fatal("not refreshed")
	}
}

// Uninstalling from Apps runs the uninstaller: its own folder is deleted
// once it has exited, the others at once.
func TestTheRunningProgramsFolderGoesLast(t *testing.T) {
	data := filepath.Join("C", "ProgramData", "AskChief", "Bridge")
	pf := filepath.Join("C", "Program Files", "AskChief", "Bridge")
	now, later := removalPlan(filepath.Join(pf, "askchief-bridge.exe"), []string{data, pf})
	if !slices.Equal(now, []string{data}) || !slices.Equal(later, []string{pf}) {
		t.Fatalf("now %v later %v", now, later)
	}
	now, later = removalPlan(filepath.Join("C", "Downloads", "askchief-bridge.exe"), []string{data, pf})
	if len(now) != 2 || len(later) != 0 {
		t.Fatalf("now %v later %v", now, later)
	}
	// A folder that only starts like this one's is not it.
	if _, later := removalPlan(filepath.Join("C", "Program Files", "AskChief", "BridgeX", "a.exe"), []string{pf}); len(later) != 0 {
		t.Fatalf("later %v", later)
	}
	s := removeLaterScript([]string{`C:\Program Files\AskChief\Bridge`}, []string{`C:\Program Files\AskChief`})
	if s != `ping -n 4 127.0.0.1 >nul & rmdir /S /Q "C:\Program Files\AskChief\Bridge" & rmdir "C:\Program Files\AskChief" 2>nul` {
		t.Fatal(s)
	}
}
