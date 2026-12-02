package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// toDBScreen opens a database's own screen: what it is, changing what Ask
// Chief may read there, and removing it.
func (m *Model) toDBScreen(c configure.Summary) {
	m.scr, m.dbConn, m.err, m.notice = scrDB, c, "", ""
}

// startChange is "Change what Ask Chief may read" on a database: its
// sign-in again, then its tables.
func (m *Model) startChange(c configure.Summary) {
	m.fast, m.batch, m.keepAdmin = false, nil, false
	m.changing = true
	m.server.SetValue(c.Server)
	m.database.SetValue(c.Database)
	m.trustCert = c.TrustServerCertificate
	m.draft = configure.Draft{Name: c.Name, Server: c.Server, Port: c.Port, Database: c.Database,
		Encrypt: c.Encrypt, TrustServerCertificate: c.TrustServerCertificate, Auth: c.Auth, Login: c.Login}
	m.arrangeSignin()
	if c.Auth == "windows" {
		m.signinOpt = m.optIndex(optWindows)
	} else {
		m.signinOpt = m.optIndex(optCreate)
	}
	m.toSigninKeep()
}

// connNamed is the saved database of that name.
func (m *Model) connNamed(name string) (configure.Summary, bool) {
	for _, c := range m.be.Connections() {
		if strings.EqualFold(c.Name, name) {
			return c, true
		}
	}
	return configure.Summary{}, false
}

func (m *Model) dbKey(s string) (tea.Model, tea.Cmd) {
	switch s {
	case "esc":
		m.scr, m.err = scrHome, ""
	case "enter":
		if m.needsAdmin() {
			return m, m.asAdmin(Resume{Step: "db", Conn: m.dbConn.Name})
		}
		m.startChange(m.dbConn)
	case "x":
		if m.needsAdmin() {
			return m, m.asAdmin(Resume{Step: "remove-db", Conn: m.dbConn.Name})
		}
		m.toRemoveDB()
	}
	return m, nil
}

// toRemoveDB opens removing the database: what it does, and the
// administrator's sign-in to do it.
func (m *Model) toRemoveDB() {
	r, err := m.be.Removal(m.dbConn.Name)
	if err != nil {
		m.err = err.Error()
		return
	}
	m.scr, m.removal, m.err, m.notice = scrRemoveDB, r, "", ""
	m.rdbUser.SetValue("")
	m.rdbPass.SetValue("")
	m.rdbFocus = 1
	m.focusRemoveDB()
}

func (m *Model) focusRemoveDB() {
	m.rdbUser.Blur()
	m.rdbPass.Blur()
	switch m.rdbFocus {
	case 1:
		m.rdbUser.Focus()
	case 2:
		m.rdbPass.Focus()
	}
}

func (m *Model) removeDBKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	r := m.removal
	switch k.String() {
	case "esc":
		m.scr, m.err = scrDB, ""
		return m, nil
	case "up", "shift+tab":
		m.rdbFocus = max(1, m.rdbFocus-1)
		m.focusRemoveDB()
		return m, nil
	case "down", "tab":
		m.rdbFocus = min(2, m.rdbFocus+1)
		m.focusRemoveDB()
		return m, nil
	case "enter":
		if m.rdbFocus < 2 {
			m.rdbFocus++
			m.focusRemoveDB()
			return m, nil
		}
		user, pass := strings.TrimSpace(m.rdbUser.Value()), m.rdbPass.Value()
		if user == "" && !m.windows {
			m.err = "Enter the SQL Server administrator login."
			return m, nil
		}
		m.busy, m.err = "Removing "+r.Database+"…", ""
		name := r.Name
		return m, func() tea.Msg {
			return removedDBMsg{name: name, err: m.be.RemoveDatabase(m.ctx, name, user, pass)}
		}
	case "g":
		// Change nothing on the SQL Server: the SQL for a DBA, and the
		// database forgotten here.
		path, err := m.be.SaveScript("askchief-remove-"+r.Name+".sql", strings.Join(r.Statements, "\n")+"\n")
		if err != nil {
			m.err = err.Error()
			return m, nil
		}
		name := r.Name
		return m, func() tea.Msg {
			return removedDBMsg{name: name, sqlPath: path, err: m.be.ForgetDatabase(name)}
		}
	}
	f := &m.rdbUser
	if m.rdbFocus == 2 {
		f = &m.rdbPass
	}
	var cmd tea.Cmd
	*f, cmd = f.Update(k)
	m.err = ""
	return m, cmd
}

func (m *Model) viewDB() string {
	c := m.dbConn
	var b strings.Builder
	b.WriteString(" " + sTitle.Render(c.Database) + "\n\n")
	b.WriteString(field("Server", c.Server, false) + "\n")
	if c.Product != "" {
		b.WriteString(field("System", c.Product, false) + "\n")
	}
	b.WriteString(field("Shared", countOf(c.Objects, "table")+" with Ask Chief", false) + "\n\n")
	b.WriteString(m.item(true, "Change what Ask Chief may read"))
	return b.String()
}

func (m *Model) viewRemoveDB() string {
	r := m.removal
	var lines []string
	lines = append(lines, "Ask Chief stops reading "+r.Database+".")
	granted := fmt.Sprintf("%d tables and functions", r.Granted)
	if r.Granted == 1 {
		granted = "1 table or function"
	}
	what := "The permissions the setup granted (" + granted + ") are revoked"
	switch {
	case r.DropLogin:
		lines = append(lines, what+", and the login "+r.Login+" and its user in "+r.Database+" are dropped.")
	case r.DropUser && r.Shared:
		lines = append(lines, what+", and the user of "+r.Login+" in "+r.Database+" is dropped. The login stays: other databases on "+r.Server+" use it.")
	case r.DropUser:
		lines = append(lines, what+", and the user of "+r.Login+" in "+r.Database+" is dropped.")
	default:
		lines = append(lines, what+". The login "+r.Login+" isn't the setup's: it stays.")
	}
	lines = append(lines, "The database is removed from this bridge's settings.")
	if m.restartService != nil {
		lines = append(lines, "The service restarts without it.")
	}
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Remove "+r.Database) + "\n\n")
	box := lipgloss.NewStyle().Border(lipgloss.NormalBorder()).Padding(0, 2).
		Render(wrap(strings.Join(lines, "\n"), min(70, m.textWidth()-8)))
	b.WriteString(indent(box, 2) + "\n\n")
	who := "Sign in to " + r.Server + " as an administrator to make these changes"
	if m.windows {
		who += " (leave the login empty to use your Windows account)"
	}
	b.WriteString(indent(wrap(who+":", m.textWidth()-4), 2) + "\n")
	b.WriteString(field("Admin login", m.rdbUser.View(), m.rdbFocus == 1) + "\n")
	b.WriteString(field("Password", m.rdbPass.View(), m.rdbFocus == 2))
	return b.String()
}
