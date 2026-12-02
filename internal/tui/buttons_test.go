package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// layout is a frame with nothing that says where the cursor is: choosing
// a button must leave everything where it was.
func layout(m *Model) string {
	return strings.ReplaceAll(ansi.Strip(m.View()), "▸", " ")
}

// useButton reaches the button by Tab (and → along the row), as someone
// who knows no shortcut would, checking the layout never moves, and presses it
// with Enter. It says whether that ended the program.
func useButton(t *testing.T, m *Model, label string) bool {
	t.Helper()
	if !strings.Contains(m.View(), "[ "+label+" ]") {
		t.Fatalf("no [ %s ] button:\n%s", label, m.View())
	}
	for i := 0; m.onBtn == 0; i++ {
		if i > 40 {
			t.Fatalf("↓ never reaches the buttons:\n%s", m.View())
		}
		before := layout(m)
		press(t, m, "tab")
		if m.onBtn > 0 && layout(m) != before {
			t.Fatalf("choosing a button moved the screen:\n%s\n---\n%s", before, layout(m))
		}
	}
	want := 0
	for i, b := range m.buttons() {
		if b.label == label {
			want = i + 1
		}
	}
	for m.onBtn != want {
		before, at := layout(m), m.onBtn
		if want < m.onBtn {
			press(t, m, "left")
		} else {
			press(t, m, "right")
		}
		if m.onBtn == at {
			t.Fatalf("→ never reaches [ %s ]:\n%s", label, m.View())
		}
		if layout(m) != before {
			t.Fatalf("moving between buttons moved the screen")
		}
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return drainQuits(m, cmd)
}

func drainQuits(m *Model, cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	out := cmd()
	if out == nil || strings.Contains(strings.ToLower(fmt.Sprintf("%T", out)), "blink") {
		return false
	}
	switch msg := out.(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		q := false
		for _, c := range msg {
			q = drainQuits(m, c) || q
		}
		return q
	}
	_, next := m.Update(out)
	return drainQuits(m, next)
}

func on(t *testing.T, m *Model, want screen) {
	t.Helper()
	if m.scr != want {
		t.Fatalf("screen %v, want %v:\n%s", m.scr, want, m.View())
	}
}

// The whole first run by buttons alone, past every screen's [ Continue ].
func TestTheFirstRunByButtonsAlone(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), changes: &configure.Changes{Server: "DELIA-01", Database: "BDELIA",
		CreateLogin: true, Tables: 3, Statements: []string{"GRANT SELECT ON OBJECT::[dbo].[PLWO] TO [askchief];"}}}
	m := newApp(f, Options{Service: "Windows service", Elevation: "Windows will ask."})
	on(t, m, scrCode)
	press(t, m, "ACB-GOOD")
	useButton(t, m, "Continue") // check the code
	if !m.enrolled {
		t.Fatalf("not enrolled:\n%s", m.View())
	}
	useButton(t, m, "Continue")
	on(t, m, scrServer)
	press(t, m, `DELIA-01\SQLEXPRESS`)
	useButton(t, m, "Continue")
	on(t, m, scrSignin)
	pickSignin(t, m, optCreate)
	useButton(t, m, "Continue") // opens the option
	if !m.signinOpen {
		t.Fatal("not open")
	}
	press(t, m, "sa", "tab", "pw")
	useButton(t, m, "Sign in")
	on(t, m, scrDatabase)
	useButton(t, m, "Continue")
	on(t, m, scrDetected)
	useButton(t, m, "Continue")
	on(t, m, scrModules)
	useButton(t, m, "Continue")
	on(t, m, scrReview)
	useButton(t, m, "View the SQL")
	see(t, m, "GRANT SELECT ON OBJECT::[dbo].[PLWO]")
	useButton(t, m, "Save the SQL")
	if _, ok := f.saved["askchief-changes-BDELIA.sql"]; !ok {
		t.Fatalf("not saved: %v", f.saved)
	}
	useButton(t, m, "Apply") // asks first
	if len(f.applied) != 0 {
		t.Fatal("applied without asking")
	}
	see(t, m, "Apply these changes to DELIA-01?", "[ Cancel ]")
	useButton(t, m, "Cancel")
	if m.confirming || len(f.applied) != 0 {
		t.Fatal("Cancel didn't cancel")
	}
	useButton(t, m, "Apply")
	useButton(t, m, "Apply")
	if len(f.applied) != 1 {
		t.Fatalf("not applied:\n%s", m.View())
	}
	on(t, m, scrApplied)
	useButton(t, m, "Continue")
	on(t, m, scrRun)
	m.runOpt = runHere
	useButton(t, m, "Continue")
	on(t, m, scrDone)
	if !useButton(t, m, "Done") {
		t.Fatal("Done didn't end the app")
	}
}

// Back buttons do what Esc does; Done leaves a list's sub-screen.
func TestBackAndDoneButtons(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), changes: &configure.Changes{}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	m.scr = scrType
	m.laterRun = true
	useButton(t, m, "Back")
	on(t, m, scrHome)

	m.scr = scrType
	useButton(t, m, "Continue")
	on(t, m, scrServer)
	useButton(t, m, "Back") // a later run: back home, as Esc does
	on(t, m, scrHome)

	m.scr = scrType
	press(t, m, "enter", "SRV", "enter")
	on(t, m, scrSignin)
	useButton(t, m, "Back")
	on(t, m, scrServer)

	m = onModules(t, benefit())
	press(t, m, "down", "enter")
	on(t, m, scrTables)
	press(t, m, "enter")
	on(t, m, scrColumns)
	useButton(t, m, "Done")
	on(t, m, scrTables)
	useButton(t, m, "Done")
	on(t, m, scrModules)
	useButton(t, m, "Back")
	on(t, m, scrDetected)
	useButton(t, m, "Back")
	on(t, m, scrDatabase)
}

// Home: the shortcut-only actions are buttons; Remove, then Back.
func TestHomeButtons(t *testing.T) {
	m := newApp(removable(), Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service", ServiceInstalled: true})
	on(t, m, scrHome)
	useButton(t, m, "Remove the bridge")
	on(t, m, scrRemove)
	useButton(t, m, "Back")
	on(t, m, scrHome)
	if !useButton(t, m, "Quit") {
		t.Fatal("Quit didn't end the app")
	}
}

// The remove screen's Continue submits from any field.
func TestRemoveButton(t *testing.T) {
	f := &fake{}
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test"})
	press(t, m, "r")
	on(t, m, scrRemove)
	press(t, m, "wrong")
	useButton(t, m, "Continue")
	see(t, m, "Type the bridge's name, GCP Test")
}

// Found on this machine, then Windows sign-in refused: the administrator
// screen; and the look-for-databases and check-what's-in screens.
func TestFoundElevateAndCheckButtons(t *testing.T) {
	f := benefitHere()
	m := newApp(f, winOpts())
	press(t, m, "enter")
	on(t, m, scrFound)
	useButton(t, m, "Set up")
	on(t, m, scrSignin)
	signinWindows(t, m)
	on(t, m, scrElevate)
	useButton(t, m, "Back")
	on(t, m, scrSignin)

	f = fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	m = newApp(f, Options{Enrolled: true, Windows: true})
	press(t, m, "enter")
	on(t, m, scrFindLogin)
	press(t, m, "sa", "tab", "pw")
	useButton(t, m, "Look")
	if len(f.listed) == 0 || f.listed[len(f.listed)-1].AdminPassword != "pw" {
		t.Fatalf("not looked: %+v", f.listed)
	}

	f = fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	f.windowsLists = true
	f.windowsDBs = []configure.DatabaseChoice{{Name: "BDEMO", Unread: true}}
	m = newApp(f, winOpts())
	drain(m, m.Init())
	press(t, m, "enter")
	on(t, m, scrCheck)
	press(t, m, "down", "enter") // the SQL Server login's fields
	press(t, m, "sa")
	useButton(t, m, "Back")
	if m.checkFocus != 0 {
		t.Fatal("Back didn't close the fields")
	}
	press(t, m, "enter", "sa", "tab", "pw") // still on the SQL Server login
	useButton(t, m, "Sign in")
	if len(f.listed) == 0 || f.listed[len(f.listed)-1].AdminPassword != "pw" {
		t.Fatalf("not signed in: %+v", f.listed)
	}
}

// The DBA path: the review saves the script, the next screen checks.
func TestDBAButtons(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), changes: &configure.Changes{Server: "DELIA-01", Database: "BDELIA", Tables: 3}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	m.scr = scrType
	press(t, m, "enter", "SRV", "enter")
	pickSignin(t, m, optDBA)
	press(t, m, "enter", "reader", "tab", "pw", "enter", "enter", "enter", "c")
	on(t, m, scrReview)
	useButton(t, m, "Save the script")
	on(t, m, scrDBA)
	press(t, m, "dbapass")
	useButton(t, m, "Check")
	if len(f.applied) != 1 || f.applied[0].LoginPassword != "dbapass" {
		t.Fatalf("not checked: %+v", f.applied)
	}
}

// A shortcut still works while a button is chosen, and the screen gets
// the cursor back.
func TestShortcutsStillWorkOnAButton(t *testing.T) {
	m := onModules(t, benefit())
	for m.onBtn == 0 {
		press(t, m, "down")
	}
	press(t, m, "c")
	on(t, m, scrReview)
	// Nothing to fill in on the review: Apply is chosen at once.
	if m.onBtn != 1 || m.buttons()[0].label != "Apply" {
		t.Fatalf("Apply isn't chosen: %d\n%s", m.onBtn, m.View())
	}
	m = onModules(t, benefit())
	for m.onBtn == 0 {
		press(t, m, "down")
	}
	press(t, m, "up")
	if m.onBtn != 0 || !strings.Contains(m.View(), "▸") {
		t.Fatalf("↑ from the first button didn't go back to the list:\n%s", m.View())
	}
}

// The administrator screen's Continue continues as administrator; the
// removed screen's Done ends the app.
func TestElevateContinueAndRemovedDone(t *testing.T) {
	f := benefitHere()
	m := newApp(f, winOpts())
	press(t, m, "enter")
	useButton(t, m, "Set up")
	signinWindows(t, m)
	on(t, m, scrElevate)
	useButton(t, m, "Continue")
	if m.pending == nil || m.pending.Draft.Database != "BDEMO" {
		t.Fatalf("not continuing as administrator:\n%s", m.View())
	}

	m = newApp(&fake{}, Options{Enrolled: true, BridgeName: "GCP Test"})
	m.scr = scrRemoved
	if !useButton(t, m, "Done") {
		t.Fatal("Done didn't end the app")
	}
}
