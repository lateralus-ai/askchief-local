package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// A revoked bridge given a new setup code (Home's "Enter a new setup
// code"): it enrolls as the bridge the code is for and keeps its databases,
// logins and table choices. Before it connects again, the admin sees what it
// will share and confirms; nothing is saved until then.

// isRevoked: Ask Chief refused this bridge's credential, as a call here or
// the running bridge's status found.
func (m *Model) isRevoked() bool {
	return m.revoked.Load() || m.be.Status().Revoked
}

func (m *Model) toNewCode() {
	m.err, m.errRaw, m.notice = "", "", ""
	m.newCode, m.newBridge, m.enrolled = true, nil, false
	m.code.SetValue("")
	m.code.Focus()
	m.scr = scrCode
}

func (m *Model) newCodeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.backHome("")
		return m, nil
	case "enter":
		m.busy, m.err = "Checking the code with Ask Chief…", ""
		code := m.code.Value()
		return m, func() tea.Msg {
			e, err := m.be.Reenroll(m.ctx, code)
			return reenrolledMsg{e, err}
		}
	}
	var cmd tea.Cmd
	m.code, cmd = m.code.Update(k)
	m.err = ""
	return m, cmd
}

// backHome leaves the new code unused (nothing was saved).
func (m *Model) backHome(notice string) {
	m.code.Blur()
	m.newCode, m.newBridge, m.enrolled = false, nil, true
	m.scr, m.homeCursor = scrHome, 0
	m.err, m.errRaw, m.notice = "", "", notice
}

func (m *Model) newBridgeKey(s string) (tea.Model, tea.Cmd) {
	switch s {
	case "esc":
		m.backHome("Nothing was saved: the bridge is still revoked. The setup code is used now; make another to try again.")
		return m, nil
	case "enter":
		e := m.newBridge
		m.busy, m.err = "Saving the new credential…", ""
		return m, func() tea.Msg { return keptMsg{m.be.KeepEnrollment(e)} }
	}
	return m, nil
}

// kept: the new credential is saved; the bridge is Ask Chief's again, and
// the service restarts to connect with it.
func (m *Model) kept(msg keptMsg) tea.Cmd {
	m.busy = ""
	if msg.err != nil {
		m.err = msg.err.Error()
		return nil
	}
	e := m.newBridge
	m.bridgeName, m.orgName = e.Name, e.OrgName
	m.revoked.Store(false)
	m.revokedSaid = false
	notice := `This bridge is now "` + e.Name + `" in Ask Chief, reading the same databases.`
	m.backHome(notice)
	if m.restartService != nil {
		m.busy = "Restarting the service…"
		restart := m.restartService
		return func() tea.Msg { return homeRestartedMsg{err: restart(), notice: notice} }
	}
	if m.service != "" || m.serviceInstalled {
		return nil
	}
	m.notice += " It connects with the new code when the bridge next starts."
	return nil
}

func (m *Model) viewNewCode() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("A new setup code for this bridge") + "\n\n")
	b.WriteString("  Setup code:  " + m.code.View() + "\n\n")
	b.WriteString("  " + sDim.Render("(Ask Chief → Connectors → Organization → Bridges → New bridge)") + "\n\n")
	b.WriteString(indent(wrap("Its databases, logins and table choices stay as they are. Before it connects, you see what it will share and confirm.", m.textWidth()-4), 2))
	return b.String()
}

// viewNewBridge is what the bridge will share as the new bridge: each
// database and what Ask Chief may read in it, as chosen before.
func (m *Model) viewNewBridge() string {
	e := m.newBridge
	var b strings.Builder
	who := `"` + e.Name + `"`
	if e.OrgName != "" {
		who += ", for " + e.OrgName
	}
	b.WriteString(" " + sTitle.Render("Review what it will share") + "\n\n")
	b.WriteString(indent(wrap("The code is for "+who+". Once you confirm, this bridge connects to Ask Chief as it, and Ask Chief will be able to read:", m.textWidth()-4), 2) + "\n")
	conns := m.be.Connections()
	if len(conns) == 0 {
		b.WriteString("\n    " + sDim.Render("No databases yet.") + "\n")
	}
	for _, c := range conns {
		title := c.Database + " on " + serverText(c.Server, c.Port)
		if c.Product != "" {
			title = c.Product + " · " + title
		}
		b.WriteString("\n  " + sTitle.Render(title) + "\n")
		login := `the login "` + c.Login + `"`
		if c.Auth == "windows" {
			login = "the service's Windows account"
		}
		b.WriteString(fmt.Sprintf("    • read %s, as %s\n", countOf(c.Objects, "table"), login))
	}
	b.WriteString("\n  " + sDim.Render("Nothing is changed on the SQL Servers. To share less, change a database on Home once it is connected, or remove the bridge.") + "\n")
	return strings.TrimRight(b.String(), "\n")
}
