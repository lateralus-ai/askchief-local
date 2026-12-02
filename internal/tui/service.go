package tui

import (
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// ServiceOps is what the installed bridge's Home can see and do from an
// ordinary window. Changing it needs an administrator: each action starts
// this program elevated (Windows asks, sudo asks), and reports ErrDeclined
// when that was declined.
type ServiceOps struct {
	// Name is the bridge's name, "" when its configuration can't be read
	// from this window.
	Name string
	// State is the service's: "running", "stopped", "pending" ("" or an
	// error when it can't be told).
	State func() (string, error)
	// Status is the running bridge's link to Ask Chief; false when its
	// status file can't be read from this window.
	Status func() (Status, bool)
	// Change opens the setup on the service's configuration as an
	// administrator. done: it runs in a window of its own and this one
	// ends.
	Change func() (done bool, err error)
	// Restart restarts the service; Uninstall removes it (each as an
	// administrator, waited for).
	Restart   func() error
	Uninstall func() error
}

// ServiceHome is the first screen when the bridge is installed as a
// service: what it is and does, and what can be done with it. It never asks
// for a setup code.
type ServiceHome struct {
	ops    ServiceOps
	cursor int
	state  string
	stErr  error
	status Status
	known  bool
	note   string
	failed bool
	width  int
	height int
	gone   bool
}

// NewServiceHome makes the installed bridge's Home.
func NewServiceHome(ops ServiceOps) *ServiceHome {
	h := &ServiceHome{ops: ops}
	h.refresh()
	return h
}

func (h *ServiceHome) refresh() {
	h.state, h.stErr = h.ops.State()
	h.status, h.known = Status{}, false
	if h.ops.Status != nil {
		h.status, h.known = h.ops.Status()
	}
}

var serviceButtons = []string{"Change what Ask Chief may read", "Restart the service", "Uninstall", "Exit"}

func (h *ServiceHome) Init() tea.Cmd { return nil }

type serviceDoneMsg struct {
	action string
	err    error
	quit   bool
}

func (h *ServiceHome) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		h.width, h.height = msg.Width, msg.Height
	case serviceDoneMsg:
		if msg.quit && msg.err == nil {
			return h, tea.Quit
		}
		h.refresh()
		h.failed = msg.err != nil
		switch {
		case errors.Is(msg.err, ErrDeclined):
			h.note = "The administrator prompt was declined: nothing was changed."
		case msg.err != nil:
			h.note = msg.err.Error()
		case msg.action == "restart":
			h.note = "Restarted."
		case msg.action == "uninstall" && h.state == "":
			h.note = "Uninstalled."
			h.gone = true
		default:
			h.note = ""
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q", "esc":
			return h, tea.Quit
		case "up", "left", "shift+tab":
			h.cursor = max(0, h.cursor-1)
		case "down", "right", "tab":
			h.cursor = min(len(serviceButtons)-1, h.cursor+1)
		case "enter", " ":
			return h.press()
		}
	}
	return h, nil
}

func (h *ServiceHome) press() (tea.Model, tea.Cmd) {
	if h.gone && h.cursor != 3 {
		return h, nil
	}
	run := func(action string, f func() (bool, error)) tea.Cmd {
		var quit bool
		return tea.Exec(execFunc(func() error {
			var err error
			quit, err = f()
			return err
		}), func(err error) tea.Msg { return serviceDoneMsg{action, err, quit} })
	}
	switch h.cursor {
	case 0:
		return h, run("change", h.ops.Change)
	case 1:
		return h, run("restart", func() (bool, error) { return false, h.ops.Restart() })
	case 2:
		return h, run("uninstall", func() (bool, error) { return false, h.ops.Uninstall() })
	}
	return h, tea.Quit
}

func (h *ServiceHome) View() string {
	var b strings.Builder
	name := "Ask Chief bridge"
	if h.ops.Name != "" {
		name += " · " + h.ops.Name
	}
	b.WriteString(" " + sHeader.Render(name) + "\n\n")
	b.WriteString("  This bridge is installed as a service on this server.\n\n")
	service := ""
	switch {
	case h.stErr != nil:
		service = sDim.Render("can't be told from this window: " + h.stErr.Error())
	case h.state == "running":
		service = sOK.Render("✓ running")
	case h.state == "":
		service = "not installed"
	default:
		service = h.state
	}
	b.WriteString(field("Service", service, false) + "\n")
	link := sDim.Render("the details need an administrator (Change what Ask Chief may read shows them)")
	if h.known {
		switch st := h.status; {
		case st.Online:
			link = sOK.Render("✓ connected")
		case st.Revoked:
			link = sErr.Render("✗ revoked in Ask Chief")
		case st.Reason != "":
			link = "not connected: " + st.Reason
		default:
			link = "not connected"
		}
		if h.status.Version != "" {
			link += sDim.Render(" · " + h.status.Version)
		}
	}
	b.WriteString(field("Ask Chief", link, false) + "\n")
	if h.note != "" {
		style := sOK
		if h.failed {
			style = sErr
		}
		b.WriteString("\n  " + style.Render(wrap(h.note, 74)) + "\n")
	}
	b.WriteString("\n")
	var parts []string
	for i, l := range serviceButtons {
		t := "[ " + l + " ]"
		if i == h.cursor {
			t = sCursor.Render(t)
		}
		parts = append(parts, t)
	}
	// One button a line: four side by side don't fit a narrow window.
	b.WriteString("  " + strings.Join(parts, "\n  ") + "\n\n")
	b.WriteString(sKeyHelp.Render(" ↑↓ choose · Enter press · Esc exit"))
	return b.String() + "\n"
}
