package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// toCheck: a database seen on this machine whose inside couldn't be read,
// so what it is isn't known: sign in to check it.
func (m *Model) toCheck(f foundDB, back screen) {
	m.scr, m.err, m.errRaw = scrCheck, "", ""
	m.checkDB, m.checkBack, m.checkOpt = f, back, 0
	m.server.SetValue(f.Server)
	m.checkFocus = 0
	m.focusCheck()
}

func (m *Model) checkOpts() []string { return []string{"admin", "back"} }

func (m *Model) focusCheck() {
	m.adminUser.Blur()
	m.adminPass.Blur()
	switch m.checkFocus {
	case 1:
		m.adminUser.Focus()
	case 2:
		m.adminPass.Focus()
	}
}

func (m *Model) checkKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	opts := m.checkOpts()
	opt := opts[m.checkOpt]
	// The options first; the SQL Server login's fields open as a sub-step
	// only on Enter, so moving the cursor never changes the layout.
	if m.checkFocus == 0 {
		switch k.String() {
		case "esc":
			m.err = ""
			m.scr = m.checkBack
		case "up", "shift+tab":
			if m.checkOpt > 0 {
				m.checkOpt--
			}
		case "down", "tab":
			if m.checkOpt < len(opts)-1 {
				m.checkOpt++
			}
		case "enter":
			switch opt {
			case "back":
				m.err = ""
				m.scr = m.checkBack
			case "admin":
				m.checkFocus = 1
				m.focusCheck()
			}
		}
		return m, nil
	}
	switch k.String() {
	case "esc":
		m.err = ""
		m.checkFocus = 0
		m.focusCheck()
		return m, nil
	case "up", "shift+tab":
		if m.checkFocus > 1 {
			m.checkFocus--
		}
		m.focusCheck()
		return m, nil
	case "down", "tab":
		if m.checkFocus < 2 {
			m.checkFocus++
		}
		m.focusCheck()
		return m, nil
	case "enter":
		if m.checkFocus < 2 {
			m.checkFocus++
			m.focusCheck()
			return m, nil
		}
		user := strings.TrimSpace(m.adminUser.Value())
		if user == "" {
			m.err = "Enter an administrator login and its password."
			return m, nil
		}
		m.keepAdmin = true
		srv := m.checkDB.Server
		m.busy, m.err = "Checking what's in "+m.checkDB.Database+"…", ""
		return m, m.scan([]string{srv}, configure.Draft{Auth: "sql", Mode: "create", AdminUser: user, AdminPassword: m.adminPass.Value()}, false, false)
	}
	var cmd tea.Cmd
	switch m.checkFocus {
	case 1:
		m.adminUser, cmd = m.adminUser.Update(k)
	case 2:
		m.adminPass, cmd = m.adminPass.Update(k)
	}
	m.err = ""
	return m, cmd
}

func (m *Model) viewCheck() string {
	f := m.checkDB
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Check what's in "+f.Database) + "\n\n")
	why := f.Database + " on " + f.Server + " can be seen, but not read inside, so what it is isn't known yet."
	b.WriteString(indent(wrap(why, m.textWidth()-4), 2) + "\n\n")
	for i, o := range m.checkOpts() {
		on := i == m.checkOpt
		switch o {
		case "admin":
			b.WriteString(m.item(on, fmt.Sprintf("%-32s %s", "Sign in with a SQL Server login", sDim.Render("an administrator; used for this setup, never saved"))) + "\n")
			if on && m.checkFocus > 0 {
				b.WriteString(field("  Admin login", m.adminUser.View(), m.checkFocus == 1) + "\n")
				b.WriteString(field("  Password", m.adminPass.View(), m.checkFocus == 2) + "\n")
			}
		case "back":
			b.WriteString(m.item(on, "Back"))
		}
	}
	return b.String()
}
