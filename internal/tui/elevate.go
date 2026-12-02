package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// Windows uses an administrator's rights only in a window started as
// administrator: SQL Server, which lets the Administrators group in, then
// doesn't know the account from an ordinary window. The setup offers to
// continue in an administrator window (Linux: as root, with sudo), where it
// resumes at the same step with the same choices.

// ErrDeclined: the administrator prompt was declined (or sudo refused);
// nothing changed.
var ErrDeclined = errors.New("the administrator prompt was declined")

// Resume is where an elevated run of the setup picks up. It holds no
// password: only Windows sign-in, which has none, is resumed.
type Resume struct {
	// Step: "inspect", the sign-in's reading of the database(s); "scan",
	// looking through this machine's SQL Servers again.
	Step     string          `json:"step"`
	Draft    configure.Draft `json:"draft"`
	Batch    []ResumeJob     `json:"batch,omitempty"`
	Bi       int             `json:"bi,omitempty"`
	Fast     bool            `json:"fast,omitempty"`
	Changing bool            `json:"changing,omitempty"`
	FromHome bool            `json:"from_home,omitempty"`
	// Conn is the database a "db" step changes.
	Conn string `json:"conn,omitempty"`
}

// ResumeJob is one of several databases being set up together.
type ResumeJob struct {
	Draft   configure.Draft `json:"draft"`
	Product string          `json:"product"`
}

type elevatedMsg struct{ err error }

// openArg is the -open argument for a change chosen on Home (no state to
// hand over): "home", "database:<name>", "add", "restart", "remove".
func (r Resume) openArg() (string, bool) {
	switch r.Step {
	case "home", "add", "restart", "remove", "stop", "start", "new-code":
		return r.Step, true
	case "db":
		return "database:" + r.Conn, true
	case "remove-db":
		return "remove-database:" + r.Conn, true
	case "edit-server", "rotate":
		return r.Step + ":" + r.Conn, true
	}
	return "", false
}

// OpenAt is the change an -open argument names.
func OpenAt(at string) (*Resume, error) {
	step, conn, _ := strings.Cut(at, ":")
	switch step {
	case "home", "add", "restart", "remove", "stop", "start", "new-code":
		return &Resume{Step: step}, nil
	case "edit-server", "rotate":
		if conn != "" {
			return &Resume{Step: step, Conn: conn}, nil
		}
	case "database", "remove-database":
		if conn != "" {
			if step == "database" {
				return &Resume{Step: "db", Conn: conn}, nil
			}
			return &Resume{Step: "remove-db", Conn: conn}, nil
		}
	}
	return nil, fmt.Errorf("-open %q: expected home, database:<name>, remove-database:<name>, edit-server:<name>, rotate:<name>, add, restart, stop, start, remove or new-code", at)
}

func clean(d configure.Draft) configure.Draft {
	d.AdminUser, d.AdminPassword, d.LoginPassword = "", "", ""
	return d
}

// resumeHere is the state to resume the sign-in's reading at.
func (m *Model) resumeHere() Resume {
	r := Resume{Step: "inspect", Draft: clean(m.draft), Bi: m.bi, Fast: m.fast, Changing: m.changing, FromHome: m.fromHome}
	for _, j := range m.batch {
		r.Batch = append(r.Batch, ResumeJob{Draft: clean(j.draft), Product: j.product})
	}
	return r
}

// mayElevate: the error is Windows refusing the screen's own account in an
// ordinary window, and an administrator window can be offered.
func (m *Model) mayElevate(err error, d configure.Draft) bool {
	return err != nil && m.canElevate && !m.elevated && ownWindows(d) && denied(err)
}

// toElevate shows "Administrator rights needed"; Go back returns to back.
func (m *Model) toElevate(why string, r Resume, back screen) {
	m.scr, m.err, m.errRaw, m.notice = scrElevate, "", "", ""
	m.elevateWhy, m.pending, m.elevateBack, m.elevateCursor = why, &r, back, 0
}

func (m *Model) elevateKey(s string) (tea.Model, tea.Cmd) {
	switch s {
	case "up", "k":
		m.elevateCursor = 0
	case "down", "j":
		m.elevateCursor = 1
	case "esc":
		m.err = ""
		m.scr = m.elevateBack
	case "enter":
		if m.elevateCursor == 1 {
			m.err = ""
			m.scr = m.elevateBack
			return m, nil
		}
		return m, m.continueElevated(*m.pending)
	}
	return m, nil
}

// continueElevated hands the terminal to the elevated run (sudo asks for its
// password there; Windows opens a window of its own) and waits for it.
func (m *Model) continueElevated(r Resume) tea.Cmd {
	m.err = ""
	return tea.Exec(execFunc(func() error { return m.be.ContinueElevated(r) }), func(err error) tea.Msg { return elevatedMsg{err} })
}

func (m *Model) handleElevated(msg elevatedMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.err == nil:
		m.scr, m.continued = scrContinued, true
		return m, tea.Quit
	case errors.Is(msg.err, ErrDeclined):
		m.err = "Nothing was changed: the administrator prompt was declined."
	case m.windows:
		m.err = "Windows didn't let the setup start as administrator: " + msg.err.Error()
	default:
		m.err = "The setup couldn't start as administrator: " + msg.err.Error()
	}
	return m, nil
}

// Continued reports that the setup went on in an administrator window (or
// as root): this one has nothing left to do.
func (m *Model) Continued() bool { return m.continued }

// resume picks up an elevated run where the ordinary window left off.
func (m *Model) resume(r Resume) tea.Cmd {
	m.fast, m.changing, m.fromHome = r.Fast, r.Changing, r.FromHome
	// A change chosen on Home in an ordinary window: right there.
	switch r.Step {
	case "scan":
		return m.startScan()
	case "home":
		m.scr = scrHome
		return m.homeScan()
	case "db", "remove-db", "edit-server", "rotate":
		m.scr = scrHome
		c, ok := m.connNamed(r.Conn)
		if !ok {
			m.err = "This bridge doesn't read a database named " + r.Conn + "."
			return nil
		}
		m.toDBScreen(c)
		switch r.Step {
		case "db":
			m.startChange(c)
		case "remove-db":
			m.toRemoveDB()
		case "edit-server":
			m.startEditServer(c)
		case "rotate":
			return m.rotateNow()
		}
		return nil
	case "stop", "start":
		m.scr = scrHome
		if (r.Step == "stop") != (m.serviceState != nil && m.serviceState() == "running") {
			return nil // already so
		}
		return m.stopOrStart()
	case "add":
		m.scr, m.homeCursor = scrHome, len(m.be.Connections())+len(m.remaining())
		_, cmd := m.homeKey("enter")
		return cmd
	case "restart":
		m.scr = scrHome
		return m.restart()
	case "remove":
		m.scr = scrHome
		m.toRemove()
		return nil
	case "new-code":
		m.scr = scrHome
		m.toNewCode()
		return nil
	}
	m.draft = r.Draft
	m.server.SetValue(r.Draft.Server)
	m.database.SetValue(r.Draft.Database)
	m.trustCert = r.Draft.TrustServerCertificate
	if len(r.Batch) > 0 {
		m.batch = nil
		for _, j := range r.Batch {
			m.batch = append(m.batch, &job{draft: j.Draft, product: j.Product})
		}
		// Databases on servers signed in to before this one need their
		// sign-in again (passwords aren't kept): from the first server.
		bi := min(max(r.Bi, 0), len(m.batch)-1)
		first := !m.batchHasEarlierServer(bi)
		if !first {
			bi = 0
		}
		m.signinOpt = m.optIndex(optWindows)
		m.signinFor(bi)
		if !first {
			return nil
		}
		m.signinOpt = m.optIndex(optWindows)
		return m.batchInspect()
	}
	m.signinOpt = m.optIndex(optWindows)
	m.arrangeSignin()
	m.toSigninKeep()
	m.signinOpt = m.optIndex(optWindows)
	if strings.TrimSpace(r.Draft.Database) == "" {
		return m.listDatabases()
	}
	return m.inspect()
}

func (m *Model) batchHasEarlierServer(bi int) bool {
	for i := 0; i < bi; i++ {
		if !strings.EqualFold(m.batch[i].draft.Server, m.batch[bi].draft.Server) {
			return true
		}
	}
	return false
}

// toCheck: a database seen on this machine whose inside couldn't be read,
// so what it is isn't known: sign in to check it.
func (m *Model) toCheck(f foundDB, back screen) {
	m.scr, m.err, m.errRaw = scrCheck, "", ""
	m.checkDB, m.checkBack, m.checkOpt = f, back, 0
	m.server.SetValue(f.Server)
	m.checkFocus = 0
	m.focusCheck()
}

func (m *Model) checkOpts() []string {
	// Continuing as administrator comes first and is the default: on this
	// machine it is usually the shortest way in.
	var opts []string
	if m.canElevate && !m.elevated {
		opts = append(opts, "elevate")
	}
	return append(opts, "admin", "back")
}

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
			case "elevate":
				m.pending = &Resume{Step: "scan", FromHome: m.checkBack == scrHome}
				return m, m.continueElevated(*m.pending)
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
