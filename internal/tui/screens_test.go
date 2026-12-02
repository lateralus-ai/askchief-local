package tui

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// inColour renders in true colour on a dark terminal while the test runs.
func inColour(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
}

// amber is the warning colour, light and dark.
var amber = []string{"251;191;36", "180;83;9"}

func onModules(t *testing.T, insp *configure.Inspection) *Model {
	t.Helper()
	f := &fake{inspection: insp, changes: &configure.Changes{}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	m.scr = scrDetected
	m.insp = f.inspection
	m.rows = append([]configure.Row(nil), f.inspection.Rows...)
	press(t, m, "enter")
	if m.scr != scrModules {
		t.Fatalf("screen %v", m.scr)
	}
	return m
}

func noWarning(t *testing.T, m *Model, reason string) {
	t.Helper()
	v := m.View()
	if strings.Contains(v, "⚠") {
		t.Fatalf("a warning sign:\n%s", v)
	}
	for _, a := range amber {
		if strings.Contains(v, a) {
			t.Fatalf("warning colour:\n%q", v)
		}
	}
	// Dim, as the "partial: …" notes are (a column's padding may follow).
	if !strings.Contains(v, "\x1b[2m"+reason) {
		t.Fatalf("%q isn't plain dim text:\n%q", reason, v)
	}
}

// A module or table the catalog marks sensitive says why in plain dim text,
// as a partial one says what it leaves out: no warning sign, no colour.
func TestSensitiveReasonsArePlainText(t *testing.T) {
	inColour(t)
	m := onModules(t, benefit())
	noWarning(t, m, "salaries and bank accounts")
	press(t, m, "down", "down", "enter") // Payroll's tables
	if m.scr != scrTables {
		t.Fatalf("screen %v", m.scr)
	}
	noWarning(t, m, "salaries and bank accounts")
	press(t, m, "esc", "up", "enter", "enter") // Crew → CWCREW's columns
	if m.scr != scrColumns {
		t.Fatalf("screen %v", m.scr)
	}
	noWarning(t, m, "identity document")
}

func longInspection() (*configure.Inspection, string) {
	long := "Files attached to records across the system: certificates, class reports, invoices, " +
		"photos of defects and the scanned forms crews send ashore, read only when a question needs one"
	insp := benefit()
	insp.Modules = append(insp.Modules, configure.Module{ID: "attachments", Name: "Attachments", Description: long})
	insp.Rows = append(insp.Rows, configure.Row{Key: "dbo.ATTACH", Name: "ATTACH", Kind: "table", Module: "attachments",
		Read: true, Purpose: long, Columns: []configure.Column{{Name: "ID", Ticked: true}}})
	return insp, long
}

// fits checks that no line is wider than the terminal and that the long
// text is all there, its later lines starting at its first line's column.
func fits(t *testing.T, m *Model, width int, long string) {
	t.Helper()
	v := m.View()
	lines := strings.Split(v, "\n")
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > width-1 {
			t.Fatalf("a line of %d columns at width %d:\n%s", w, width, v)
		}
	}
	// The words in order (the Write column sits beside the first line).
	if !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(v, "[ ] Write", "")), " "), long) {
		t.Fatalf("the description is cut:\n%s", v)
	}
	first := strings.Fields(long)[0]
	at := -1
	for i, l := range lines {
		if c := strings.Index(l, first+" "); c >= 0 && strings.Contains(l, "Files attached") {
			at = lipgloss.Width(l[:c])
			next := lines[i+1]
			if lipgloss.Width(next)-lipgloss.Width(strings.TrimLeft(next, " ")) != at {
				t.Fatalf("the next line isn't under the description (column %d):\n%s", at, v)
			}
			return
		}
	}
	t.Fatalf("no description line:\n%s", v)
}

// A long description wraps within its column to the terminal's width, on
// the modules screen and on the tables screen.
func TestLongDescriptionsWrapUnderThemselves(t *testing.T) {
	insp, long := longInspection()
	m := onModules(t, insp)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	fits(t, m, 90, long)
	for m.modules()[m.modCursor].ID != "attachments" {
		press(t, m, "down")
	}
	press(t, m, "enter")
	if m.scr != scrTables {
		t.Fatalf("screen %v", m.scr)
	}
	fits(t, m, 90, long)
	if !strings.Contains(m.View(), "[ ] Write") {
		t.Fatalf("Write moved:\n%s", m.View())
	}
}

// Every frame fits the terminal: a wider line is wrapped, a taller frame
// loses its last body lines and keeps the keys.
func TestAFrameFitsTheTerminal(t *testing.T) {
	insp, _ := longInspection()
	m := onModules(t, insp)
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 12})
	v := strings.TrimSuffix(m.View(), "\n")
	lines := strings.Split(v, "\n")
	if len(lines) > 11 {
		t.Fatalf("%d lines in a terminal 12 tall:\n%s", len(lines), v)
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > 49 {
			t.Fatalf("too wide: %q", l)
		}
	}
	if !strings.Contains(lines[len(lines)-1], "Esc back") {
		t.Fatalf("the keys are gone:\n%s", v)
	}
}

// Every change of screen clears the terminal before drawing the next one.
func TestAChangeOfScreenClearsTheTerminal(t *testing.T) {
	m := onModules(t, benefit())
	_, cmd := m.Update(keyOf("c"))
	if m.scr != scrReview || !clears(cmd) {
		t.Fatalf("screen %v, cleared %v", m.scr, clears(cmd))
	}
	_, cmd = m.Update(keyOf("v"))
	if clears(cmd) {
		t.Fatal("cleared without a change of screen")
	}
}

func clears(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, c := range b {
			if clears(c) {
				return true
			}
		}
		return false
	}
	return msg == tea.ClearScreen()
}

// watched is a terminal's output, telling when some text has been drawn.
type watched struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	want string
	seen chan struct{}
}

func (w *watched) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	if w.want != "" && strings.Contains(ansi.Strip(w.buf.String()), w.want) {
		w.want = ""
		close(w.seen)
	}
	return n, err
}

func (w *watched) await(text string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.want, w.seen = text, make(chan struct{})
	if strings.Contains(ansi.Strip(w.buf.String()), text) {
		w.want = ""
		close(w.seen)
	}
	return w.seen
}

func (w *watched) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// The Windows report: from "How the bridge reads BDEMO" (taller) to "What
// Ask Chief may read", lines of the first screen stayed at the top. Run
// the real program: everything drawn after the last clear is the second
// screen alone.
func TestTheNextScreenLeavesNothingOfATallerOne(t *testing.T) {
	f := fastFake(configure.DatabaseChoice{Name: "BDEMO", Product: "Benefit ERP"})
	f.windowsLists = true
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server", Windows: true})
	press(t, m, "enter", "enter") // Home → found → set it up
	pickSignin(t, m, optCreate)
	press(t, m, "enter")
	if !strings.Contains(m.View(), "How the bridge reads BDEMO") {
		t.Fatalf("not on the sign-in:\n%s", m.View())
	}
	out := &watched{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(out), tea.WithContext(ctx), tea.WithoutSignalHandler())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.Run()
	}()
	p.Send(tea.WindowSizeMsg{Width: 100, Height: 40})
	<-out.await("confirm on the review screen")
	for _, k := range []string{"sa", "tab", "pw", "enter"} {
		p.Send(keyMsg(k))
	}
	<-out.await("What Ask Chief may read")
	p.Quit()
	<-done
	all := out.String()
	clear := strings.LastIndex(all, ansi.EraseEntireScreen)
	if clear < 0 {
		t.Fatalf("never cleared:\n%q", all)
	}
	after := ansi.Strip(all[clear:])
	for _, gone := range []string{"How the bridge reads BDEMO", "confirm on the review screen", "CHANGES your SQL Server"} {
		if strings.Contains(after, gone) {
			t.Fatalf("%q is still on the terminal:\n%s", gone, after)
		}
	}
	if !strings.Contains(after, "What Ask Chief may read") {
		t.Fatalf("the next screen isn't drawn after the clear:\n%s", after)
	}
}

func keyMsg(k string) tea.KeyMsg {
	switch k {
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	}
	return keyOf(k)
}

// A message shown (an error) or a new size draws the screen again whole:
// a Windows console drew the whole Home twice when an error appeared.
func TestAnErrorOrANewSizeRedrawsTheScreenWhole(t *testing.T) {
	m := newApp(&fake{}, Options{Enrolled: true})
	m.scr = scrType
	press(t, m, "enter") // the server's screen
	_, cmd := m.Update(keyOf("enter"))
	if m.err == "" || !clears(cmd) {
		t.Fatalf("error %q, cleared %v", m.err, clears(cmd))
	}
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: 90, Height: 30}); !clears(cmd) {
		t.Fatal("a new size didn't clear")
	}
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}); !clears(cmd) {
		t.Fatal("the error going didn't clear")
	}
}

// The app runs on the alternate screen; what it ended on is printed after.
func TestTheAppRunsOnTheAlternateScreen(t *testing.T) {
	m := newApp(&fake{inspection: benefit()}, Options{Enrolled: true, BridgeName: "Office server"})
	out := &watched{}
	p := tea.NewProgram(m, ProgramOptions(tea.WithInput(nil), tea.WithOutput(out), tea.WithoutSignalHandler())...)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = p.Run() }()
	<-out.await("Databases this bridge reads")
	p.Quit()
	<-done
	if !strings.Contains(out.String(), ansi.SetAltScreenSaveCursorMode) {
		t.Fatalf("not on the alternate screen: %q", out.String())
	}
	if m.Summary() != "" {
		t.Fatalf("Home left a summary: %q", m.Summary())
	}
	f := &fake{inspection: benefit()}
	m = appliedApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	m.scr = scrDone
	sum := m.Summary()
	if !strings.Contains(sum, "All set") || strings.Contains(sum, "[ Done ]") || strings.Contains(sum, "Enter exit") {
		t.Fatalf("summary %q", sum)
	}
}

// With the catalog's pretick_rest, the other tables are shared too: the
// modules screen no longer says Ask Chief doesn't use them, and names why
// the excluded ones are left unticked.
func TestOtherTablesPreticked(t *testing.T) {
	in := benefit()
	in.Rows = append(in.Rows,
		configure.Row{Key: "dbo.STOCK", Name: "STOCK", Kind: "table", Module: "other", Read: true},
		configure.Row{Key: "dbo.USRLIST", Name: "USRLIST", Kind: "table", Module: "other", Sensitive: "user accounts"},
	)
	m := onModules(t, in)
	see(t, m, "[~] Everything else", "3 other tables", "left unticked: user accounts", "4 of 7 tables shared")
	if strings.Contains(m.View(), "Ask Chief doesn't use") {
		t.Fatalf("still says unused:\n%s", m.View())
	}
}
