package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// The mark on Home: the bar, the A with its up-chevron, and the names
// beside it.
func TestHomeShowsTheMark(t *testing.T) {
	f := &fake{conns: []configure.Summary{{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Product: "Benefit ERP", Objects: 87}}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", OrgName: "Lateralus"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	got := strings.Join(strings.Split(ansi.Strip(m.View()), "\n")[:6], "\n")
	want := strings.Join([]string{
		`   ________`,
		`      /\       Ask Chief bridge`,
		`     /  \      GCP Test`,
		`    / /\ \     Lateralus`,
		`   / /  \ \`,
		`  /_/    \_\`,
	}, "\n")
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// Under 20 lines: the plain title, so the buttons stay visible.
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 19})
	v := ansi.Strip(m.View())
	if strings.Contains(v, `/\`) || !strings.HasPrefix(v, " Ask Chief bridge · GCP Test") || !strings.Contains(v, "[ Quit ]") {
		t.Fatalf("small terminal:\n%s", v)
	}
	// Not on other screens.
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	press(t, m, "enter")
	if strings.Contains(ansi.Strip(m.View()), `/_/`) {
		t.Fatalf("the mark on another screen:\n%s", m.View())
	}
}

// The setup code's welcome shows it too.
func TestTheWelcomeShowsTheMark(t *testing.T) {
	m := newApp(&fake{}, Options{})
	on(t, m, scrCode)
	v := ansi.Strip(m.View())
	if !strings.Contains(v, `  /_/    \_\`) || !strings.Contains(v, "Ask Chief bridge") || !strings.Contains(v, "setup") {
		t.Fatalf("welcome:\n%s", v)
	}
}
