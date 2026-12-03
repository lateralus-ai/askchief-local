package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

var (
	accent   = lipgloss.AdaptiveColor{Light: "#1d4ed8", Dark: "#7aa2ff"}
	sTitle   = lipgloss.NewStyle().Bold(true)
	sHeader  = lipgloss.NewStyle().Bold(true).Foreground(accent)
	sDim     = lipgloss.NewStyle().Faint(true)
	sOK      = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#15803d", Dark: "#4ade80"})
	sWarn    = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#b45309", Dark: "#fbbf24"})
	sErr     = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#b91c1c", Dark: "#f87171"})
	sCursor  = lipgloss.NewStyle().Foreground(accent).Bold(true)
	sBox     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(0, 2)
	sKeyHelp = lipgloss.NewStyle().Faint(true)
)

// View renders the current screen.
func (m *Model) View() string {
	var b strings.Builder
	if m.showLogo() {
		b.WriteString(m.logoHeader())
	} else {
		b.WriteString(m.header())
	}
	b.WriteString("\n\n")
	b.WriteString(m.body())
	if bs := m.viewButtons(); bs != "" {
		b.WriteString("\n\n" + bs)
	}
	if m.busy != "" {
		b.WriteString("\n\n  " + sDim.Render(m.busy))
	}
	if m.err != "" {
		// Plain text: what went wrong and what to do, no alarm.
		b.WriteString("\n\n" + indent(wrap(m.err, m.textWidth()-4), 2))
		if m.errRaw != "" && m.errFor == m.err {
			b.WriteString("\n" + indent(sDim.Render(wrap("Details: "+m.errRaw, m.textWidth()-4)), 2))
		}
	}
	if m.notice != "" {
		b.WriteString("\n\n  " + sOK.Render(m.notice))
	}
	if h := m.help(); h != "" {
		b.WriteString("\n\n" + sKeyHelp.Render(" "+h))
	}
	return m.fit(b.String()) + "\n"
}

// A line of a list carries one of these invisible marks at its start, until
// fit takes them off: list lines are the only ones fit may leave out, and
// the cursor's lines always stay. The buttons' line is marked too, to keep
// it and what follows when nothing else can go.
const (
	markRow    = "\x1e"
	markCursor = "\x1d"
	markPinned = "\x1f"
)

func rowMark(selected bool) string {
	if selected {
		return markCursor
	}
	return markRow
}

// fit keeps a frame inside the terminal and takes the marks off. No line is
// wider than it: a console wraps a wider one onto lines the renderer never
// counted, and leaves them behind on the next screen, so such a line is
// wrapped here. No more lines than it is tall: a long list scrolls within
// the space left, the cursor's row always in view, "↑ more" and "↓ more"
// where rows are left out; the header, a summary, the buttons and the keys
// are never left out.
func (m *Model) fit(frame string) string {
	type line struct {
		text string
		mark string
	}
	var lines []line
	for _, l := range strings.Split(frame, "\n") {
		mark := ""
		if l != "" && strings.Contains(markRow+markCursor+markPinned, l[:1]) {
			mark, l = l[:1], l[1:]
		}
		if m.width > 0 && ansi.StringWidth(l) > m.width-1 {
			// Wrapped here, so each piece is a line the renderer counts.
			l = ansi.Wrap(l, m.width-1, "")
		}
		for _, piece := range strings.Split(l, "\n") {
			lines = append(lines, line{piece, mark})
		}
	}
	out := func(ls []line) string {
		texts := make([]string, len(ls))
		for i, l := range ls {
			texts[i] = l.text
		}
		return strings.Join(texts, "\n")
	}
	room := m.height - 1
	if m.height <= 0 || len(lines) <= room {
		return out(lines)
	}
	var rows []int
	cFirst, cLast := -1, -1
	for i, l := range lines {
		if l.mark == markRow || l.mark == markCursor {
			if l.mark == markCursor {
				if cFirst < 0 {
					cFirst = len(rows)
				}
				cLast = len(rows)
			}
			rows = append(rows, i)
		}
	}
	if len(rows) > 0 {
		if cFirst < 0 {
			cFirst, cLast = 0, 0
		}
		n, excess := len(rows), len(lines)-room
		start, end, top, bot := 0, n, 0, 0
		for range 3 {
			w := max(1, n-excess-top-bot, cLast-cFirst+1)
			w = min(w, n)
			start = max(0, min(cFirst-(w-(cLast-cFirst+1))/2, n-w))
			end = start + w
			top, bot = 0, 0
			if start > 0 {
				top = 1
			}
			if end < n {
				bot = 1
			}
		}
		more := func(t string) line { return line{"    " + sDim.Render(t), ""} }
		var kept []line
		r := 0
		for i, l := range lines {
			if r < n && rows[r] == i {
				switch {
				case r < start:
					if r == 0 {
						kept = append(kept, more("↑ more"))
					}
				case r >= end:
					if r == end {
						kept = append(kept, more("↓ more"))
					}
				default:
					kept = append(kept, l)
				}
				r++
				continue
			}
			kept = append(kept, l)
		}
		lines = kept
	}
	if len(lines) > room {
		// Still too tall (a tiny terminal): the body's own text goes, from
		// its top down, then the other rows; the header, the cursor's row,
		// the buttons and what follows them stay.
		tail := len(lines)
		for i, l := range lines {
			if l.mark == markPinned {
				tail = i
				break
			}
		}
		if tail == len(lines) && m.help() != "" {
			tail = len(lines) - 1
		}
		cut := len(lines) - room
		drop := map[int]bool{}
		for _, kind := range []string{"", markRow} {
			for i := 2; i < tail && cut > 0; i++ {
				if lines[i].mark == kind && !drop[i] {
					drop[i] = true
					cut--
				}
			}
		}
		var kept []line
		for i, l := range lines {
			if !drop[i] {
				kept = append(kept, l)
			}
		}
		lines = kept
	}
	return out(lines)
}

func (m *Model) textWidth() int {
	if m.width <= 0 {
		return 78
	}
	return min(m.width-2, 100)
}

func (m *Model) header() string {
	name := "Ask Chief bridge"
	if m.bridgeName != "" {
		name += " · " + m.bridgeName
	}
	return " " + sHeader.Render(name)
}

// step heads a screen with its place on the path actually taken: six
// steps by hand, three from "Found on this machine" or when changing a
// database (sign-in, what Ask Chief may read, review).
func (m *Model) step(n int, title string) string {
	return " " + sTitle.Render(fmt.Sprintf("Step %d of %d · %s", n, m.totalSteps(), title))
}

func (m *Model) short() bool { return m.fast || m.changing || len(m.batch) > 0 }

func (m *Model) totalSteps() int {
	if m.short() {
		return 3
	}
	return 6
}

func (m *Model) modulesStep() int {
	if m.short() {
		return 2
	}
	return 5
}

func (m *Model) reviewStep() int {
	if m.short() {
		return 3
	}
	return 6
}

func (m *Model) body() string {
	switch m.scr {
	case scrCode:
		if m.newCode {
			return m.viewNewCode()
		}
		return m.viewCode()
	case scrNewBridge:
		return m.viewNewBridge()
	case scrHome:
		return m.viewHome()
	case scrType:
		return m.viewType()
	case scrFindLogin:
		return m.viewFindLogin()
	case scrFound:
		return m.viewFound()
	case scrCheck:
		return m.viewCheck()
	case scrServer:
		return m.viewServer()
	case scrSignin:
		return m.viewSignin()
	case scrDatabase:
		return m.viewDatabase()
	case scrDetected:
		return m.viewDetected()
	case scrModules:
		return m.viewModules()
	case scrDB:
		return m.viewDB()
	case scrRemoveDB:
		return m.viewRemoveDB()
	case scrTables:
		return m.viewTables()
	case scrColumns:
		return m.viewColumns()
	case scrReview:
		return m.viewReview()
	case scrDBA:
		return m.viewDBA()
	case scrApplied:
		return m.viewApplied()
	case scrRun:
		return m.viewRun()
	case scrDone:
		return m.viewDone()
	case scrRemove:
		return m.viewRemove()
	case scrRemoved:
		return m.viewRemoved()
	}
	return ""
}

func (m *Model) viewRemove() string {
	var b strings.Builder
	name := m.bridgeName
	if name == "" {
		name = "this bridge"
	}
	b.WriteString(" " + sTitle.Render("Remove the bridge from this server") + "\n\n")
	b.WriteString("  This will:\n")
	if m.serviceInstalled {
		b.WriteString("    • stop and uninstall the service\n")
	}
	for _, c := range m.bridgeLogins() {
		what := "it created"
		if c.Auth == "windows" {
			what = "of its Windows sign-in"
		}
		b.WriteString(fmt.Sprintf("    • drop the SQL login \"%s\" %s on %s  ", loginName(c), what, c.Server) + sDim.Render("(needs the SQL admin login once)") + "\n")
	}
	for _, c := range m.be.Connections() {
		if !c.CreatedLogin && c.Auth != "windows" {
			b.WriteString("    " + sDim.Render(fmt.Sprintf("· the login %q on %s is left alone: the setup didn't create it", c.Login, c.Server)) + "\n")
		}
	}
	b.WriteString("    • delete its settings from this server\n")
	b.WriteString("    • tell Ask Chief to revoke it\n\n")
	i := 0
	if len(m.bridgeLogins()) > 0 {
		if m.windows {
			b.WriteString(indent(wrap("Leave the login empty to use your Windows account.", m.textWidth()-4), 2) + "\n")
		}
		b.WriteString(field("Admin login", m.rmAdminUser.View(), m.rmFocus == 0) + "\n")
		b.WriteString(field("Password", m.rmAdminPass.View(), m.rmFocus == 1) + "\n\n")
		i = 2
	}
	b.WriteString("  To continue, type the bridge's name (" + name + "):  ")
	if m.rmFocus == i {
		b.WriteString(sCursor.Render(m.rmName.View()))
	} else {
		b.WriteString(m.rmName.View())
	}
	return b.String()
}

func (m *Model) viewRemoved() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Removed") + "\n\n")
	for _, l := range m.rmDone {
		b.WriteString("  " + l + "\n")
	}
	b.WriteString("\n  " + sDim.Render("The next time you run askchief-bridge, it starts fresh with a setup code."))
	return b.String()
}

func (m *Model) help() string {
	if m.busy != "" {
		return ""
	}
	switch m.scr {
	case scrCode:
		if m.newCode {
			return "Enter check the code · Esc back"
		}
		if m.enrolled {
			return "Enter next · Ctrl+C quit"
		}
		return "Enter check the code · Ctrl+C quit"
	case scrHome:
		if m.canInstallFromHome() {
			return "↑↓ move · Enter open · i install the service · r remove the bridge · q quit"
		}
		if m.restartService != nil {
			return "↑↓ move · Enter open · R restart the service · r remove the bridge · q quit"
		}
		if m.isRevoked() {
			return "n enter a new setup code · r remove the bridge from this server · q quit"
		}
		return "↑↓ move · Enter open · r remove the bridge from this server · q quit"
	case scrRemove:
		return "Tab next field · Enter continue · Esc back"
	case scrRemoved:
		return "Enter exit"
	case scrType:
		return "Enter next · Esc back · q quit"
	case scrFindLogin:
		return "Tab next field · Enter look · Esc set it up by hand"
	case scrCheck:
		if m.checkFocus > 0 {
			return "Tab next field · Enter sign in · Esc back to the choices"
		}
		return "↑↓ choose · Enter choose · Esc back"
	case scrFound:
		if m.knownCount() > 1 {
			return "Space tick · Enter set up the ticked ones · ↑↓ choose · Esc back"
		}
		return "Enter set it up · ↑↓ choose · Esc back"
	case scrServer:
		if len(m.candidates) > 1 && m.serverFocus == 0 {
			return "←/→ switch server · Tab next field · Space tick · Enter next · Esc back"
		}
		return "Tab next field · Space tick · Enter next · Esc back"
	case scrDatabase:
		if m.dbOther && len(m.dbChoices) > 0 {
			return "Type the name · Enter next · Esc back to the list"
		}
		if m.dbOther {
			return "Type the name · Enter next · Esc back"
		}
		return "↑↓ choose · Enter next · Esc back"
	case scrSignin:
		switch {
		case !m.signinOpen:
			return "↑↓ choose · Enter choose · Esc back"
		case m.signinOpts[m.signinOpt] == optWindows:
			return "Enter continue · Esc back to the choices"
		}
		return "Tab next field · Enter sign in · Esc back to the choices"
	case scrDetected:
		return "Enter next · Esc back"
	case scrModules:
		return "↑↓ move · Space tick · Enter see tables · c continue · Esc back"
	case scrDB:
		return "↑↓ choose · Enter open · x remove this database · Esc back"
	case scrRemoveDB:
		return "Tab next field · Enter remove · g give me the SQL instead · Esc cancel"
	case scrTables:
		return "↑↓ move · Space read · w write · Enter columns · Esc back"
	case scrColumns:
		return "↑↓ move · Space tick · Esc back"
	case scrReview:
		if m.draft.Mode == "dba" {
			return "v view the SQL · Enter save the script · Esc back"
		}
		if m.confirming {
			return "Enter apply · Esc cancel"
		}
		return "Tab/←→ choose · Enter press · v view the SQL · s save it to a file · Esc back"
	case scrDBA:
		return "Tab next field · Enter check · Esc back"
	case scrApplied:
		return "Enter next"
	case scrRun:
		return "↑↓ choose · Enter go"
	case scrDone:
		return "Enter exit"
	}
	return ""
}

func (m *Model) viewCode() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Ask Chief bridge setup") + "\n\n")
	b.WriteString("  Setup code:  " + m.code.View() + "\n\n")
	b.WriteString("  " + sDim.Render("(Ask Chief → Connectors → Organization → Bridges → New bridge)"))
	if m.enrolled {
		who := "✓ This is \"" + m.bridgeName + "\""
		if m.orgName != "" {
			who += ", for " + m.orgName
		}
		b.WriteString("\n\n  " + sOK.Render(who))
		b.WriteString("\n\n" + indent(wrap("The bridge lets Ask Chief read only the database tables you choose next. It connects out to Ask Chief; no port is opened on this server.", m.textWidth()-4), 2))
	}
	return b.String()
}

func (m *Model) viewHome() string {
	var b strings.Builder
	bridge := m.bridgeName
	if bridge == "" {
		bridge = "This bridge"
	}
	b.WriteString(field("Bridge", bridge, false) + "\n")
	if m.orgName != "" {
		b.WriteString(field("Organization", m.orgName, false) + "\n")
	}
	if m.serviceState != nil {
		state := m.serviceState()
		if state == "running" {
			state = sOK.Render("✓ running")
		}
		b.WriteString(field("Service", state, false) + "\n")
	}
	st := m.be.Status()
	if m.revoked.Load() {
		st.Revoked = true // Ask Chief said so, whatever the status file says
	}
	if st.Revoked {
		b.WriteString(field("Registered", sErr.Render("✗ revoked in Ask Chief"), false) + "\n")
	} else {
		b.WriteString(field("Registered", sOK.Render("✓ with Ask Chief"), false) + "\n")
	}
	b.WriteString(field("Running", m.runningLine(st), false) + "\n")
	if st.Version != "" || st.Update != "" {
		line := st.Version
		if st.Update != "" {
			line = strings.TrimPrefix(line+" · "+sDim.Render(st.Update), " · ")
		}
		b.WriteString(field("Version", line, false) + "\n")
	}
	if st.Newer != "" {
		b.WriteString("  " + sWarn.Render(newerNote(st.Newer)) + "\n")
	}
	b.WriteString("\n  " + sTitle.Render("Databases this bridge reads") + "\n")
	conns := m.be.Connections()
	if len(conns) == 0 {
		b.WriteString("    " + sDim.Render("None yet. Add the database Ask Chief should read.") + "\n")
	}
	for i, c := range conns {
		parts := []string{serverText(c.Server, c.Port)}
		if c.Product != "" {
			parts = append(parts, c.Product)
		}
		parts = append(parts, countOf(c.Objects, "table"))
		line := fmt.Sprintf("%-10s %s", c.Database, strings.Join(parts, " · "))
		b.WriteString(m.item(i == m.homeCursor, line) + "\n")
	}
	for _, sk := range m.be.Skipped() {
		line := fmt.Sprintf("%-10s %s · %s", sk.Database, sk.Server, sk.Why)
		b.WriteString("    " + sErr.Render("✗ "+line) + "\n")
	}
	rem := m.remaining()
	for k, f := range rem {
		line := fmt.Sprintf("+ %s found in %s: add it", f.Product, f.Database)
		if f.Unread {
			line = fmt.Sprintf("+ %s on %s: check what it is", f.Database, f.Server)
		}
		b.WriteString(m.item(m.homeCursor == len(conns)+k, line) + "\n")
	}
	b.WriteString(m.item(m.homeCursor == len(conns)+len(rem), "+ Add a database"))
	return b.String()
}

// runningLine says whether the bridge runs, and what to do if it doesn't. Only
// a bridge that should be running but isn't (or was revoked) reads as a
// problem; one still being set up says what starts it.
func (m *Model) runningLine(st Status) string {
	reason := func() string {
		if st.Reason != "" {
			return st.Reason
		}
		return "not running"
	}
	switch {
	case st.Revoked:
		return sErr.Render("✗ this bridge was revoked in Ask Chief: enter a new setup code (n), or remove it (r)")
	case st.Online && m.serviceConfig:
		return sOK.Render("● online as a service")
	case st.Online && m.serviceInstalled && m.service != "":
		return sOK.Render("● online as a " + m.service)
	case st.Online && m.service == "":
		return sOK.Render("● online")
	case st.Online:
		return sOK.Render("● online in a window")
	case m.serviceInstalled || st.Unreachable:
		return "● offline: " + reason()
	case m.service == "":
		return sDim.Render("not yet: start the bridge to connect it")
	case len(m.be.Connections()) == 0:
		return sDim.Render("not yet: it starts once you add a database and install it")
	default:
		return sDim.Render("not yet: install it as a service (i)")
	}
}

func (m *Model) item(selected bool, text string) string {
	// While a button is chosen, the screen shows no cursor of its own.
	if selected && m.onBtn == 0 {
		return markCursor + "  " + sCursor.Render("▸ "+text)
	}
	return rowMark(selected) + "    " + text
}

func (m *Model) viewType() string {
	name := m.bridgeName
	if name == "" {
		name = "This bridge"
	}
	return " " + sTitle.Render(name+" · new database") + "\n\n" +
		"  What should it connect to?\n\n" +
		"  " + sCursor.Render("◉") + " SQL Server  " + sDim.Render("(e.g. Benefit ERP, DANAOS)") + "\n" +
		"  " + sDim.Render("○ More types coming")
}

func (m *Model) viewServer() string {
	box := "[ ]"
	if m.trustCert {
		box = "[x]"
	}
	out := m.step(1, "Database server") + "\n\n" +
		field("Server", m.server.View(), m.serverFocus == 0) + "\n"
	switch {
	case len(m.candidates) == 1:
		out += indent(sDim.Render("Found on this machine"), 15) + "\n"
	case len(m.candidates) > 1:
		found := "Found on this machine: " + strings.Join(m.candidates, ", ")
		if m.serverFocus == 0 {
			found += "  (←/→ switch, or type another)"
		}
		out += indent(sDim.Render(wrap(found, m.textWidth()-18)), 15) + "\n"
	}
	hint := "Tick it when the SQL Server uses its own self-signed certificate (common; the connection is still encrypted). A named instance is written SERVER\\INSTANCE."
	if m.serverIsLocal() {
		hint = "Ticked for a SQL Server on this machine: it normally uses its own self-signed certificate, and the connection is still encrypted."
	}
	return out +
		field("", box+" Trust the server's certificate", m.serverFocus == 1) + "\n" +
		indent(sDim.Render(wrap(hint, m.textWidth()-18)), 15)
}

func field(label, value string, focused bool) string {
	l := fmt.Sprintf("  %-12s", label)
	if focused {
		l = sCursor.Render(l)
	}
	return l + " " + value
}

func (m *Model) viewSignin() string {
	var b strings.Builder
	b.WriteString(m.step(m.signinStep(), "How the bridge reads "+m.dbLabel()) + "\n\n")
	b.WriteString("  " + sWarn.Render("⚠ Setting this up CHANGES your SQL Server. Nothing is changed until you") + "\n")
	b.WriteString("  " + sWarn.Render("  confirm on the review screen, and you'll see every change first.") + "\n\n")
	if m.signinOpen {
		return b.String() + m.viewSigninOpen()
	}
	recommended := m.signinOpts[0]
	if m.integratedOnly && m.signinUsable(optWindows) {
		recommended = optWindows
	}
	for i, opt := range m.signinOpts {
		title, line := m.signinWords(opt)
		usable := m.signinUsable(opt)
		if opt == recommended && usable && !m.changing {
			title += "  " + sDim.Render("(recommended)")
		}
		if !usable {
			title = sDim.Render(title + "  (" + m.windowsSignin() + ")")
			line = sDim.Render(line)
		}
		b.WriteString(m.item(i == m.signinOpt, title) + "\n")
		b.WriteString(indent(wrap(line, m.textWidth()-8), 6) + "\n")
		if opt == optCreate && m.integratedOnly {
			b.WriteString("      " + sWarn.Render("This SQL Server only accepts Windows sign-in.") + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// signinWords: an option's title and its one-line description.
func (m *Model) signinWords(opt string) (title, line string) {
	switch opt {
	case optWindows:
		return "Windows sign-in, no password", "The bridge signs in as NT SERVICE\\askchief-bridge."
	case optCreate:
		if m.changing {
			return "Sign in as an administrator to change what's shared", "Changes the grants of the bridge's login \"" + m.draft.Login + "\"."
		}
		return "A dedicated SQL Server login \"askchief\"", "For a SQL Server on another machine, or one without Windows sign-in."
	case optDBA:
		return "Change nothing: give me the SQL for our DBA", "Your DBA reviews and runs the script."
	}
	return opt, ""
}

// viewSigninOpen: the chosen option's details and fields, after Enter.
func (m *Model) viewSigninOpen() string {
	var b strings.Builder
	opt := m.signinOpts[m.signinOpt]
	title, _ := m.signinWords(opt)
	b.WriteString("  " + sCursor.Render(title) + "\n\n")
	var desc string
	switch opt {
	case optWindows:
		desc = "Creates the login NT SERVICE\\askchief-bridge (no password) and a user for it in " + m.dbLabel() + ", then grants it read access to the tables you choose. Your own Windows account must be a SQL Server administrator."
		if m.service != "" && !m.serviceInstalled {
			desc += " That account exists once the bridge is installed as a service, so its login is set up right after installing."
		}
	case optCreate:
		desc = "Creates a new login \"askchief\" and a user for it in " + m.dbLabel() + ", then grants it read access to the tables you choose. Needs an administrator's login once; its password is never saved."
		if m.changing {
			desc = "Changes the grants of the bridge's login \"" + m.draft.Login + "\" to match your choices. Needs an administrator's login once; its password is never saved."
		}
		if m.integratedOnly {
			desc += " This SQL Server only accepts Windows sign-in, so a SQL login can't be used here."
		}
	case optDBA:
		desc = "You choose the tables as normal; the setup saves the script for your DBA to review and run. A login that can see the database is used only to list its tables."
	}
	b.WriteString(indent(wrap(desc, m.textWidth()-4), 2) + "\n\n")
	if opt != optWindows {
		label := "Admin login"
		if opt == optDBA {
			label = "Login"
		}
		b.WriteString(field("  "+label, m.adminUser.View(), m.signinFocus == 1) + "\n")
		b.WriteString(field("  Password", m.adminPass.View(), m.signinFocus == 2))
	}
	return strings.TrimRight(b.String(), "\n")
}

// dbLabel names the database on the sign-in screen: "the database" until one
// is chosen.
func (m *Model) dbLabel() string {
	if len(m.batch) > 0 {
		return strings.Join(m.jobNames(m.serverJobs()), " and ")
	}
	if d := strings.TrimSpace(m.draft.Database); d != "" {
		return d
	}
	return "the database"
}

// signinStep and databaseStep: the database is picked before the sign-in
// when the screen's own Windows account could list them, after it
// otherwise.
func (m *Model) signinStep() int {
	switch {
	case m.short():
		return 1
	case m.dbFirst:
		return 3
	}
	return 2
}

func (m *Model) databaseStep() int { return 5 - m.signinStep() }

func (m *Model) viewDatabase() string {
	var b strings.Builder
	b.WriteString(m.step(m.databaseStep(), "Which database") + "\n\n")
	if m.dbListErr != "" {
		b.WriteString("  " + sWarn.Render(wrap("The databases couldn't be listed: "+m.dbListErr, m.textWidth()-4)) + "\n")
		if m.dbListRaw != "" {
			b.WriteString("  " + sDim.Render(wrap("Details: "+m.dbListRaw, m.textWidth()-4)) + "\n")
		}
		b.WriteString("  Type its name below.\n\n")
	} else {
		b.WriteString("  Databases on " + strings.TrimSpace(m.server.Value()) + ":\n\n")
	}
	nameW := 10
	for _, d := range m.dbChoices {
		nameW = max(nameW, lipgloss.Width(d.Name))
	}
	for i, d := range m.dbChoices {
		note := ""
		_, setUp := m.setUp(d.Name)
		switch {
		case setUp:
			note = sDim.Render("already set up")
		case d.Product != "":
			note = sOK.Render("looks like " + d.Product)
		case d.System:
			note = sDim.Render("system")
		}
		line := fmt.Sprintf("%-*s  ", nameW, d.Name) + note
		if d.System && d.Product == "" {
			line = sDim.Render(fmt.Sprintf("%-*s  ", nameW, d.Name)) + note
		}
		b.WriteString(m.item(i == m.dbCursor, line) + "\n")
	}
	if len(m.dbChoices) == 0 {
		b.WriteString(field("Name", m.database.View(), true))
		return b.String()
	}
	b.WriteString(m.item(m.dbCursor == len(m.dbChoices), "Other…"))
	if m.dbOther {
		b.WriteString("\n" + field("  Name", m.database.View(), true))
	}
	return b.String()
}

func (m *Model) viewDetected() string {
	var b strings.Builder
	b.WriteString(m.step(4, "What's in "+m.draft.Database) + "\n\n")
	if p := m.insp.Product; p != nil {
		b.WriteString("  " + sOK.Render(fmt.Sprintf("This looks like %s (%d of %d characteristic tables found).", p.Name, p.Found, p.Of)) + "\n")
		b.WriteString("  Ask Chief has suggested the parts it needs. You decide next.")
	} else {
		b.WriteString("  This isn't a system Ask Chief knows. Nothing is suggested; choose the tables yourself.")
	}
	return b.String()
}

func (m *Model) viewModules() string {
	var b strings.Builder
	title := "What Ask Chief may read"
	if len(m.batch) > 0 {
		title = fmt.Sprintf("%s · %s · %s (%d of %d)", title, m.batch[m.bi].product, m.draft.Database, m.bi+1, len(m.batch))
	}
	b.WriteString(m.step(m.modulesStep(), title) + "\n\n")
	all, known := m.tableCounts()
	intro := fmt.Sprintf("%s has %s. Ask Chief knows what %d of them hold and suggests the ones it needs; nothing else is shared unless you tick it.",
		m.draft.Database, countOf(all, "table"), known)
	b.WriteString(indent(wrap(intro, m.textWidth()-4), 2) + "\n\n")
	mods := m.modules()
	nameW := 0
	for _, mod := range mods {
		nameW = max(nameW, lipgloss.Width(mod.Name))
	}
	for i, mod := range mods {
		box, n, note := m.moduleState(mod.ID)
		label := mod.Name
		count := countOf(n, "table")
		switch mod.ID {
		case otherModule:
			// With the catalog's pretick_rest, some of them are shared.
			if box == " " {
				count = countOf(n, "table") + " Ask Chief doesn't use  " + sDim.Render("(Enter to browse)")
			} else {
				count = countOf(n, "other table") + "  " + sDim.Render("(Enter to browse)")
			}
		case techModule:
			count = countOf(n, "report and log table") + "  " + sDim.Render("(Enter to browse)")
		}
		line := fmt.Sprintf("[%s] %-*s  %-10s", box, nameW, label, count)
		// A module's note (its description, why it is unticked, what a
		// partial one leaves out) is plain dim text, wrapped under itself.
		b.WriteString(m.itemNote(i == m.modCursor, line, note) + "\n")
	}
	if w := m.technicalWarning(); w != "" {
		b.WriteString("\n" + indent(sWarn.Render(wrap(w, m.textWidth()-4)), 2) + "\n")
	}
	tables, writable := m.totals()
	access := "read only"
	if writable > 0 {
		access = fmt.Sprintf("%d writable", writable)
	}
	b.WriteString("  " + strings.Repeat("─", min(m.textWidth()-4, 74)) + "\n")
	b.WriteString(fmt.Sprintf("  %d of %s shared · %s", tables, countOf(all, "table"), access))
	return b.String()
}

// technicalWarning says what ticking technical tables means, while any is
// ticked: the ERP rebuilds them (taking their grant), and the bridge then
// stops sharing them.
func (m *Model) technicalWarning() string {
	n := 0
	for _, r := range m.rows {
		if r.Technical && r.Read {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("⚠ %s ticked. The ERP may recreate these tables; their access is lost when it does, and the bridge then stops sharing them (tick them again here to restore).",
		countOf(n, "technical table"))
}

func (m *Model) moduleName(id string) string {
	for _, mod := range m.modules() {
		if mod.ID == id {
			return mod.Name
		}
	}
	return id
}

func (m *Model) viewTables() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render(m.moduleName(m.curModule)) + "\n\n")
	if m.curModule == techModule {
		if w := m.technicalWarning(); w != "" {
			b.WriteString(indent(sWarn.Render(wrap(w, m.textWidth()-4)), 2) + "\n\n")
		}
	}
	idx := m.rowsIn(m.curModule)
	descW := m.tableDescWidth()
	// The rows around the cursor: the frame scrolls them to the
	// terminal's height.
	start, end := m.near(m.tabCursor, len(idx))
	b.WriteString(m.beyond(start > 0))
	for p := start; p < end; p++ {
		r := m.rows[idx[p]]
		box := " "
		if r.Read {
			box = "x"
			if r.Partial {
				box = "~"
			}
		}
		write := "[ ] Write"
		if r.Write {
			write = "[x] Write"
		}
		if r.Kind != "table" {
			write = sDim.Render("function")
		}
		desc, dim := m.tableDesc(r), !r.Read && r.Sensitive != ""
		// The description wraps within its column; Write stays on the
		// first line. Padded first, styled after: a style's codes would
		// count as width.
		parts := strings.Split(wrap(desc, descW), "\n")
		cell := func(t string) string {
			t = fmt.Sprintf("%-*s", descW, t)
			if dim {
				return sDim.Render(t)
			}
			return t
		}
		line := fmt.Sprintf("[%s] %-22s %s %s", box, trunc(r.Name, 22), cell(parts[0]), write)
		b.WriteString(m.item(p == m.tabCursor, line) + "\n")
		for _, more := range parts[1:] {
			b.WriteString(rowMark(p == m.tabCursor) + strings.Repeat(" ", 4+4+23) + strings.TrimRight(cell(more), " ") + "\n")
		}
	}
	b.WriteString(m.beyond(end < len(idx)))
	return strings.TrimRight(b.String(), "\n")
}

// tableDesc is a table's description on the tables screen: what it holds,
// how many of its columns are shared, or why it is left unticked.
func (m *Model) tableDesc(r configure.Row) string {
	desc := r.Purpose
	if r.Partial && r.Read {
		n := 0
		for _, c := range r.Columns {
			if c.Ticked {
				n++
			}
		}
		desc = fmt.Sprintf("%d of %d columns", n, len(r.Columns))
	}
	if !r.Read && r.Sensitive != "" {
		desc = r.Sensitive
	}
	if r.New {
		desc = "new · " + desc
	}
	return desc
}

// tableDescWidth is the description column's width on the tables screen:
// what the terminal leaves after the box, the name and the Write column.
func (m *Model) tableDescWidth() int {
	return max(20, m.textWidth()-4-4-23-1-10)
}

// itemNote is a list item followed by its note in plain dim text, the note
// wrapped to the terminal's width with a hanging indent under its first
// line, so a long one is never cut at the right edge.
func (m *Model) itemNote(selected bool, line, note string) string {
	first := m.item(selected, line)
	if note == "" {
		return first
	}
	at := 4 + lipgloss.Width(line) + 1
	room := m.textWidth() - at
	if room < 24 {
		// Too narrow beside the line: the note goes under it.
		at, room = 8, m.textWidth()-8
	}
	parts := strings.Split(wrap(note, room), "\n")
	pad := rowMark(selected) + strings.Repeat(" ", at)
	var b strings.Builder
	if at == 8 {
		b.WriteString(first)
		for _, p := range parts {
			b.WriteString("\n" + pad + sDim.Render(p))
		}
		return b.String()
	}
	b.WriteString(first + " " + sDim.Render(parts[0]))
	for _, p := range parts[1:] {
		b.WriteString("\n" + pad + sDim.Render(p))
	}
	return b.String()
}

func (m *Model) listHeight() int {
	if m.height <= 0 {
		return 16
	}
	return max(5, m.height-10)
}

// near is the part of a long list worth drawing: more than a screen's
// rows on each side of the cursor (the frame shows at most a screen).
func (m *Model) near(cursor, n int) (int, int) {
	if m.height <= 0 {
		return 0, n
	}
	return window(cursor, n, 2*m.height+4)
}

// beyond is a row standing for the rows not drawn at that end, so the
// frame says "↑ more" or "↓ more" there.
func (m *Model) beyond(more bool) string {
	if !more {
		return ""
	}
	return markRow + "\n"
}

// window picks the visible slice of a list around the cursor.
func window(cursor, n, h int) (int, int) {
	if n <= h {
		return 0, n
	}
	start := cursor - h/2
	start = max(0, min(start, n-h))
	return start, start + h
}

func (m *Model) viewColumns() string {
	r := m.rows[m.curRow]
	var b strings.Builder
	b.WriteString(" " + sTitle.Render(r.Name+" · columns") + "\n\n")
	start, end := m.near(m.colCursor, len(r.Columns))
	b.WriteString(m.beyond(start > 0))
	for p := start; p < end; p++ {
		c := r.Columns[p]
		box := " "
		if c.Ticked {
			box = "x"
		}
		line := fmt.Sprintf("[%s] %-28s", box, c.Name)
		b.WriteString(m.itemNote(p == m.colCursor, line, c.Excluded) + "\n")
	}
	b.WriteString(m.beyond(end < len(r.Columns)))
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) viewReview() string {
	if len(m.batch) > 0 {
		return m.viewBatchReview()
	}
	c := m.changes
	var b strings.Builder
	b.WriteString(m.step(m.reviewStep(), "Review") + "\n\n")
	what := "read " + countOf(c.AllTables(), "table")
	if c.Partial > 0 {
		what += fmt.Sprintf(" (%d of them limited to some columns)", c.Partial)
	}
	warn := ""
	if w := m.technicalWarning(); w != "" {
		warn = indent(sWarn.Render(wrap(w, m.textWidth()-4)), 2) + "\n"
	}
	if m.draft.Mode == "dba" {
		b.WriteString("  " + sOK.Render("Nothing will be changed on "+c.Server+".") + "\n\n")
		b.WriteString("  The script for your DBA creates the login \"" + c.Login + "\" and its user in " + c.Database + ",\n")
		b.WriteString("  and lets it " + what + ". Enter saves it to a file.\n")
		if warn != "" {
			b.WriteString("\n" + warn)
		}
		return b.String()
	}
	if c.None() {
		if m.serverEdited() {
			old, _ := m.connNamed(m.editName)
			b.WriteString("  Nothing is changed on SQL Server: the login already has exactly this access.\n\n")
			b.WriteString("  The bridge reads " + m.draft.Name + " at " + sTitle.Render(serverText(m.draft.Server, m.draft.Port)) +
				" from now on (it was " + serverText(old.Server, old.Port) + ").\n")
			b.WriteString("  Apply saves it" + m.restartNote() + ".")
			b.WriteString(m.confirmBox(""))
			return b.String()
		}
		b.WriteString("  Nothing to change: the login already has exactly this access.")
		return b.String()
	}
	b.WriteString("  These changes will be made to SQL Server " + sTitle.Render(c.Server) + ":\n")
	lines := changeLines(c)
	for _, l := range lines {
		b.WriteString("    • " + l + "\n")
	}
	b.WriteString("    " + sDim.Render("Nothing else is changed: no tables, data, roles or other logins.") + "\n\n")
	b.WriteString("  Ask Chief will then be able to " + what)
	if c.Writable == 0 {
		b.WriteString(", and change nothing.")
	} else {
		b.WriteString(fmt.Sprintf(", and write to %d table%s (writes stay off in Ask Chief).", c.Writable, plural(c.Writable)))
	}
	b.WriteString("\n")
	if warn != "" {
		b.WriteString("\n" + warn)
	}
	if m.showSQL {
		b.WriteString("\n" + m.sqlView(c.Statements) + "\n")
	} else {
		b.WriteString("\n  " + sDim.Render(fmt.Sprintf("v view the exact SQL (%d lines)   s save it to a file", len(c.Statements))) + "\n")
	}
	if m.savedPath != "" {
		b.WriteString("  " + sOK.Render("Saved: "+m.savedPath) + "\n")
	}
	b.WriteString(m.confirmBox(c.Server))
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) sqlView(statements []string) string {
	h := max(4, m.listHeight()-6)
	start := min(m.sqlScroll, max(0, len(statements)-h))
	end := min(len(statements), start+h)
	var b strings.Builder
	for _, s := range statements[start:end] {
		b.WriteString(markRow + "    " + sDim.Render(trunc(s, m.textWidth()-6)) + "\n")
	}
	if len(statements) > h {
		b.WriteString("    " + sDim.Render(fmt.Sprintf("lines %d–%d of %d · PgUp/PgDn", start+1, end, len(statements))))
	}
	return strings.TrimRight(b.String(), "\n")
}

func partialText(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d of them limited to some columns)", n)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (m *Model) viewDBA() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("For your DBA") + "\n\n")
	b.WriteString("  " + sOK.Render("Saved: "+m.scriptPath) + "\n")
	b.WriteString(indent(wrap("It creates a login, a user in "+m.draft.Database+", and grants read access to the tables you chose; each part is commented. Nothing has been changed.", m.textWidth()-4), 2) + "\n\n")
	b.WriteString("  When your DBA has run it, enter the login they created:\n")
	b.WriteString(field("    Login", m.dbaLogin.View(), m.dbaFocus == 1) + "\n")
	b.WriteString(field("    Password", m.dbaPass.View(), m.dbaFocus == 2) + "\n\n")
	b.WriteString("  " + sDim.Render("Not run yet? Press Ctrl+C and run askchief-bridge configure again later."))
	return b.String()
}

func (m *Model) viewApplied() string {
	if len(m.batch) > 0 {
		return m.viewBatchApplied()
	}
	r := m.result
	var b strings.Builder
	if m.verifyOnly {
		b.WriteString(" " + sTitle.Render("Checking the DBA's login") + "\n")
	} else {
		if m.deferLogin() {
			b.WriteString(" " + sTitle.Render("Saved") + "\n")
			b.WriteString(indent(wrap(r.Note, m.textWidth()-6), 3))
			return b.String()
		}
		if m.serverOnly {
			// Only the server moved: nothing was changed on SQL Server.
			b.WriteString(" " + sTitle.Render("Saved") + "\n")
			b.WriteString("   " + sOK.Render("✓ the bridge reads "+m.draft.Name+" at "+serverText(m.draft.Server, m.draft.Port)) + "\n")
			b.WriteString("   " + sDim.Render("Nothing was changed on SQL Server.") + "\n")
			b.WriteString(m.restartLine())
			return strings.TrimRight(b.String(), "\n")
		}
		b.WriteString(" " + sTitle.Render("Applied to "+m.draft.Server) + "\n")
		if r.Created {
			b.WriteString("   " + sOK.Render("✓ login \""+m.draft.Login+"\" created") + "\n")
		}
		if m.changes != nil && m.changes.CreateUser {
			b.WriteString("   " + sOK.Render("✓ user \""+m.draft.Login+"\" created in "+m.draft.Database) + "\n")
		}
		b.WriteString("   " + sOK.Render(fmt.Sprintf("✓ %d permission change%s applied", permissionChanges(r.Statements), plural(permissionChanges(r.Statements)))) + "\n")
	}
	if r.Check != nil {
		b.WriteString(" " + sTitle.Render("Checked, signed in as "+m.draft.Login) + "\n")
		c := r.Check
		switch {
		case c.Error != "":
			b.WriteString("   " + sErr.Render("✗ the check failed: "+c.Error) + "\n")
		case len(c.Missing) == 0:
			b.WriteString("   " + sOK.Render("✓ can read exactly what was chosen") + "\n")
		default:
			b.WriteString("   " + sErr.Render(fmt.Sprintf("✗ %d chosen permission%s missing (e.g. %s)", len(c.Missing), plural(len(c.Missing)), c.Missing[0])) + "\n")
		}
		if !c.Sysadmin && len(c.Roles) == 0 && len(c.DatabaseWide) == 0 {
			b.WriteString("   " + sOK.Render("✓ has no admin rights and no roles") + "\n")
		} else {
			b.WriteString("   " + sWarn.Render("⚠ it holds more than chosen: "+strings.Join(append(append([]string{}, c.Roles...), c.DatabaseWide...), ", ")) + "\n")
		}
		extra := len(c.Extra) - len(r.PublicReadable)
		if extra > 0 {
			b.WriteString("   " + sWarn.Render(fmt.Sprintf("⚠ it can read %d more object%s than chosen", extra, plural(extra))) + "\n")
		}
	} else if r.Note != "" {
		b.WriteString("   " + sDim.Render(r.Note) + "\n")
	}
	if n := len(r.PublicReadable); n > 0 {
		b.WriteString("   " + sWarn.Render(fmt.Sprintf("⚠ %d table%s readable by everyone through \"public\" (your DBA's call): %s", n, plural(n), strings.Join(first(r.PublicReadable, 3), ", "))) + "\n")
	}
	b.WriteString(m.restartLine())
	if !m.verifyOnly {
		b.WriteString("\n   " + sDim.Render("To undo all of this later:  askchief-bridge uninstall --database"))
	}
	return strings.TrimRight(b.String(), "\n")
}

// restartLine says how the service's restart, made as the changes were
// applied, went.
func (m *Model) restartLine() string {
	switch {
	case !m.restarted:
		return ""
	case m.restartErr != nil:
		return "   " + sErr.Render(wrap("✗ the service couldn't be restarted ("+m.restartErr.Error()+"): run askchief-bridge restart as an administrator", m.textWidth()-6)) + "\n"
	}
	return "   " + sOK.Render("✓ the service was restarted with the new settings") + "\n"
}

func (m *Model) viewRun() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Run the bridge") + "\n\n")
	reach := m.draft.Database
	if len(m.batch) > 0 {
		reach = strings.Join(m.allJobNames(), " and ")
	}
	b.WriteString("  The bridge needs to keep running so Ask Chief can reach " + reach + ".\n\n")
	if len(m.batch) == 0 && m.deferLogin() {
		b.WriteString(indent(wrap("With Windows sign-in, installing also sets up its login on "+m.draft.Server+" right after.", m.textWidth()-4), 2) + "\n\n")
	}
	opts := []struct{ title, desc string }{
		{"Install it as a " + m.service + "  " + sDim.Render("(recommended)"),
			"Starts with the server and runs with minimal rights."},
		{"Just run it in this window for now",
			"Stops when you close this window. You can install it later with\naskchief-bridge install."},
	}
	for i, o := range opts {
		dot := "○"
		if i == m.runOpt {
			dot = sCursor.Render("◉")
		}
		b.WriteString("  " + dot + " " + o.title + "\n")
		b.WriteString(indent(wrap(o.desc, m.textWidth()-8), 6) + "\n\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func first(s []string, n int) []string {
	if len(s) > n {
		return append(append([]string{}, s[:n]...), "…")
	}
	return s
}

func (m *Model) viewDone() string {
	if len(m.batch) > 0 {
		return m.viewBatchDone()
	}
	tables, _ := m.totals()
	prod := ""
	if m.insp != nil && m.insp.Product != nil {
		prod = m.insp.Product.Name + ", "
	}
	name := m.bridgeName
	if name == "" {
		name = "This bridge"
	}
	var lines []string
	lines = append(lines, sOK.Render(fmt.Sprintf("✓ Ask Chief sees: %s → %s (%s%s)", name, m.draft.Database, prod, countOf(tables, "table"))))
	finish := m.finish
	switch {
	case m.installed:
		finish = "The bridge is installed as a " + m.service + ", running, and starts with the server."
	case m.runHere:
		finish = "The bridge runs in this window once you press Enter; it stops when you close it. Install it later with askchief-bridge install."
	case finish == "":
		finish = "Saved."
	}
	lines = append(lines, sOK.Render(wrap("✓ "+finish, 70)))
	switch {
	case m.loginErr != "":
		lines = append(lines, sErr.Render(wrap("✗ The Windows sign-in's login wasn't set up on "+m.draft.Server+": "+m.loginErr+". Run askchief-bridge configure again to set it up.", 70)))
	case m.loginRes != nil:
		login := m.draft.Login
		if login == "" {
			login = configure.WindowsServiceAccount
		}
		lines = append(lines, sOK.Render(wrap(fmt.Sprintf("✓ Windows sign-in set up for %s: %s applied", login, countOf(permissionChanges(m.loginRes.Statements), "permission change")), 70)))
	}
	if !m.laterRun {
		lines = append(lines, "")
		connect := "Connect"
		if m.insp != nil && m.insp.Product != nil {
			connect = m.insp.Product.Name + " → Connect"
		}
		lines = append(lines, wrap("Last step, in Ask Chief: Connectors → Organization → "+connect+", and pick \""+name+" → "+m.draft.Database+"\".", 70))
	}
	lines = append(lines, "", sDim.Render("To change what's shared later, run:  askchief-bridge configure"))
	return " " + sTitle.Render("All set") + "\n" + sBox.Render(strings.Join(lines, "\n"))
}

func trunc(s string, n int) string {
	if n <= 1 || lipgloss.Width(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) > n-1 {
		r = r[:n-1]
	}
	return string(r) + "…"
}

func indent(s string, n int) string {
	pad := strings.Repeat(" ", n)
	return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
}

// wrap breaks text into lines of at most n columns.
func wrap(s string, n int) string {
	if n < 20 {
		n = 20
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		line := ""
		for _, w := range strings.Fields(para) {
			if line != "" && lipgloss.Width(line)+1+lipgloss.Width(w) > n {
				out = append(out, line)
				line = w
				continue
			}
			if line == "" {
				line = w
			} else {
				line += " " + w
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// changeLines lists what applying does to the SQL Server.
func changeLines(c *configure.Changes) []string {
	var lines []string
	if c.CreateLogin {
		if c.Windows {
			lines = append(lines, "create login \""+c.Login+"\" (the bridge's Windows service account)")
		} else {
			lines = append(lines, "create login \""+c.Login+"\" (random password, stored encrypted on this server)")
		}
	}
	if c.ResetPassword {
		lines = append(lines, "give login \""+c.Login+"\" a new random password (stored encrypted on this server)")
	}
	if c.CreateUser {
		lines = append(lines, "create user \""+c.Login+"\" in database "+c.Database)
	}
	if c.FirstTime {
		lines = append(lines, "grant it SELECT on "+countOf(c.Tables, "table")+partialText(c.Partial))
		if c.Functions > 0 {
			lines = append(lines, fmt.Sprintf("grant it EXECUTE on %d function%s", c.Functions, plural(c.Functions)))
		}
		if c.Writable > 0 {
			lines = append(lines, fmt.Sprintf("grant it INSERT and UPDATE on %d table%s", c.Writable, plural(c.Writable)))
		}
	} else {
		if c.Grants > 0 {
			lines = append(lines, fmt.Sprintf("grant %d permission%s it doesn't have yet", c.Grants, plural(c.Grants)))
		}
		if c.Revokes > 0 {
			lines = append(lines, fmt.Sprintf("revoke %d permission%s you unticked", c.Revokes, plural(c.Revokes)))
		}
	}
	for _, o := range c.Others {
		if o.CreateUser {
			lines = append(lines, "create user \""+c.Login+"\" in database "+o.Database)
		}
		if o.Tables > 0 && c.FirstTime {
			lines = append(lines, fmt.Sprintf("grant it SELECT on %d table%s in database %s", o.Tables, plural(o.Tables), o.Database))
		}
	}
	return lines
}

// newerNote is Home's line when this program is older than the bridge
// installed here runs, or was asked to run.
func newerNote(v string) string {
	return "A newer version (" + v + ") is available. Download it from the Connectors page."
}

// permissionChanges counts the GRANT and REVOKE statements applied, as the
// review counts them: a database's USE line is not a change.
func permissionChanges(statements []string) int {
	n := 0
	for _, st := range statements {
		if !strings.HasPrefix(st, "USE ") {
			n++
		}
	}
	return n
}
