package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// bridgeLogins are the databases whose SQL Server login is the bridge's
// own (configure.OwnLogin): the ones the setup created, and the Windows
// sign-in's.
func (m *Model) bridgeLogins() []configure.Summary {
	var out []configure.Summary
	for _, c := range m.be.Connections() {
		if c.CreatedLogin || c.Auth == "windows" {
			out = append(out, c)
		}
	}
	return out
}

// loginName is the login a database signs in with.
func loginName(c configure.Summary) string {
	if c.Auth == "windows" || c.Login == "" {
		return configure.WindowsServiceAccount
	}
	return c.Login
}

// uninstallFields are the administrator's sign-in, shown when the logins
// are to be removed too (focus 1 and 2; 0 is the choice).
func (m *Model) uninstallFields() []*textinput.Model {
	if m.dropLogins && len(m.bridgeLogins()) > 0 {
		return []*textinput.Model{&m.rmAdminUser, &m.rmAdminPass}
	}
	return nil
}

func (m *Model) focusUninstall() {
	for i, f := range m.uninstallFields() {
		if i+1 == m.rmFocus {
			f.Focus()
		} else {
			f.Blur()
		}
	}
	if m.rmFocus == 0 {
		m.rmAdminUser.Blur()
		m.rmAdminPass.Blur()
	}
}

func (m *Model) uninstallKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	fields := m.uninstallFields()
	last := len(fields)
	switch k.String() {
	case "esc":
		return m, tea.Quit // Cancel: nothing is touched
	case "up", "shift+tab":
		m.rmFocus = max(0, m.rmFocus-1)
		m.focusUninstall()
		return m, nil
	case "down", "tab":
		m.rmFocus = min(last, m.rmFocus+1)
		m.focusUninstall()
		return m, nil
	case " ":
		if m.rmFocus == 0 {
			m.dropLogins = !m.dropLogins
			m.err = ""
			return m, nil
		}
	case "enter":
		if m.rmFocus < last {
			m.rmFocus++
			m.focusUninstall()
			return m, nil
		}
		if len(fields) > 0 && !m.windows && strings.TrimSpace(m.rmAdminUser.Value()) == "" {
			m.err = "Enter the SQL Server administrator login, or untick removing the logins."
			return m, nil
		}
		m.err = ""
		var logins []configure.Summary
		if len(fields) > 0 {
			logins = m.bridgeLogins()
		}
		return m, m.removeGo(logins)
	}
	if m.rmFocus >= 1 && m.rmFocus <= last {
		f := fields[m.rmFocus-1]
		var cmd tea.Cmd
		*f, cmd = f.Update(k)
		m.err = ""
		return m, cmd
	}
	return m, nil
}

func (m *Model) viewUninstall() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Uninstall the Ask Chief bridge") + "\n\n")
	b.WriteString("  This will:\n")
	if m.serviceInstalled {
		b.WriteString("    • stop and uninstall the service\n")
	}
	b.WriteString("    • tell Ask Chief to revoke this bridge\n")
	b.WriteString("    • delete the program, its settings and its entry in Apps\n\n")
	box := "[ ]"
	if m.dropLogins {
		box = "[x]"
	}
	b.WriteString(m.item(m.rmFocus == 0, box+" Also remove the bridge's SQL Server logins and permissions") + "\n")
	logins := m.bridgeLogins()
	switch {
	case !m.dropLogins:
		b.WriteString("        " + sDim.Render("They stay as they are: a DBA can remove them later.") + "\n")
	case len(logins) == 0:
		b.WriteString("        " + sDim.Render("The setup made none: the logins it uses are left alone.") + "\n")
	default:
		for _, c := range logins {
			b.WriteString("        " + sDim.Render(fmt.Sprintf("%s on %s, with its permissions", loginName(c), c.Server)) + "\n")
		}
		who := "Sign in to the SQL Server as an administrator"
		if m.windows {
			who += " (leave the login empty to use your Windows account)"
		}
		b.WriteString("\n" + indent(wrap(who+":", m.textWidth()-4), 2) + "\n")
		b.WriteString(field("Admin login", m.rmAdminUser.View(), m.rmFocus == 1) + "\n")
		b.WriteString(field("Password", m.rmAdminPass.View(), m.rmFocus == 2))
	}
	return strings.TrimRight(b.String(), "\n")
}
