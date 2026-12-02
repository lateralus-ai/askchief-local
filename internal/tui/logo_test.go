package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

func homeAt(t *testing.T, height int) (*Model, []string) {
	t.Helper()
	f := &fake{conns: []configure.Summary{{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Product: "Benefit ERP", Objects: 87}}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", OrgName: "Lateralus"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: height})
	return m, strings.Split(ansi.Strip(m.View()), "\n")
}

// From 30 lines: the big mark, the names beside its middle.
func TestHomeShowsTheBigMark(t *testing.T) {
	_, lines := homeAt(t, 30)
	got := strings.Join(lines[:12], "\n")
	want := strings.Join([]string{
		`   ████████████████`,
		``,
		`         ▄▄▄▄`,
		`        ▄████▄`,
		`       ▄██▀▀██▄        Ask Chief bridge`,
		`       ██▀  ▀██        GCP Test`,
		`      ███    ███       Lateralus`,
		`     ▄██  ▄▄  ██▄`,
		`    ▄██▀▄████▄▀██▄`,
		`    █████▀  ▀█████`,
		`   ████▀      ▀████`,
		`  ▄██▀          ▀██▄`,
	}, "\n")
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// From 20 to 29 lines: the small mark.
func TestHomeShowsTheSmallMark(t *testing.T) {
	_, lines := homeAt(t, 29)
	got := strings.Join(lines[:6], "\n")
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
}

// Under 20 lines: the plain title, so the buttons stay visible; and the
// mark is on Home and the welcome alone.
func TestTheMarkOnlyWhereThereIsRoom(t *testing.T) {
	m, lines := homeAt(t, 19)
	v := strings.Join(lines, "\n")
	if strings.Contains(v, `/\`) || strings.Contains(v, "█") || !strings.HasPrefix(v, " Ask Chief bridge · GCP Test") || !strings.Contains(v, "[ Quit ]") {
		t.Fatalf("small terminal:\n%s", v)
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	press(t, m, "enter")
	if v := ansi.Strip(m.View()); strings.Contains(v, "█") || strings.Contains(v, `/_/`) {
		t.Fatalf("the mark on another screen:\n%s", v)
	}
}

// The setup code's welcome shows it too.
func TestTheWelcomeShowsTheMark(t *testing.T) {
	m := newApp(&fake{}, Options{})
	on(t, m, scrCode)
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "▄██▀          ▀██▄") || !strings.Contains(v, "Ask Chief bridge") || !strings.Contains(v, "setup") {
		t.Fatalf("welcome:\n%s", v)
	}
}
