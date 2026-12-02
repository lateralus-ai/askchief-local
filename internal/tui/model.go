package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/relay"
	"github.com/lateralus-ai/askchief-local/internal/sqllocal"
)

type screen int

const (
	scrCode screen = iota
	scrHome
	scrType
	scrFindLogin
	scrFound
	scrServer
	scrSignin
	scrDatabase
	scrDetected
	scrModules
	scrTables
	scrColumns
	scrReview
	scrDBA
	scrApplied
	scrRun
	scrDone
	scrRemove
	scrRemoved
	scrElevate
	scrCheck
	scrContinued
	// scrDB is one database's screen (Enter on it on Home); scrRemoveDB
	// removing it.
	scrDB
	scrRemoveDB
	// scrNewBridge: a revoked bridge given a new setup code shows what it
	// will share before it connects again.
	scrNewBridge
)

// Sign-in choices on the "How the bridge reads the database" screen.
const (
	optCreate  = "create"
	optWindows = "windows"
	optDBA     = "dba"
)

const (
	otherModule = "other"
	// techModule groups the technical tables (reports, logs) the catalog
	// names by pattern: listed apart from "Everything else".
	techModule = "technical"
)

// connectionTypes are the kinds of connection a bridge can make. With one,
// the "What should it connect to?" screen is skipped.
var connectionTypes = []string{"mssql"}

// Options configure a run of the app.
type Options struct {
	Backend Backend
	// Enrolled: the bridge already has its credential (later runs open on
	// Home); BridgeName and OrgName are shown in the header.
	Enrolled            bool
	BridgeName, OrgName string
	// Code is a setup code given on the command line (entered for them).
	Code string
	// Windows offers Windows sign-in.
	Windows bool
	// Finish is the Done screen's line on how the bridge runs, when the app
	// doesn't ask (Service empty: e.g. in a container, "The bridge is
	// running."). Empty: "Saved."
	Finish string
	// Service names the service the "Run the bridge" screen offers to install
	// ("Windows service", "systemd service"); empty: no such screen. Elevation
	// says what installing asks for ("Windows will ask for administrator
	// permission for this step only.").
	Service, Elevation string
	// ServiceInstalled: the service is installed already (a later run).
	ServiceInstalled bool
	// Elevated: this run is an administrator's (or root's). CanElevate: the
	// setup can continue in an administrator window (Backend.ContinueElevated).
	Elevated, CanElevate bool
	// Resume: an elevated run picks up here.
	Resume *Resume
	// RestartService, when set, is how the installed service takes the new
	// settings: it runs once they are applied, before the Done screen, which
	// then says so. With it the bridge never runs in this window.
	RestartService func() error
	// StopService and StartService stop and start the installed service
	// (Home's Stop / Start the service, beside Restart).
	StopService, StartService func() error
	// ServiceConfig: this is the installed service's own configuration. From
	// an ordinary window, each change on Home starts this setup again as an
	// administrator, right at that change. ServiceState is the service's
	// state ("running", "stopped", ...). Locked: the configuration can't be
	// read from this window (Home shows the service's state alone).
	ServiceConfig bool
	ServiceState  func() string
	Locked        bool
	// Uninstall opens on the uninstall screen (Windows' Apps runs
	// uninstall --interactive); Cancel ends the app.
	Uninstall bool
}

// Run choices on the "Run the bridge" screen.
const (
	runInstall = iota
	runHere
)

// Model is the app's state.
type Model struct {
	be Backend
	// revoked: a call to Ask Chief found this bridge revoked (Backend
	// calls run off the app's loop, hence atomic); revokedSaid: the app
	// went to Home to say so.
	revoked     atomic.Bool
	revokedSaid bool
	// newCode: the code screen takes a new setup code for a revoked bridge;
	// newBridge is what it enrolled as, waiting for the admin to confirm
	// what it will share.
	newCode   bool
	newBridge *relay.Enrollment
	ctx       context.Context
	windows   bool
	scr       screen
	// onBtn is the chosen button at the bottom of the screen, from 1; 0
	// while the screen itself has the cursor.
	onBtn             int
	width, height     int
	busy, err, notice string
	// errRaw is the driver's own text of err (errFor), for the details line.
	errRaw, errFor string
	// elevated: this run is an administrator's (or root); canElevate: an
	// administrator window can be offered. pending is the state an elevated
	// run resumes; startResume the one this run was started with.
	elevated, canElevate bool
	pending, startResume *Resume
	elevateWhy           string
	elevateBack          screen
	elevateCursor        int
	continued            bool
	checkDB              foundDB
	checkBack            screen
	checkOpt, checkFocus int
	bridgeName, orgName  string
	enrolled, laterRun   bool

	code textinput.Model

	homeCursor int

	server, database textinput.Model
	serverFocus      int
	trustCert        bool
	// trustTouched: the certificate box was ticked or unticked by hand, so it
	// no longer follows whether the server is on this machine.
	trustTouched bool
	// candidates: SQL Server instances found on this machine; candIdx the
	// one in the server field (len(candidates): "Other…", typed by hand).
	candidates []string
	candIdx    int
	hostname   string

	// The database pick-list: the server's databases (user ones first), the
	// one under the cursor (len(dbChoices): "Other…", typed by hand), why
	// they couldn't be listed, and whether it came before the sign-in (the
	// screen's own Windows account could list them).
	dbChoices            []configure.DatabaseChoice
	dbCursor             int
	dbOther              bool // typing a name after Enter on "Other…"
	dbListErr, dbListRaw string
	dbFirst              bool

	// The fast path ("Found on this machine"): the SQL Servers here, the
	// known systems found in them, the one under the cursor and which are
	// ticked; fast: set up from there (no separate server, database or
	// "What's in it" screens); fromHome: started from Home; keepAdmin: the
	// administrator login was given up front and is kept for the sign-in.
	localServers   []string
	found          []foundDB
	foundCursor    int
	foundTicked    []bool
	fast           bool
	fromHome       bool
	keepAdmin      bool
	findFocus      int
	signinOpen     bool // an option's details and fields, opened by Enter
	integratedOnly bool // the server only accepts Windows sign-in
	// Several databases set up together, and the one on screen.
	batch []*job
	bi    int

	signinOpts           []string
	signinOpt            int
	adminUser, adminPass textinput.Model
	signinFocus          int
	changing             bool
	draft                configure.Draft
	insp                 *configure.Inspection
	rows                 []configure.Row
	modCursor            int
	showOther            bool
	curModule            string
	tabCursor            int
	curRow               int
	colCursor            int
	changes              *configure.Changes
	showSQL              bool
	sqlScroll            int
	savedPath            string
	// confirming: the review's "Apply these changes?" box is open.
	confirming        bool
	scriptPath        string
	dbaLogin, dbaPass textinput.Model
	dbaFocus          int
	result            *configure.Result
	verifyOnly        bool
	finish            string
	restartService    func() error
	stopService       func() error
	startService      func() error
	// dbItem is the database screen's cursor (0 change what's read, 1 edit
	// the server); editName the database whose server is being edited.
	dbItem        int
	editName      string
	serviceConfig bool
	// uninstalling: the uninstall screen; dropLogins its choice to remove
	// the SQL Server logins and permissions too.
	uninstalling, dropLogins bool
	serviceState             func() string
	locked                   bool
	service, elevation       string
	runOpt                   int
	// installed / runHere: what the "Run the bridge" screen did.
	installed, runHere bool
	serviceInstalled   bool
	// Removing the bridge: the name typed to confirm, the SQL admin login
	// for the logins the setup created, and what each step did.
	rmName, rmAdminUser, rmAdminPass textinput.Model
	// The database screen: which one; removing it, its plan, and the
	// administrator's sign-in (field 1 login, 2 password).
	dbConn           configure.Summary
	removal          *configure.Removal
	rdbUser, rdbPass textinput.Model
	rdbFocus         int
	rmFocus          int
	rmDone           []string
	// loginRes / loginErr: the Windows sign-in made after the install.
	loginRes *configure.Result
	loginErr string
}

// New builds the app's first screen: the setup code on a fresh install,
// Home once the bridge is enrolled.
func New(ctx context.Context, o Options) *Model {
	host, _ := os.Hostname()
	m := &Model{ctx: ctx, windows: o.Windows, enrolled: o.Enrolled, hostname: host,
		bridgeName: o.BridgeName, orgName: o.OrgName, finish: o.Finish, restartService: o.RestartService, stopService: o.StopService, startService: o.StartService,
		serviceConfig: o.ServiceConfig, serviceState: o.ServiceState, locked: o.Locked,
		service: o.Service, elevation: o.Elevation, serviceInstalled: o.ServiceInstalled,
		elevated: o.Elevated, canElevate: o.CanElevate, startResume: o.Resume}
	m.be = revocationWatch{Backend: o.Backend, revoked: &m.revoked}
	m.code = input("ACB-XXXX-XXXX-XXXX-XXXX-XXXX", false)
	m.code.CharLimit = 64
	m.code.SetValue(o.Code)
	m.server = input(`SERVER\INSTANCE or host name`, false)
	m.database = input("database name", false)
	m.adminUser = input("sa", false)
	m.adminPass = input("", true)
	m.dbaLogin = input("askchief", false)
	m.dbaPass = input("", true)
	m.rmName = input("", false)
	m.rmAdminUser = input("sa", false)
	m.rmAdminPass = input("", true)
	m.rdbUser = input("", false)
	m.rdbPass = input("", true)
	m.signinOpts = []string{optCreate, optWindows, optDBA}
	if o.Enrolled {
		m.scr = scrHome
		m.laterRun = true
	} else {
		m.scr = scrCode
		m.code.Focus()
	}
	if o.Uninstall {
		m.uninstalling, m.dropLogins = true, true
		m.scr, m.rmFocus = scrRemove, 0
		m.focusRemove()
	}
	return m
}

func input(placeholder string, secret bool) textinput.Model {
	t := textinput.New()
	t.Placeholder = placeholder
	t.Prompt = ""
	t.Width = 44
	// A steady cursor: no blinking timer (calmer in a console, and in
	// screenshots).
	t.Cursor.SetMode(cursor.CursorStatic)
	if secret {
		t.EchoMode = textinput.EchoPassword
		t.EchoCharacter = '•'
	}
	return t
}

// Init starts the cursor blinking, and enrolls a code given on the command
// line.
func (m *Model) Init() tea.Cmd {
	if r := m.startResume; r != nil {
		m.startResume = nil
		if cmd := m.resume(*r); cmd != nil {
			return tea.Batch(textinput.Blink, cmd)
		}
		return textinput.Blink
	}
	if m.scr == scrCode && strings.TrimSpace(m.code.Value()) != "" {
		return tea.Batch(textinput.Blink, m.enroll())
	}
	if m.scr == scrHome {
		cmds := []tea.Cmd{textinput.Blink, m.checkLink()}
		if scan := m.homeScan(); scan != nil {
			cmds = append(cmds, scan)
		}
		return tea.Batch(cmds...)
	}
	return textinput.Blink
}

// linkCheckedMsg: Home asked Ask Chief whether it still accepts this bridge
// (a revoked one is noted by the backend's watch).
type linkCheckedMsg struct{}

func (m *Model) checkLink() tea.Cmd {
	return func() tea.Msg {
		_ = m.be.CheckLink(m.ctx)
		return linkCheckedMsg{}
	}
}

// sayRevoked: once a call found the bridge revoked, the app goes to Home,
// which says so plainly and offers to remove it and set it up again; it
// stays there to be removed. Removing it already, nothing moves.
func (m *Model) sayRevoked() {
	if !m.revoked.Load() || m.revokedSaid {
		return
	}
	switch m.scr {
	case scrCode, scrRemove, scrRemoved, scrNewBridge:
		return
	}
	m.revokedSaid = true
	m.busy, m.notice, m.errRaw = "", "", ""
	m.scr, m.homeCursor = scrHome, 0
	m.err = revokedText
	m.errFor = m.err
}

// Async results.
type (
	enrolledMsg struct {
		e   *relay.Enrollment
		err error
	}
	// reenrolledMsg: a revoked bridge's new setup code, enrolled (nothing
	// saved yet); keptMsg: the admin confirmed it, and it was saved.
	reenrolledMsg struct {
		e   *relay.Enrollment
		err error
	}
	keptMsg   struct{ err error }
	reachMsg  struct{ err error }
	dbListMsg struct {
		dbs []configure.DatabaseChoice
		err error
		// silent: tried with the screen's own Windows account, before the
		// sign-in; a failure is no error, the sign-in comes first instead.
		silent bool
	}
	inspectMsg struct {
		in  *configure.Inspection
		err error
	}
	applyMsg struct {
		res *configure.Result
		err error
	}
	installMsg   struct{ err error }
	uninstallMsg struct{ err error }
	// adminCheckedMsg: the administrator's sign-in before a removal, and
	// the database it failed for.
	adminCheckedMsg struct {
		err  error
		conn configure.Summary
		user string
	}
	removedMsg struct{ done []string }
	loginMsg   struct {
		res *configure.Result
		err error
	}
)

// deferLogin: Windows sign-in on a first setup. Its login is the service's
// account, which exists only once the service is installed: the setup saves
// the connection first and makes the SQL Server's changes right after the
// install.
func (m *Model) deferLogin() bool {
	return m.draft.Auth == "windows" && m.draft.Mode == "create" && m.service != "" && !m.serviceInstalled
}

// RunHere reports that the person chose to run the bridge in this window:
// the caller starts it in the foreground once the app ends.
func (m *Model) RunHere() bool { return m.runHere }

// Installed reports that the bridge was installed as a service.
func (m *Model) Installed() bool { return m.installed }

func (m *Model) enroll() tea.Cmd {
	m.busy, m.err = "Checking the code with Ask Chief…", ""
	code := m.code.Value()
	return func() tea.Msg {
		e, err := m.be.Enroll(m.ctx, code)
		return enrolledMsg{e, err}
	}
}

// Update handles a key or an async result.
// Update handles a message. Whenever the screen changes, the terminal is
// cleared and the new screen drawn whole: the inline renderer only redraws
// the lines it counted, and a Windows console that wrapped or scrolled a
// taller screen kept its stale lines above the new one.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	before, btns, said := m.scr, buttonLabels(m.buttons()), m.err+"\x00"+m.notice
	next, cmd := m.update(msg)
	m.sayRevoked()
	if m.scr != before || buttonLabels(m.buttons()) != btns {
		// Other buttons: the cursor goes to the screen, or to the first
		// button when there is nothing else to choose or fill in.
		m.onBtn = m.primary()
		if m.onBtn > 0 {
			m.blurAll()
		}
	}
	_, resized := msg.(tea.WindowSizeMsg)
	if m.scr != before || resized || m.err+"\x00"+m.notice != said {
		// A new screen, a new size, a message shown or gone: the screen
		// drawn again whole, never below the last one.
		return next, tea.Batch(tea.ClearScreen, cmd)
	}
	return next, cmd
}

// ProgramOptions are how the app runs: on the alternate screen, where every
// frame replaces the last one (an inline frame was drawn twice on a Windows
// console); the caller prints Summary once it ends.
func ProgramOptions(extra ...tea.ProgramOption) []tea.ProgramOption {
	return append([]tea.ProgramOption{tea.WithAltScreen()}, extra...)
}

// Summary is what stays in the terminal once the app ends: the last screen
// when it said how things ended (all set, removed, continued as
// administrator), without its buttons and keys; else nothing.
func (m *Model) Summary() string {
	switch m.scr {
	case scrDone, scrRemoved, scrContinued:
	default:
		return ""
	}
	width, height := m.width, m.height
	m.height = 0 // all of it
	defer func() { m.width, m.height = width, height }()
	return m.fit(m.header() + "\n\n" + m.body())
}

// inputs are every typing field of the app.
func (m *Model) inputs() []*textinput.Model {
	return []*textinput.Model{&m.code, &m.server, &m.database, &m.adminUser, &m.adminPass,
		&m.dbaLogin, &m.dbaPass, &m.rmName, &m.rmAdminUser, &m.rmAdminPass, &m.rdbUser, &m.rdbPass}
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case enrolledMsg:
		m.busy = ""
		if msg.err != nil {
			m.err = enrollText(msg.err)
			return m, nil
		}
		m.enrolled = true
		m.bridgeName, m.orgName = msg.e.Name, msg.e.OrgName
		m.code.Blur()
		return m, nil
	case reenrolledMsg:
		m.busy = ""
		if msg.err != nil {
			m.err = enrollText(msg.err)
			return m, nil
		}
		m.code.Blur()
		m.enrolled, m.newCode, m.newBridge = true, false, msg.e
		m.scr = scrNewBridge
		return m, nil
	case keptMsg:
		return m, m.kept(msg)
	case reachMsg:
		m.busy = ""
		if msg.err != nil {
			m.fail(msg.err, configure.Draft{Server: strings.TrimSpace(m.server.Value())}, "")
			return m, nil
		}
		return m, m.afterServer()
	case scanMsg:
		m.scanned(msg)
		return m, nil
	case elevatedMsg:
		return m.handleElevated(msg)
	case batchInspectMsg:
		m.batchInspected(msg)
		return m, nil
	case batchAppliedMsg:
		return m, m.batchApplied(msg)
	case removedDBMsg:
		m.busy = ""
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		m.scr, m.homeCursor, m.removal = scrHome, 0, nil
		m.notice = "Ask Chief no longer reads " + msg.name + "."
		if msg.sqlPath != "" {
			m.notice += " The SQL for your DBA: " + msg.sqlPath
		}
		if m.restartService != nil {
			// The service takes the settings without it.
			restart := m.restartService
			m.busy = "Restarting the service…"
			notice := m.notice
			return m, func() tea.Msg {
				err := restart()
				return homeRestartedMsg{err: err, notice: notice}
			}
		}
		return m, nil
	case serviceDoneMsg:
		if msg.err != nil {
			m.err = "The service didn't do it: " + msg.err.Error()
		} else {
			m.notice = msg.done
		}
		return m, nil
	case homeRestartedMsg:
		m.busy = ""
		if msg.err != nil {
			m.err = "The service couldn't be restarted: " + msg.err.Error()
		} else {
			m.notice = strings.TrimSpace(msg.notice + " The service was restarted.")
		}
		return m, nil
	case restartedMsg:
		m.busy = ""
		if msg.err != nil {
			m.finish = "The new settings are saved, but the service couldn't be restarted (" + msg.err.Error() + "): run askchief-bridge restart as an administrator."
		} else {
			m.finish = "The service was restarted with the new settings."
		}
		m.scr = scrDone
		return m, nil
	case batchLoginMsg:
		m.busy = ""
		for i, r := range msg.res {
			m.batch[i].loginRes = r
		}
		for i, e := range msg.errs {
			m.batch[i].loginErr = e
		}
		m.scr = scrDone
		return m, nil
	case dbListMsg:
		m.busy = ""
		if msg.silent {
			if msg.err == nil && len(msg.dbs) > 0 {
				m.dbFirst = true
				m.toDatabase(msg.dbs, "")
			} else {
				m.toSignin()
			}
			return m, nil
		}
		if msg.err != nil {
			if m.mayElevate(msg.err, m.draft) {
				m.toElevate("Your Windows account can't list the databases on "+m.draft.Server+" from this window.", m.resumeHere(), scrSignin)
				return m, nil
			}
			var listErr *configure.ListError
			if !errors.As(msg.err, &listErr) {
				// The sign-in itself failed: it stays on this step.
				m.signinFailed(msg.err, m.draft, "master")
				return m, nil
			}
			text, raw := readable(msg.err, m.draft, "")
			m.toDatabase(nil, text)
			m.dbListRaw = raw
		} else {
			m.toDatabase(msg.dbs, "")
		}
		return m, nil
	case inspectMsg:
		m.busy = ""
		if msg.err != nil {
			if m.mayElevate(msg.err, m.draft) {
				m.toElevate("Your Windows account can't open "+m.draft.Database+" from this window.", m.resumeHere(), scrSignin)
				return m, nil
			}
			if m.scr == scrSignin {
				m.signinFailed(msg.err, m.draft, "")
				return m, nil
			}
			m.fail(msg.err, m.draft, "")
			return m, nil
		}
		m.insp = msg.in
		m.rows = append([]configure.Row(nil), msg.in.Rows...)
		m.modCursor, m.showOther = 0, false
		if m.changing || m.fast {
			m.scr = scrModules
		} else {
			m.scr = scrDetected
		}
		return m, nil
	case adminCheckedMsg:
		return m, m.adminChecked(msg)
	case uninstallMsg:
		m.busy = ""
		if msg.err != nil {
			m.err = "Nothing was removed: " + strings.TrimSuffix(msg.err.Error(), ".") + "."
			return m, nil
		}
		m.serviceInstalled = false
		return m, m.removeRest([]string{"✓ stopped and uninstalled the service"})
	case removedMsg:
		m.busy = ""
		m.rmDone = msg.done
		m.scr = scrRemoved
		return m, nil
	case installMsg:
		m.busy = ""
		if m.scr == scrHome {
			// Installed from Home (a setup closed before its install step).
			if msg.err != nil {
				m.err = "Not installed: " + strings.TrimSuffix(msg.err.Error(), ".") + "."
			} else {
				m.serviceInstalled, m.installed = true, true
				m.notice = "✓ Installed as a " + m.service + "; the bridge runs now and starts with the server."
			}
			return m, nil
		}
		if msg.err != nil {
			m.err = "Not installed: " + strings.TrimSuffix(msg.err.Error(), ".") + "."
			if m.deferLogin() {
				m.err += " Nothing was changed on the SQL Server. Try again, or install later with askchief-bridge install, then run askchief-bridge configure."
			} else {
				m.err += " You can run it in this window for now."
				m.runOpt = runHere
			}
			return m, nil
		}
		m.installed = true
		if len(m.batch) > 0 && m.anyDefer() {
			return m, m.batchLogin()
		}
		if len(m.batch) == 0 && m.deferLogin() {
			// The service's account exists now: its login and permissions.
			d := m.draft
			d.Stage = "database"
			choices := m.choices()
			m.busy = "Setting up the Windows sign-in on " + d.Server + "…"
			return m, func() tea.Msg {
				res, err := m.be.Apply(m.ctx, d, choices)
				return loginMsg{res, err}
			}
		}
		m.scr = scrDone
		return m, nil
	case loginMsg:
		m.busy = ""
		if msg.err != nil {
			m.loginErr, _ = readable(msg.err, m.draft, "")
		} else {
			m.loginRes = msg.res
		}
		m.scr = scrDone
		return m, nil
	case applyMsg:
		m.busy = ""
		if msg.err != nil {
			m.fail(msg.err, m.draft, "")
			return m, nil
		}
		m.result = msg.res
		if m.deferLogin() && !m.verifyOnly {
			// Nothing was changed on the SQL Server yet (the login is made
			// after the install): no "applied" screen, on to the install.
			return m, m.afterApplied()
		}
		m.scr = scrApplied
		return m, nil
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.busy != "" {
			return m, nil
		}
		return m.buttonKey(msg)
	}
	return m, nil
}

func (m *Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	switch m.scr {
	case scrCode:
		if m.newCode {
			return m.newCodeKey(k)
		}
		if m.enrolled {
			if s == "enter" {
				return m, m.toConnection()
			}
			return m, nil
		}
		if s == "enter" {
			return m, m.enroll()
		}
		var cmd tea.Cmd
		m.code, cmd = m.code.Update(k)
		m.err = ""
		return m, cmd
	case scrHome:
		return m.homeKey(s)
	case scrType:
		switch s {
		case "enter":
			m.toServer()
		case "esc":
			if m.laterRun {
				m.scr = scrHome
			}
		case "q":
			return m, tea.Quit
		}
		return m, nil
	case scrFindLogin:
		return m.findLoginKey(k)
	case scrFound:
		return m.foundKey(s)
	case scrElevate:
		return m.elevateKey(s)
	case scrCheck:
		return m.checkKey(k)
	case scrContinued:
		return m, tea.Quit
	case scrServer:
		return m.serverKey(k)
	case scrSignin:
		return m.signinKey(k)
	case scrDatabase:
		return m.databaseKey(k)
	case scrDetected:
		switch s {
		case "enter":
			m.scr = scrModules
		case "esc":
			if m.dbFirst || m.changing {
				m.scr = scrSignin
			} else {
				m.scr = scrDatabase
			}
		}
		return m, nil
	case scrModules:
		return m.modulesKey(s)
	case scrTables:
		return m.tablesKey(s)
	case scrColumns:
		return m.columnsKey(s)
	case scrReview:
		return m.reviewKey(k)
	case scrDBA:
		return m.dbaKey(k)
	case scrApplied:
		if s == "enter" {
			return m, m.afterApplied()
		}
		return m, nil
	case scrRun:
		switch s {
		case "up", "k":
			m.runOpt = runInstall
		case "down", "j":
			m.runOpt = runHere
		case "enter":
			m.err = ""
			if m.runOpt == runHere && m.anyDefer() {
				m.err = "With Windows sign-in the bridge runs as its service: install it (or go back to the sign-in and choose another)."
				return m, nil
			}
			if m.runOpt == runHere {
				m.runHere = true
				m.scr = scrDone
				return m, nil
			}
			// The install gets the terminal (sudo asks for a password here;
			// Windows shows its own permission prompt).
			return m, tea.Exec(execFunc(m.be.Install), func(err error) tea.Msg { return installMsg{err} })
		}
		return m, nil
	case scrDone, scrRemoved:
		if s == "enter" || s == "q" || s == "esc" {
			return m, tea.Quit
		}
	case scrRemove:
		return m.removeKey(k)
	case scrDB:
		return m.dbKey(s)
	case scrRemoveDB:
		return m.removeDBKey(k)
	case scrNewBridge:
		return m.newBridgeKey(s)
	}
	return m, nil
}

// afterApplied goes on from the changes applied: to installing the
// bridge, or straight to the end.
func (m *Model) afterApplied() tea.Cmd {
	switch {
	case m.restartService != nil:
		// The installed service's settings: it restarts to take them, and
		// the bridge never runs in this window too.
		m.busy, m.err = "Restarting the service…", ""
		restart := m.restartService
		return func() tea.Msg { return restartedMsg{restart()} }
	case m.service != "" && (!m.laterRun || m.anyDefer()):
		m.scr, m.runOpt, m.err = scrRun, runInstall, ""
	default:
		m.scr = scrDone
	}
	return nil
}

type (
	restartedMsg   struct{ err error }
	serviceDoneMsg struct {
		err  error
		done string
	}
	homeRestartedMsg struct {
		err    error
		notice string
	}
	removedDBMsg struct {
		name, sqlPath string
		err           error
	}
)

// needsAdmin says whether a change on Home must start this setup again as
// an administrator: the installed service's configuration, from an
// ordinary window.
func (m *Model) needsAdmin() bool {
	return m.serviceConfig && !m.elevated && m.canElevate
}

// asAdmin starts this setup again as an administrator, at r: the
// administrator window opens right at that change, not on Home.
func (m *Model) asAdmin(r Resume) tea.Cmd {
	m.err, m.notice = "", ""
	m.pending = &r
	return m.continueElevated(r)
}

// stopOrStart stops the installed service when it runs, else starts it.
func (m *Model) stopOrStart() tea.Cmd {
	step, do, done := "start", m.startService, "The service was started."
	if m.serviceState != nil && m.serviceState() == "running" {
		step, do, done = "stop", m.stopService, "The service was stopped: Ask Chief can't read the databases until it starts again."
	}
	if m.needsAdmin() {
		return m.asAdmin(Resume{Step: step})
	}
	m.busy, m.err, m.notice = "", "", ""
	return func() tea.Msg { return serviceDoneMsg{err: do(), done: done} }
}

// restart restarts the installed service from Home.
func (m *Model) restart() tea.Cmd {
	if m.needsAdmin() {
		return m.asAdmin(Resume{Step: "restart"})
	}
	m.busy, m.err, m.notice = "Restarting the service…", "", ""
	restart := m.restartService
	return func() tea.Msg { return homeRestartedMsg{err: restart()} }
}

// createdLogins are the databases whose SQL login the setup created (the
// ones "Remove the bridge" drops).
func (m *Model) createdLogins() []configure.Summary {
	var out []configure.Summary
	for _, c := range m.be.Connections() {
		if c.CreatedLogin && c.Auth == "sql" {
			out = append(out, c)
		}
	}
	return out
}

// removeFields are the focusable fields on the remove screen: the admin
// login and password when there are logins to drop, then the name.
func (m *Model) removeFields() []*textinput.Model {
	if len(m.createdLogins()) > 0 {
		return []*textinput.Model{&m.rmAdminUser, &m.rmAdminPass, &m.rmName}
	}
	return []*textinput.Model{&m.rmName}
}

func (m *Model) toRemove() {
	m.scr, m.err, m.notice = scrRemove, "", ""
	m.rmName.SetValue("")
	m.rmFocus = 0
	m.focusRemove()
}

func (m *Model) focusRemove() {
	if m.uninstalling {
		m.focusUninstall()
		return
	}
	fields := m.removeFields()
	for i, f := range fields {
		if i == m.rmFocus {
			f.Focus()
		} else {
			f.Blur()
		}
	}
}

func (m *Model) removeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.uninstalling {
		return m.uninstallKey(k)
	}
	fields := m.removeFields()
	switch k.String() {
	case "esc":
		m.scr, m.err = scrHome, ""
		return m, nil
	case "tab", "down":
		m.rmFocus = (m.rmFocus + 1) % len(fields)
		m.focusRemove()
		return m, nil
	case "shift+tab", "up":
		m.rmFocus = (m.rmFocus + len(fields) - 1) % len(fields)
		m.focusRemove()
		return m, nil
	case "enter":
		if m.rmFocus < len(fields)-1 {
			m.rmFocus++
			m.focusRemove()
			return m, nil
		}
		name := m.bridgeName
		if name == "" {
			name = "this bridge"
		}
		if !strings.EqualFold(strings.TrimSpace(m.rmName.Value()), name) {
			m.err = "Type the bridge's name, " + name + ", to continue."
			return m, nil
		}
		if len(m.createdLogins()) > 0 && strings.TrimSpace(m.rmAdminUser.Value()) == "" {
			m.err = "Enter the SQL Server administrator login, to drop the login the setup created."
			return m, nil
		}
		m.err = ""
		return m, m.removeGo(m.createdLogins())
	}
	f := fields[m.rmFocus]
	var cmd tea.Cmd
	*f, cmd = f.Update(k)
	m.err = ""
	return m, cmd
}

// removeGo removes the bridge, once the administrator's sign-in on the
// servers of the logins to drop (logins) has been checked: a wrong password
// stops it before anything is removed.
func (m *Model) removeGo(logins []configure.Summary) tea.Cmd {
	if len(logins) == 0 {
		return m.removeStart()
	}
	user, pass := strings.TrimSpace(m.rmAdminUser.Value()), m.rmAdminPass.Value()
	var servers []string
	for _, c := range logins {
		if !slices.ContainsFunc(servers, func(s string) bool { return strings.EqualFold(s, c.Server) }) {
			servers = append(servers, c.Server)
		}
	}
	m.busy, m.err = "Signing in to "+strings.Join(servers, " and ")+"…", ""
	return func() tea.Msg {
		for _, c := range logins {
			if err := m.be.CheckAdmin(m.ctx, c.Name, user, pass); err != nil {
				return adminCheckedMsg{err: err, conn: c, user: user}
			}
		}
		return adminCheckedMsg{}
	}
}

// removeStart starts removing the bridge: the service first (its login is
// in use while it runs; the administrator prompt gets the terminal).
func (m *Model) removeStart() tea.Cmd {
	if m.serviceInstalled {
		return tea.Exec(execFunc(m.be.UninstallService), func(err error) tea.Msg { return uninstallMsg{err} })
	}
	return m.removeRest(nil)
}

// adminChecked follows removeGo's sign-in: on, or the error with the cursor
// back in the sign-in's fields and nothing removed.
func (m *Model) adminChecked(msg adminCheckedMsg) tea.Cmd {
	m.busy = ""
	if msg.err == nil {
		return m.removeStart()
	}
	d := configure.Draft{Server: msg.conn.Server, AdminUser: msg.user, Auth: "sql"}
	if msg.user == "" {
		d.Auth = "windows"
	}
	m.fail(msg.err, d, msg.conn.Database)
	m.err = strings.TrimSpace(m.err + " Nothing was removed.")
	m.errFor = m.err
	m.onBtn = 0
	at := 1 // the password (the login, for a Windows account)
	if msg.user == "" {
		at = 0
	}
	if m.uninstalling {
		at++ // after the choice
	}
	m.rmFocus = at
	m.focusRemove()
	m.rmAdminPass.CursorEnd()
	return nil
}

// removeRest drops the logins the setup created, tells Ask Chief, and
// deletes the bridge's settings here, after the service (done so far).
func (m *Model) removeRest(done []string) tea.Cmd {
	user, pass := strings.TrimSpace(m.rmAdminUser.Value()), m.rmAdminPass.Value()
	logins := m.createdLogins()
	conns := m.be.Connections()
	if m.uninstalling {
		logins = nil
		if m.dropLogins {
			logins = m.bridgeLogins()
		}
	}
	m.busy = "Removing the bridge from this server…"
	return func() tea.Msg {
		for _, c := range logins {
			if err := m.be.DropLogin(m.ctx, c.Name, user, pass); err != nil {
				done = append(done, fmt.Sprintf("✗ couldn't drop the login %q on %s: %s (drop it yourself)", c.Login, c.Server, err))
			} else {
				done = append(done, fmt.Sprintf("✓ dropped the login %q on %s", c.Login, c.Server))
			}
		}
		for _, c := range conns {
			switch {
			case m.uninstalling && !m.dropLogins:
			case m.uninstalling && c.Auth == "windows":
			case !(c.CreatedLogin && c.Auth == "sql"):
				done = append(done, fmt.Sprintf("· left the login %q on %s alone (not created by the setup)", c.Login, c.Server))
			}
		}
		if m.uninstalling && !m.dropLogins && len(conns) > 0 {
			done = append(done, "· left the SQL Server logins and permissions as they are")
		}
		if err := m.be.SelfRevoke(m.ctx); errors.Is(err, relay.ErrUnreachable) {
			done = append(done, "! couldn't reach Ask Chief ("+err.Error()+"): revoke it in Ask Chief, Connectors → Organization → Bridges")
		} else if err != nil {
			done = append(done, "! Ask Chief didn't confirm revoking it ("+err.Error()+"): revoke it in Ask Chief, Connectors → Organization → Bridges")
		} else {
			done = append(done, "✓ Ask Chief revoked it")
		}
		if err := m.be.ForgetLocal(); err != nil {
			done = append(done, "✗ couldn't delete its settings: "+err.Error())
		} else {
			done = append(done, "✓ deleted its settings from this server")
		}
		return removedMsg{done}
	}
}

func (m *Model) homeKey(s string) (tea.Model, tea.Cmd) {
	conns := m.be.Connections()
	rem := m.remaining()
	n := len(conns) + len(rem) + 1 // + the systems found, + "Add a database"
	if m.locked {
		n = 2 // "See and change the databases", "Add a database"
	}
	switch s {
	case "up", "k":
		if m.homeCursor > 0 {
			m.homeCursor--
		}
	case "down", "j":
		if m.homeCursor < n-1 {
			m.homeCursor++
		}
	case "enter":
		m.err = ""
		if m.needsAdmin() {
			// As an administrator, right at the database chosen (or adding
			// one): the administrator window opens there.
			switch {
			case m.locked && m.homeCursor == 0:
				return m, m.asAdmin(Resume{Step: "home"})
			case m.locked, m.homeCursor >= len(conns)+len(rem):
				return m, m.asAdmin(Resume{Step: "add"})
			case m.homeCursor < len(conns):
				// Its screen first, here; what is done there asks.
				m.toDBScreen(conns[m.homeCursor])
				return m, nil
			}
			return m, m.asAdmin(Resume{Step: "home"})
		}
		if m.homeCursor < len(conns) {
			m.toDBScreen(conns[m.homeCursor])
			return m, nil
		}
		if k := m.homeCursor - len(conns); k < len(rem) {
			if rem[k].Unread {
				// Seen here, not read inside: check what it is.
				m.keepAdmin = false
				m.toCheck(rem[k], scrHome)
				return m, nil
			}
			// A known system found here and not set up yet.
			m.keepAdmin = false
			m.startOne(rem[k])
			m.fromHome = true
			return m, nil
		}
		m.changing, m.editName = false, ""
		m.server.SetValue("")
		m.database.SetValue("")
		return m, m.toConnection()
	case "r":
		if m.needsAdmin() {
			return m, m.asAdmin(Resume{Step: "remove"})
		}
		m.toRemove()
		return m, nil
	case "n":
		if m.isRevoked() {
			if m.needsAdmin() {
				return m, m.asAdmin(Resume{Step: "new-code"})
			}
			m.toNewCode()
			return m, nil
		}
	case "R":
		if m.restartService != nil {
			return m, m.restart()
		}
	case "t":
		if m.stopService != nil && m.startService != nil {
			return m, m.stopOrStart()
		}
	case "i":
		if m.canInstallFromHome() {
			m.err, m.notice = "", ""
			return m, tea.Exec(execFunc(m.be.Install), func(err error) tea.Msg { return installMsg{err} })
		}
	case "q", "esc":
		return m, tea.Quit
	}
	return m, nil
}

// canInstallFromHome: a service is offered here, isn't installed yet, and
// there is something for it to run (a database set up).
func (m *Model) canInstallFromHome() bool {
	return m.service != "" && !m.serviceInstalled && len(m.be.Connections()) > 0
}

// windowsSignin says why Windows sign-in can't be used for the current
// server ("" when it can): only on Windows, and only for a SQL Server on
// this machine (the bridge's service account exists only here).
func (m *Model) windowsSignin() string {
	if !m.windows {
		return "not available on Linux"
	}
	if !sqllocal.IsLocal(strings.TrimSpace(m.server.Value()), m.hostname) {
		return "only for a SQL Server on this machine"
	}
	return ""
}

// arrangeSignin orders the sign-in choices for the current server: the
// recommended one first and selected (Windows sign-in for a SQL Server on
// this Windows machine, else the dedicated SQL login), Windows sign-in kept
// in the list but greyed when it can't be used, and no DBA path when
// several databases are set up together.
func (m *Model) arrangeSignin() {
	opts := []string{optCreate, optWindows}
	if m.windowsSignin() == "" {
		opts = []string{optWindows, optCreate}
	}
	if len(m.batch) == 0 {
		opts = append(opts, optDBA)
	}
	m.signinOpts, m.signinOpt = opts, 0
	m.integratedOnly = false
}

// signinUsable: the option can be chosen.
func (m *Model) signinUsable(opt string) bool {
	return opt != optWindows || m.windowsSignin() == ""
}

func (m *Model) optIndex(opt string) int {
	for i, o := range m.signinOpts {
		if o == opt {
			return i
		}
	}
	return 0
}

func (m *Model) serverKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		if m.editName != "" {
			m.toDBScreen(m.dbConn)
			return m, nil
		}
		switch {
		case len(connectionTypes) > 1:
			m.scr = scrType
		case m.laterRun:
			m.scr = scrHome
		default:
			m.scr = scrCode
		}
		return m, nil
	case "left", "right":
		if m.serverFocus == 0 && len(m.candidates) > 0 {
			n := len(m.candidates) + 1
			if k.String() == "right" {
				m.candIdx = (m.candIdx + 1) % n
			} else {
				m.candIdx = (m.candIdx + n - 1) % n
			}
			if m.candIdx < len(m.candidates) {
				m.server.SetValue(m.candidates[m.candIdx])
			} else {
				m.server.SetValue("")
			}
			m.server.CursorEnd()
			m.autoTrust()
			return m, nil
		}
	case "tab", "down", "shift+tab", "up":
		m.serverFocus = 1 - m.serverFocus
		m.focusServer()
		return m, nil
	case " ":
		if m.serverFocus == 1 {
			m.trustCert = !m.trustCert
			m.trustTouched = true
			return m, nil
		}
	case "enter":
		srv := strings.TrimSpace(m.server.Value())
		if srv == "" {
			m.err = "Enter the server."
			return m, nil
		}
		host, port := srv, 0
		if m.editName != "" {
			host, port = serverAndPort(srv)
		}
		m.busy, m.err = "Checking that "+srv+" answers…", ""
		return m, func() tea.Msg { return reachMsg{m.be.Reachable(m.ctx, host, port)} }
	}
	var cmd tea.Cmd
	if m.serverFocus == 0 {
		m.server, cmd = m.server.Update(k)
		m.candIdx = len(m.candidates)
		for i, c := range m.candidates {
			if strings.EqualFold(c, strings.TrimSpace(m.server.Value())) {
				m.candIdx = i
			}
		}
		m.autoTrust()
	}
	m.err = ""
	return m, cmd
}

// toConnection starts a new connection: its type when there's a choice,
// else straight to its database server.
func (m *Model) toConnection() tea.Cmd {
	m.fast, m.batch, m.keepAdmin, m.fromHome, m.dbFirst = false, nil, false, false, false
	m.candidates = nil
	if len(connectionTypes) > 1 {
		m.scr, m.err = scrType, ""
		return nil
	}
	return m.startScan()
}

// toServer opens the database server screen, suggesting a SQL Server found
// on this machine when the server is still blank.
func (m *Model) toServer() {
	m.scr, m.err = scrServer, ""
	m.serverFocus = 0
	m.server.Focus()
	m.database.Blur()
	if m.candidates == nil {
		m.candidates = m.be.LocalServers(m.ctx)
	}
	m.candIdx = len(m.candidates)
	if strings.TrimSpace(m.server.Value()) == "" && len(m.candidates) > 0 {
		m.server.SetValue(m.candidates[0])
		m.server.CursorEnd()
	}
	for i, c := range m.candidates {
		if strings.EqualFold(c, strings.TrimSpace(m.server.Value())) {
			m.candIdx = i
		}
	}
	m.autoTrust()
}

// autoTrust ticks "Trust the server's certificate" for a server on this
// machine (SQL Server's own self-signed certificate is normal there) and
// unticks it for another, until it's changed by hand.
func (m *Model) autoTrust() {
	if m.trustTouched {
		return
	}
	m.trustCert = m.serverIsLocal()
}

func (m *Model) serverIsLocal() bool {
	return sqllocal.IsLocal(m.server.Value(), m.hostname)
}

func (m *Model) focusServer() {
	m.server.Blur()
	m.database.Blur()
	if m.serverFocus == 0 {
		m.server.Focus()
	}
}

// afterServer follows the server screen: on Windows the screen's own account
// tries to list the server's databases first (a pick-list before the
// sign-in); otherwise, or if it can't, the sign-in comes first and lists
// them as the login it is given.
func (m *Model) afterServer() tea.Cmd {
	if m.editName != "" {
		// Editing a database's server: the same database, name and sign-in
		// on the new server; the sign-in is tried there next.
		m.draft.Server, m.draft.Port = serverAndPort(m.server.Value())
		m.draft.TrustServerCertificate = m.trustCert
		m.toSigninKeep()
		return nil
	}
	m.dbFirst = false
	m.database.SetValue("")
	if !m.windows {
		m.toSignin()
		return nil
	}
	d := configure.Draft{Server: strings.TrimSpace(m.server.Value()), TrustServerCertificate: m.trustCert,
		Auth: "windows", Mode: "create"}
	m.busy, m.err = "Looking for the databases on "+d.Server+"…", ""
	return func() tea.Msg {
		dbs, err := m.be.Databases(m.ctx, d)
		return dbListMsg{dbs, err, true}
	}
}

// listDatabases lists the server's databases as the sign-in screen's choice
// signs in, for the pick-list.
func (m *Model) listDatabases() tea.Cmd {
	d := m.signinDraft()
	m.draft = d
	m.busy, m.err = "Signing in to "+d.Server+"…", ""
	return func() tea.Msg {
		dbs, err := m.be.Databases(m.ctx, d)
		return dbListMsg{dbs, err, false}
	}
}

// toDatabase opens the pick-list: the database a product was recognised in
// is under the cursor; none listed (or listing failed: why), "Other…".
func (m *Model) toDatabase(dbs []configure.DatabaseChoice, listErr string) {
	m.scr, m.err = scrDatabase, ""
	m.dbChoices, m.dbListErr, m.dbListRaw = dbs, listErr, ""
	m.dbOther = len(dbs) == 0
	m.dbCursor = len(dbs)
	for i, d := range dbs {
		if !d.System && d.Product != "" {
			m.dbCursor = i
			break
		}
	}
	if m.dbCursor == len(dbs) {
		for i, d := range dbs {
			if !d.System {
				m.dbCursor = i
				break
			}
		}
	}
	m.focusDatabase()
}

func (m *Model) focusDatabase() {
	if m.dbOther {
		m.database.Focus()
	} else {
		m.database.Blur()
	}
}

func (m *Model) databaseKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Typing a name is a sub-step of "Other…", opened by Enter (or the
	// whole screen when no databases could be listed); Esc closes it.
	if m.dbOther {
		switch k.String() {
		case "esc":
			if len(m.dbChoices) > 0 {
				m.dbOther, m.err = false, ""
				m.focusDatabase()
				return m, nil
			}
			return m.databaseBack()
		case "enter":
			return m.databasePick(strings.TrimSpace(m.database.Value()))
		}
		var cmd tea.Cmd
		m.database, cmd = m.database.Update(k)
		m.err = ""
		return m, cmd
	}
	switch k.String() {
	case "up", "shift+tab":
		if m.dbCursor > 0 {
			m.dbCursor--
		}
	case "down", "tab":
		if m.dbCursor < len(m.dbChoices) {
			m.dbCursor++
		}
	case "esc":
		return m.databaseBack()
	case "enter":
		if m.dbCursor == len(m.dbChoices) {
			m.dbOther = true
			m.focusDatabase()
			return m, nil
		}
		return m.databasePick(m.dbChoices[m.dbCursor].Name)
	}
	return m, nil
}

func (m *Model) databaseBack() (tea.Model, tea.Cmd) {
	if m.dbFirst {
		m.scr = scrServer
	} else {
		m.scr = scrSignin
	}
	return m, nil
}

func (m *Model) databasePick(name string) (tea.Model, tea.Cmd) {
	if name == "" {
		m.err = "Type the database's name."
		return m, nil
	}
	m.database.SetValue(name)
	if m.dbFirst {
		// Picked before the sign-in: the sign-in comes next.
		m.toSignin()
		return m, nil
	}
	m.draft.Database = name
	m.draft.Name = m.newName(connectionName(name), m.draft.Server, name)
	return m, m.inspect()
}

// toSignin moves from the server screen to sign-in, starting a new draft.
func (m *Model) toSignin() {
	dbn := strings.TrimSpace(m.database.Value())
	srv := strings.TrimSpace(m.server.Value())
	m.draft = configure.Draft{Name: m.newName(connectionName(dbn), srv, dbn), Server: srv, Database: dbn,
		TrustServerCertificate: m.trustCert}
	m.arrangeSignin()
	m.toSigninKeep()
}

// newName is a new connection's name: the database's, unless another
// connection (a database of that name on another server) has it, then with
// -2, -3, …: the same database on the same server keeps its connection's.
func (m *Model) newName(base, server, database string) string {
	taken := map[string]bool{}
	for _, c := range m.be.Connections() {
		if strings.EqualFold(c.Server, server) && strings.EqualFold(c.Database, database) {
			return c.Name
		}
		taken[strings.ToLower(c.Name)] = true
	}
	name := base
	for i := 2; taken[strings.ToLower(name)]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

func (m *Model) toSigninKeep() {
	m.scr, m.err = scrSignin, ""
	m.signinFocus, m.signinOpen = 0, false
	m.adminUser.Blur()
	m.adminPass.Blur()
	if !m.keepAdmin {
		m.adminPass.SetValue("")
	}
}

// connectionName makes a connection name (letters, digits, - and _) from
// the database's name.
func connectionName(database string) string {
	var b strings.Builder
	for _, r := range database {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "database"
	}
	return b.String()
}

func (m *Model) signinKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	opt := m.signinOpts[m.signinOpt]
	fields := 0
	if opt != optWindows {
		fields = 2
	}
	// The options first: moving between them never changes the layout. An
	// option's details and login fields open as a sub-step only on Enter,
	// and Esc closes them again.
	if !m.signinOpen {
		switch k.String() {
		case "esc":
			switch {
			case m.changing || m.fromHome:
				m.scr = scrHome
			case m.fast:
				m.toFound()
			default:
				m.scr = scrServer
			}
		case "up", "shift+tab":
			for i := m.signinOpt - 1; i >= 0; i-- {
				if m.signinUsable(m.signinOpts[i]) {
					m.signinOpt = i
					break
				}
			}
		case "down", "tab":
			for i := m.signinOpt + 1; i < len(m.signinOpts); i++ {
				if m.signinUsable(m.signinOpts[i]) {
					m.signinOpt = i
					break
				}
			}
		case "enter":
			if !m.signinUsable(opt) {
				m.err = "Windows sign-in is " + m.windowsSignin() + "."
				return m, nil
			}
			m.signinOpen, m.err = true, ""
			if fields > 0 {
				m.signinFocus = 1
			}
			m.focusSignin()
		}
		return m, nil
	}
	switch k.String() {
	case "esc":
		m.signinOpen, m.signinFocus, m.err = false, 0, ""
		m.focusSignin()
		return m, nil
	case "up", "shift+tab":
		if m.signinFocus > 1 {
			m.signinFocus--
		}
		m.focusSignin()
		return m, nil
	case "down", "tab":
		if m.signinFocus < fields {
			m.signinFocus++
		}
		m.focusSignin()
		return m, nil
	case "enter":
		if m.signinFocus < fields {
			m.signinFocus++
			m.focusSignin()
			return m, nil
		}
		return m, m.signinGo()
	}
	if m.signinFocus == 1 {
		var cmd tea.Cmd
		m.adminUser, cmd = m.adminUser.Update(k)
		return m, cmd
	}
	if m.signinFocus == 2 {
		var cmd tea.Cmd
		m.adminPass, cmd = m.adminPass.Update(k)
		return m, cmd
	}
	return m, nil
}

// signinGo signs in with the chosen option.
func (m *Model) signinGo() tea.Cmd {
	if len(m.batch) > 0 {
		return m.batchInspect()
	}
	if !m.changing && strings.TrimSpace(m.draft.Database) == "" {
		return m.listDatabases()
	}
	return m.inspect()
}

func (m *Model) focusSignin() {
	m.adminUser.Blur()
	m.adminPass.Blur()
	switch m.signinFocus {
	case 1:
		m.adminUser.Focus()
	case 2:
		m.adminPass.Focus()
	}
}

// signinDraft is the draft as the sign-in screen's choice signs in.
func (m *Model) signinDraft() configure.Draft {
	d := m.draft
	d.AdminUser, d.AdminPassword, d.LoginPassword = "", "", ""
	switch m.signinOpts[m.signinOpt] {
	case optCreate:
		d.Mode, d.Auth = "create", "sql"
		if !m.changing || d.Login == "" {
			d.Login = "askchief"
		}
		d.AdminUser, d.AdminPassword = strings.TrimSpace(m.adminUser.Value()), m.adminPass.Value()
	case optWindows:
		d.Mode, d.Auth = "create", "windows"
		if !m.changing {
			d.Login = ""
		}
	case optDBA:
		d.Mode, d.Auth = "dba", "sql"
		if d.Login == "" {
			d.Login = "askchief"
		}
		d.AdminUser, d.AdminPassword = strings.TrimSpace(m.adminUser.Value()), m.adminPass.Value()
	}
	return d
}

func (m *Model) inspect() tea.Cmd {
	d := m.signinDraft()
	m.draft = d
	m.busy, m.err = "Connecting to "+d.Server+" and reading what's in "+d.Database+"…", ""
	return func() tea.Msg {
		in, err := m.be.Inspect(m.ctx, d)
		return inspectMsg{in, err}
	}
}

// modules lists the module ids in screen order, "other" last.
func (m *Model) modules() []configure.Module {
	var out []configure.Module
	for _, mod := range m.insp.Modules {
		if mod.ID == otherModule {
			continue
		}
		if len(m.rowsIn(mod.ID)) > 0 {
			out = append(out, mod)
		}
	}
	out = append(out, configure.Module{ID: otherModule, Name: "Everything else"})
	if len(m.rowsIn(techModule)) > 0 {
		out = append(out, configure.Module{ID: techModule, Name: "Technical tables"})
	}
	return out
}

// countOf: "1 table", "3 tables".
func countOf(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// tableCounts: the database's tables, and how many of them the catalog
// knows (in a module of its own, not technical).
func (m *Model) tableCounts() (all, known int) {
	for _, r := range m.rows {
		if r.Kind != "" && r.Kind != "table" {
			continue
		}
		all++
		if r.Module != otherModule && !r.Technical {
			known++
		}
	}
	return
}

// rowsIn are the rows of a module (technical tables left out of "other").
func (m *Model) rowsIn(module string) []int {
	var out []int
	for i, r := range m.rows {
		switch {
		case module == techModule:
			if !r.Technical {
				continue
			}
		case r.Module != module, r.Technical:
			continue
		}
		out = append(out, i)
	}
	return out
}

func (m *Model) modulesKey(s string) (tea.Model, tea.Cmd) {
	mods := m.modules()
	switch s {
	case "up", "k":
		if m.modCursor > 0 {
			m.modCursor--
		}
	case "down", "j":
		if m.modCursor < len(mods)-1 {
			m.modCursor++
		}
	case " ":
		m.toggleModule(mods[m.modCursor].ID)
	case "enter":
		m.curModule, m.tabCursor = mods[m.modCursor].ID, 0
		m.scr = scrTables
	case "c":
		if len(m.batch) > 0 {
			return m, m.batchModulesNext()
		}
		return m, m.review()
	case "esc":
		switch {
		case len(m.batch) > 0:
			m.batchModulesBack()
		case m.changing || m.fast:
			m.scr = scrSignin
		default:
			m.scr = scrDetected
		}
	}
	return m, nil
}

func (m *Model) toggleModule(module string) {
	idx := m.rowsIn(module)
	on := false
	for _, i := range idx {
		if m.rows[i].Read {
			on = true
			break
		}
	}
	for _, i := range idx {
		r := &m.rows[i]
		r.Read = !on
		if !r.Read {
			r.Write = false
			continue
		}
		resetColumns(r)
	}
}

// resetColumns ticks a table's columns as the catalog proposes: all but the
// excluded ones.
func resetColumns(r *configure.Row) {
	partial := false
	for j := range r.Columns {
		c := &r.Columns[j]
		c.Ticked = c.Excluded == ""
		if !c.Ticked {
			partial = true
		}
	}
	r.Partial = partial
}

func (m *Model) tablesKey(s string) (tea.Model, tea.Cmd) {
	idx := m.rowsIn(m.curModule)
	if len(idx) == 0 {
		if s == "esc" {
			m.scr = scrModules
		}
		return m, nil
	}
	switch s {
	case "up", "k":
		if m.tabCursor > 0 {
			m.tabCursor--
		}
	case "down", "j":
		if m.tabCursor < len(idx)-1 {
			m.tabCursor++
		}
	case "pgdown":
		m.tabCursor = min(m.tabCursor+10, len(idx)-1)
	case "pgup":
		m.tabCursor = max(m.tabCursor-10, 0)
	case " ":
		r := &m.rows[idx[m.tabCursor]]
		r.Read = !r.Read
		if r.Read {
			resetColumns(r)
		} else {
			r.Write = false
		}
	case "w":
		r := &m.rows[idx[m.tabCursor]]
		if r.Kind == "table" {
			r.Write = !r.Write
			if r.Write {
				r.Read = true
			}
		}
	case "enter":
		r := m.rows[idx[m.tabCursor]]
		if r.Kind == "table" && len(r.Columns) > 0 {
			m.curRow, m.colCursor = idx[m.tabCursor], 0
			m.scr = scrColumns
		}
	case "esc":
		m.scr = scrModules
	}
	return m, nil
}

func (m *Model) columnsKey(s string) (tea.Model, tea.Cmd) {
	r := &m.rows[m.curRow]
	switch s {
	case "up", "k":
		if m.colCursor > 0 {
			m.colCursor--
		}
	case "down", "j":
		if m.colCursor < len(r.Columns)-1 {
			m.colCursor++
		}
	case " ":
		c := &r.Columns[m.colCursor]
		c.Ticked = !c.Ticked
		ticked, all := 0, len(r.Columns)
		for _, c := range r.Columns {
			if c.Ticked {
				ticked++
			}
		}
		r.Partial = ticked < all
		r.Read = ticked > 0
	case "esc", "enter":
		m.scr = scrTables
	}
	return m, nil
}

// choices are the ticked rows as the session takes them.
func (m *Model) choices() []configure.Choice { return choicesOf(m.rows) }

func (m *Model) review() tea.Cmd {
	ch, err := m.be.Changes(m.draft, m.choices())
	if err != nil {
		m.err = err.Error()
		return nil
	}
	m.changes, m.showSQL, m.sqlScroll, m.savedPath, m.err = ch, false, 0, "", ""
	m.confirming = false
	m.scr = scrReview
	return textinput.Blink
}

func (m *Model) reviewKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	if m.confirming {
		// "Apply these changes to the SQL Server?": Enter applies, Esc
		// cancels.
		switch s {
		case "enter":
			m.confirming = false
			if len(m.batch) > 0 {
				return m, m.batchApply()
			}
			m.verifyOnly = false
			return m, m.apply(m.draft)
		case "esc":
			m.confirming = false
		}
		return m, nil
	}
	if len(m.batch) > 0 {
		return m.batchReviewKey(k)
	}
	dba := m.draft.Mode == "dba"
	switch s {
	case "esc":
		m.scr = scrModules
	case "v":
		m.showSQL = !m.showSQL
	case "s":
		m.saveSQL()
	case "pgdown":
		m.sqlScroll += 10
	case "pgup":
		m.sqlScroll = max(0, m.sqlScroll-10)
	case "enter":
		if dba {
			sql, err := m.be.DBAScript(m.draft, m.choices())
			if err != nil {
				m.err = err.Error()
				return m, nil
			}
			p, err := m.be.SaveScript("askchief-setup-"+m.draft.Name+".sql", sql)
			if err != nil {
				m.err = err.Error()
				return m, nil
			}
			m.scriptPath = p
			m.dbaLogin.SetValue(m.draft.Login)
			m.dbaPass.SetValue("")
			m.dbaFocus = 2
			m.dbaLogin.Blur()
			m.dbaPass.Focus()
			m.scr = scrDBA
			return m, nil
		}
		if m.changes.None() {
			m.err = "Nothing to change."
			return m, nil
		}
		m.confirming, m.err = true, ""
	}
	return m, nil
}

func (m *Model) saveSQL() {
	if m.changes == nil {
		return
	}
	sql := strings.Join(m.changes.Statements, "\n") + "\n"
	p, err := m.be.SaveScript("askchief-changes-"+m.draft.Name+".sql", sql)
	if err != nil {
		m.err = err.Error()
		return
	}
	m.savedPath = p
}

func (m *Model) apply(d configure.Draft) tea.Cmd {
	choices := m.choices()
	m.busy, m.err = "Applying the changes to "+d.Server+"…", ""
	if m.verifyOnly {
		m.busy = "Checking the login " + d.Login + "…"
	}
	return func() tea.Msg {
		if d.Mode == "existing" {
			// The DBA's login: what it can read is read first (the check
			// needs the inspection), then saved and compared with the choice.
			if _, err := m.be.Inspect(m.ctx, d); err != nil {
				return applyMsg{nil, err}
			}
		}
		if m.deferLogin() {
			d.Stage = "config"
		}
		res, err := m.be.Apply(m.ctx, d, choices)
		return applyMsg{res, err}
	}
}

func (m *Model) dbaKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.scr = scrReview
		return m, nil
	case "q":
		if m.dbaFocus == 0 {
			return m, tea.Quit
		}
	case "tab", "down", "shift+tab", "up":
		m.dbaFocus = 3 - m.dbaFocus // 1 <-> 2
		if m.dbaFocus == 1 {
			m.dbaLogin.Focus()
			m.dbaPass.Blur()
		} else {
			m.dbaPass.Focus()
			m.dbaLogin.Blur()
		}
		return m, nil
	case "enter":
		d := m.draft
		d.Mode, d.Auth = "existing", "sql"
		d.Login = strings.TrimSpace(m.dbaLogin.Value())
		d.LoginPassword = m.dbaPass.Value()
		d.AdminUser, d.AdminPassword = "", ""
		m.verifyOnly = true
		m.draft = d
		return m, m.apply(d)
	}
	var cmd tea.Cmd
	if m.dbaFocus == 1 {
		m.dbaLogin, cmd = m.dbaLogin.Update(k)
	} else {
		m.dbaPass, cmd = m.dbaPass.Update(k)
	}
	return m, cmd
}

// moduleState is a module's checkbox: " ", "x" or "~" (partly), with the
// note shown beside it.
func (m *Model) moduleState(module string) (string, int, string) {
	idx := m.rowsIn(module)
	read, partial := 0, false
	reasons, unticked := map[string]bool{}, map[string]bool{}
	var sensitive string
	for _, i := range idx {
		r := m.rows[i]
		if r.Read {
			read++
			if r.Partial {
				partial = true
				for _, c := range r.Columns {
					if !c.Ticked && c.Excluded != "" && c.Excluded != "not needed by Ask Chief" {
						reasons[c.Excluded] = true
					}
				}
			}
		} else if r.Sensitive != "" {
			if sensitive == "" {
				sensitive = r.Sensitive
			}
			unticked[r.Sensitive] = true
		}
	}
	box := " "
	switch {
	case read == 0:
	case read < len(idx) || partial:
		box = "~"
	default:
		box = "x"
	}
	note := ""
	switch {
	case read == 0 && sensitive != "":
		note = sensitive
	case partial && len(reasons) > 0:
		var rs []string
		for r := range reasons {
			rs = append(rs, r)
		}
		sort.Strings(rs)
		note = "partial: no " + strings.Join(rs, ", ")
	case partial:
		note = "partial: only the columns Ask Chief needs"
	case len(unticked) > 0:
		// Some shared, some left unticked for a reason (a catalog's
		// sensitive object, or a table its exclude patterns match).
		var rs []string
		for r := range unticked {
			rs = append(rs, r)
		}
		sort.Strings(rs)
		more := ""
		if len(rs) > 3 {
			rs, more = rs[:3], ", …"
		}
		note = "left unticked: " + strings.Join(rs, ", ") + more
	}
	if note == "" {
		for _, mod := range m.insp.Modules {
			if mod.ID == module {
				note = mod.Description
			}
		}
	}
	return box, len(idx), note
}

func (m *Model) totals() (tables, writable int) {
	for _, r := range m.rows {
		if r.Read {
			tables++
			if r.Write {
				writable++
			}
		}
	}
	return
}
