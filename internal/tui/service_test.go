package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func serviceOps(state string) (*ServiceOps, *[]string) {
	var did []string
	return &ServiceOps{
		Name:   "Office server",
		State:  func() (string, error) { return state, nil },
		Status: func() (Status, bool) { return Status{Online: true, Version: "v0.5.3"}, true },
		Change: func() (bool, error) { did = append(did, "change"); return true, nil },
		Restart: func() error {
			did = append(did, "restart")
			return nil
		},
		Uninstall: func() error { did = append(did, "uninstall"); return ErrDeclined },
	}, &did
}

// pressOn moves to the button and presses it; it says whether that ended
// Home.
func pressOn(t *testing.T, h *ServiceHome, i int) bool {
	t.Helper()
	for h.cursor < i {
		h.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	for h.cursor > i {
		h.Update(tea.KeyMsg{Type: tea.KeyUp})
	}
	_, cmd := h.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd != nil && cmd() == tea.Quit()
}

func TestTheInstalledBridgesHome(t *testing.T) {
	ops, _ := serviceOps("running")
	h := NewServiceHome(*ops)
	v := h.View()
	for _, want := range []string{"Office server", "✓ running", "✓ connected · v0.5.3", "[ Change what Ask Chief may read ]"} {
		if !strings.Contains(v, want) {
			t.Fatalf("lacks %q:\n%s", want, v)
		}
	}
	if h.cursor != 0 {
		t.Fatal("Change isn't chosen first")
	}
	// The administrator prompt declined: said, and Home stays.
	h.Update(serviceDoneMsg{action: "uninstall", err: ErrDeclined})
	if !strings.Contains(h.View(), "declined: nothing was changed") {
		t.Fatalf("not said:\n%s", h.View())
	}
	// Restarted, then Exit ends it.
	h.Update(serviceDoneMsg{action: "restart"})
	if !strings.Contains(h.View(), "Restarted.") {
		t.Fatalf("not said:\n%s", h.View())
	}
	if !pressOn(t, h, 3) {
		t.Fatal("Exit didn't end Home")
	}
	// Change opened in its own window: this one ends.
	h = NewServiceHome(*ops)
	if _, cmd := h.Update(serviceDoneMsg{action: "change", quit: true}); cmd == nil || cmd() != tea.Quit() {
		t.Fatal("didn't end after the administrator window opened")
	}
}

// From this window the status can't be read: said so.
func TestTheInstalledBridgesHomeWithoutItsFiles(t *testing.T) {
	ops, _ := serviceOps("stopped")
	ops.Name = ""
	ops.Status = func() (Status, bool) { return Status{}, false }
	v := NewServiceHome(*ops).View()
	for _, want := range []string{"stopped", "the details need an administrator"} {
		if !strings.Contains(v, want) {
			t.Fatalf("lacks %q:\n%s", want, v)
		}
	}
}
