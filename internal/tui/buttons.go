package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	tea "github.com/charmbracelet/bubbletea"
)

// A button at the bottom of a screen: what the screen's own shortcut does
// (Enter, Esc, c, ...), reachable with ↑↓/Tab like any other item and
// pressed with Enter, so nobody has to know the shortcuts. The shortcuts
// keep working.
type button struct {
	label string
	// key is the shortcut the button presses.
	key string
	// ready, when set, puts the screen where key does what the button says
	// (its last field focused, so Enter submits rather than moves on).
	ready func(m *Model)
}

// buttons are the current screen's buttons, in order.
func (m *Model) buttons() []button {
	cont := button{label: "Continue", key: "enter"}
	back := button{label: "Back", key: "esc"}
	switch m.scr {
	case scrCode:
		if m.newCode {
			return []button{cont, back}
		}
		return []button{cont}
	case scrNewBridge:
		return []button{{label: "Connect", key: "enter"}, {label: "Cancel", key: "esc"}}
	case scrHome:
		var bs []button
		if m.isRevoked() {
			bs = append(bs, button{label: "Enter a new setup code", key: "n"})
		}
		if m.canInstallFromHome() {
			bs = append(bs, button{label: "Install the service", key: "i"})
		}
		if m.restartService != nil {
			bs = append(bs, button{label: "Restart the service", key: "R"})
		}
		if m.stopService != nil && m.startService != nil && m.serviceState != nil {
			if m.serviceState() == "running" {
				bs = append(bs, button{label: "Stop the service", key: "t"})
			} else {
				bs = append(bs, button{label: "Start the service", key: "t"})
			}
		}
		return append(bs, button{label: "Remove the bridge", key: "r"}, button{label: "Quit", key: "q"})
	case scrType:
		if m.laterRun {
			return []button{cont, back}
		}
		return []button{cont}
	case scrFindLogin:
		return []button{{label: "Look", key: "enter", ready: func(m *Model) { m.findFocus = 2; m.focusFind() }}, back}
	case scrFound:
		return []button{{label: "Set up", key: "enter"}, back}
	case scrElevate:
		return []button{cont, back}
	case scrCheck:
		if m.checkFocus > 0 {
			return []button{{label: "Sign in", key: "enter", ready: func(m *Model) { m.checkFocus = 2; m.focusCheck() }}, back}
		}
		return []button{cont, back}
	case scrServer:
		return []button{cont, back}
	case scrSignin:
		if m.signinOpen && m.signinOpts[m.signinOpt] != optWindows {
			return []button{{label: "Sign in", key: "enter", ready: func(m *Model) { m.signinFocus = 2; m.focusSignin() }}, back}
		}
		return []button{cont, back}
	case scrDatabase, scrDetected:
		return []button{cont, back}
	case scrModules:
		return []button{{label: "Continue", key: "c"}, back}
	case scrDB:
		var bs []button
		if m.dbConn.CreatedLogin && m.dbConn.Auth == "sql" {
			bs = append(bs, button{label: "Rotate the password now", key: "p"})
		}
		return append(bs, button{label: "Remove this database", key: "x"}, back)
	case scrRemoveDB:
		return []button{
			{label: "Remove", key: "enter", ready: func(m *Model) { m.rdbFocus = 2; m.focusRemoveDB() }},
			{label: "Change nothing on the SQL Server (give me the SQL)", key: "g"},
			{label: "Cancel", key: "esc"},
		}
	case scrTables, scrColumns:
		return []button{{label: "Done", key: "esc"}}
	case scrReview:
		if m.confirming {
			return []button{{label: "Apply", key: "enter"}, {label: "Cancel", key: "esc"}}
		}
		if m.draft.Mode == "dba" && len(m.batch) == 0 {
			return []button{{label: "Save the script", key: "enter"}, {label: "View the SQL", key: "v"}, back}
		}
		return []button{{label: "Apply", key: "enter"}, {label: "View the SQL", key: "v"}, {label: "Save the SQL", key: "s"}, back}
	case scrDBA:
		return []button{{label: "Check", key: "enter"}, back}
	case scrApplied:
		return []button{cont}
	case scrRun:
		return []button{cont}
	case scrDone, scrRemoved:
		return []button{{label: "Done", key: "enter"}}
	case scrRemove:
		if m.uninstalling {
			return []button{{label: "Uninstall", key: "enter", ready: func(m *Model) { m.rmFocus = len(m.uninstallFields()); m.focusRemove() }},
				{label: "Cancel", key: "esc"}}
		}
		return []button{{label: "Continue", key: "enter", ready: func(m *Model) { m.rmFocus = len(m.removeFields()) - 1; m.focusRemove() }}, back}
	}
	return nil
}

// fieldsGoRound says, for a screen whose fields go round (Tab from the
// last back to the first), whether it is on its last one: Tab and ↓ go on
// to the buttons from there, and from any other field to the next one.
func (m *Model) fieldsGoRound() (round, last bool) {
	switch m.scr {
	case scrFindLogin:
		return true, m.findFocus == 2
	case scrRemove:
		if m.uninstalling {
			return true, m.rmFocus == len(m.uninstallFields())
		}
		return true, m.rmFocus == len(m.removeFields())-1
	case scrServer:
		return true, m.serverFocus == 1
	case scrDBA:
		return true, m.dbaFocus != 1
	}
	return false, false
}

func buttonLabels(bs []button) string {
	var l []string
	for _, b := range bs {
		l = append(l, b.label)
	}
	return strings.Join(l, "|")
}

// buttonKey handles a key with the buttons in mind: on a button, ←↑/→↓/Tab
// move between them (up from the first goes back to the screen), Enter or
// Space presses it, and any other key goes to the screen. On the screen,
// Tab from a list, or ↓/Tab with nowhere further to go, moves to the first
// button.
func (m *Model) buttonKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	bs := m.buttons()
	s := k.String()
	if m.onBtn > 0 && m.onBtn <= len(bs) {
		switch s {
		case "up", "left", "shift+tab":
			if m.onBtn == 1 && m.primary() == 1 {
				// Nothing above the buttons to go back to.
				return m, nil
			}
			m.onBtn--
			m.refocus()
			return m, nil
		case "down", "right", "tab":
			m.onBtn = min(len(bs), m.onBtn+1)
			return m, nil
		case "enter", " ":
			at, scr, labels := m.onBtn, m.scr, buttonLabels(bs)
			b := bs[at-1]
			m.onBtn = 0
			if b.ready != nil {
				b.ready(m)
			}
			next, cmd := m.key(keyOf(b.key))
			if m.onBtn == 0 && m.scr == scr && buttonLabels(m.buttons()) == labels && !m.typing() {
				// Still here (View the SQL, a refusal): the button stays chosen.
				m.onBtn = at
			}
			return next, cmd
		}
		m.onBtn = 0
		m.refocus()
		next, cmd := m.key(k)
		if m.onBtn == 0 {
			m.onBtn = m.primary()
		}
		return next, cmd
	}
	m.onBtn = 0
	if len(bs) == 0 || (s != "down" && s != "tab") {
		return m.key(k)
	}
	// Tab on a list (nothing being typed) goes straight to the buttons,
	// keeping what is chosen: Continue then goes on with it.
	if s == "tab" && !m.typing() {
		m.onBtn = 1
		return m, nil
	}
	if round, last := m.fieldsGoRound(); round {
		if !last {
			return m.key(k)
		}
		m.onBtn = 1
		m.blurAll()
		return m, nil
	}
	before := m.where()
	next, cmd := m.key(k)
	if m.where() == before {
		m.onBtn = 1
		m.blurAll()
	}
	return next, cmd
}

// where is what ↓/Tab can change on a screen: the screen, what it shows
// (its list cursors) and which field has the typing cursor, which a field
// without colour doesn't show.
func (m *Model) where() string {
	return fmt.Sprint(m.scr, m.signinFocus, m.checkFocus, m.dbaFocus, m.findFocus, m.rmFocus, m.serverFocus, m.signinOpen) + m.View()
}

// typing says whether the screen is in one of its fields (its typing
// cursor there) rather than on a list.
func (m *Model) typing() bool {
	switch m.scr {
	case scrCode:
		return !m.enrolled
	case scrRemove:
		return !(m.uninstalling && m.rmFocus == 0)
	case scrFindLogin, scrServer, scrDBA:
		return true
	case scrSignin:
		return m.signinOpen && m.signinOpts[m.signinOpt] != optWindows
	case scrCheck:
		return m.checkFocus > 0
	case scrDatabase:
		return m.dbOther
	case scrRemoveDB:
		return true
	}
	return false
}

// blurAll takes the typing cursor out of the screen's fields while a
// button is chosen (the fields stay where they are).
func (m *Model) blurAll() {
	for _, f := range m.inputs() {
		f.Blur()
	}
}

// refocus gives the screen its typing cursor back.
func (m *Model) refocus() {
	if m.onBtn > 0 {
		return
	}
	switch m.scr {
	case scrCode:
		m.code.Focus()
	case scrFindLogin:
		m.focusFind()
	case scrRemove:
		m.focusRemove()
	case scrServer:
		m.focusServer()
	case scrSignin:
		m.focusSignin()
	case scrCheck:
		m.focusCheck()
	case scrRemoveDB:
		m.focusRemoveDB()
	case scrDBA:
		if m.dbaFocus == 1 {
			m.dbaLogin.Focus()
		} else if m.dbaFocus == 2 {
			m.dbaPass.Focus()
		}
	}
}

// keyOf is the key a shortcut names.
func keyOf(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// primary is where the cursor starts on a screen: its first button when
// there is nothing else on it to choose or fill in (Enter then goes on at
// once), else the screen itself.
func (m *Model) primary() int {
	switch m.scr {
	case scrApplied, scrDone, scrRemoved, scrDetected, scrReview, scrNewBridge:
	case scrCode:
		if !m.enrolled {
			return 0
		}
	default:
		return 0
	}
	if len(m.buttons()) == 0 {
		return 0
	}
	return 1
}

// confirmBox is the review's "Apply these changes?" box, with its own
// buttons, once Apply was pressed: a plain box, nothing alarming.
func (m *Model) confirmBox(server string) string {
	if !m.confirming {
		return ""
	}
	q := "Apply these changes to the SQL Server?"
	if server != "" {
		q = "Apply these changes to " + server + "?"
	}
	box := lipgloss.NewStyle().Border(lipgloss.NormalBorder()).Padding(0, 2).
		Render(q + "\n\n" + strings.TrimPrefix(m.buttonRow(), "  "))
	return "\n\n" + markPinned + indent(box, 2)
}

// viewButtons draws the buttons on one line, below the screen (the
// review's confirmation draws its own in its box). The chosen one is only
// coloured: choosing never moves anything.
func (m *Model) viewButtons() string {
	if m.confirming && m.scr == scrReview {
		return ""
	}
	if row := m.buttonRow(); row != "" {
		return markPinned + row
	}
	return ""
}

func (m *Model) buttonRow() string {
	bs := m.buttons()
	if len(bs) == 0 {
		return ""
	}
	var parts []string
	for i, b := range bs {
		t := "[ " + b.label + " ]"
		if m.onBtn == i+1 {
			t = sCursor.Render(t)
		}
		parts = append(parts, t)
	}
	return "  " + strings.Join(parts, "  ")
}
