package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/sqllocal"
)

// The fast path: the SQL Servers on this machine are looked through for the
// systems the catalog knows (Benefit ERP, DANAOS, …), and what is found is
// set up straight away: the sign-in, what Ask Chief may read, the review.
// Several can be set up at once: one sign-in per server, the choices per
// database in turn, one combined review.

// foundDB is a user database on this machine: a known system (Product), one
// that couldn't be read inside to tell (Unread), or neither (not listed).
type foundDB struct {
	Product, Database, Server string
	Unread                    bool
}

// job is one database of several set up together.
type job struct {
	draft    configure.Draft
	product  string
	insp     *configure.Inspection
	rows     []configure.Row
	changes  *configure.Changes
	result   *configure.Result
	err      string
	loginRes *configure.Result
	loginErr string
}

type (
	scanMsg struct {
		found  []foundDB
		listed int
		err    error
		// silent: tried with the screen's own Windows account; home: a
		// look made when Home opens (nothing moves on).
		silent, home bool
	}
	batchInspectMsg struct {
		idx   []int
		ins   []*configure.Inspection
		drs   []configure.Draft
		err   error
		errDB string
	}
	batchAppliedMsg struct {
		res  []*configure.Result
		errs []string
	}
	batchLoginMsg struct {
		res  map[int]*configure.Result
		errs map[int]string
	}
)

// scan lists each server's databases signing in as d (the server filled
// in) and keeps the user databases a known system is recognised in.
func (m *Model) scan(servers []string, d configure.Draft, silent, home bool) tea.Cmd {
	return func() tea.Msg {
		out := scanMsg{silent: silent, home: home}
		for _, srv := range servers {
			dd := d
			dd.Server = srv
			dd.TrustServerCertificate = sqllocal.IsLocal(srv, m.hostname)
			dbs, err := m.be.Databases(m.ctx, dd)
			if err != nil {
				out.err = err
				continue
			}
			out.listed++
			for _, x := range dbs {
				if !x.System {
					out.found = append(out.found, foundDB{Product: x.Product, Database: x.Name, Server: srv, Unread: x.Unread})
				}
			}
		}
		return out
	}
}

// startScan follows the setup code and "+ Add a database": on Windows the
// screen's own account looks through this machine's SQL Servers; otherwise
// (or if it can't) an administrator login is asked for once, up front.
// With no SQL Server here, the manual steps.
func (m *Model) startScan() tea.Cmd {
	m.localServers = m.be.LocalServers(m.ctx)
	if len(m.localServers) == 0 {
		m.toServer()
		return nil
	}
	if m.windows {
		m.busy, m.err = "Looking for the systems Ask Chief knows on this machine…", ""
		return m.scan(m.localServers, configure.Draft{Auth: "windows", Mode: "create"}, true, false)
	}
	m.toFindLogin()
	return nil
}

// homeScan looks for known systems not set up yet when Home opens (Windows:
// the screen's own account; nothing is asked).
func (m *Model) homeScan() tea.Cmd {
	if !m.windows {
		return nil
	}
	return func() tea.Msg {
		servers := m.be.LocalServers(m.ctx)
		if len(servers) == 0 {
			return scanMsg{home: true}
		}
		return m.scan(servers, configure.Draft{Auth: "windows", Mode: "create"}, true, true)()
	}
}

func (m *Model) scanned(msg scanMsg) {
	m.busy = ""
	if msg.listed > 0 {
		m.found = mergeFound(m.found, msg.found)
	}
	if msg.home {
		return
	}
	if msg.listed == 0 {
		if msg.silent {
			m.toFindLogin()
			return
		}
		if msg.err != nil {
			m.fail(msg.err, configure.Draft{Server: strings.TrimSpace(m.server.Value()), AdminUser: strings.TrimSpace(m.adminUser.Value()), Auth: "sql"}, "master")
			m.errFor = m.err + " The databases couldn't be listed: check the login, or press Esc to go back."
			m.err = m.errFor
		} else {
			m.err = "The databases couldn't be listed. Check the login, or press Esc to go back."
		}
		return
	}
	if len(m.remaining()) > 0 {
		m.toFound()
		return
	}
	m.toServer()
}

// mergeFound adds a look's databases to what was found: a database read
// inside replaces one that couldn't be, never the other way round.
func mergeFound(have, add []foundDB) []foundDB {
	at := map[string]int{}
	key := func(f foundDB) string { return strings.ToLower(f.Server + "|" + f.Database) }
	for i, f := range have {
		at[key(f)] = i
	}
	for _, f := range add {
		i, ok := at[key(f)]
		switch {
		case !ok:
			at[key(f)] = len(have)
			have = append(have, f)
		case have[i].Unread || !f.Unread:
			have[i] = f
		}
	}
	return have
}

// remaining: the known systems found and not set up yet.
func (m *Model) remaining() []foundDB {
	conns := m.be.Connections()
	var out []foundDB
	for _, f := range m.found {
		done := false
		for _, c := range conns {
			if strings.EqualFold(c.Server, f.Server) && strings.EqualFold(c.Database, f.Database) {
				done = true
				break
			}
		}
		if !done && (f.Product != "" || f.Unread) {
			out = append(out, f)
		}
	}
	// The known systems by name, then those to check.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Unread != out[j].Unread {
			return !out[i].Unread
		}
		if out[i].Unread {
			return out[i].Database < out[j].Database
		}
		return out[i].Product < out[j].Product
	})
	return out
}

// knownCount: how many of the remaining are known systems (the rest are
// to check).
func (m *Model) knownCount() int {
	n := 0
	for _, f := range m.remaining() {
		if !f.Unread {
			n++
		}
	}
	return n
}

// toFindLogin asks once for an administrator login to look through this
// machine's SQL Server; it is kept for the sign-in that follows.
func (m *Model) toFindLogin() {
	m.scr, m.err = scrFindLogin, ""
	if len(m.localServers) > 0 && strings.TrimSpace(m.server.Value()) == "" {
		m.server.SetValue(m.localServers[0])
		m.server.CursorEnd()
	}
	m.findFocus = 1
	m.focusFind()
}

func (m *Model) focusFind() {
	m.server.Blur()
	m.adminUser.Blur()
	m.adminPass.Blur()
	switch m.findFocus {
	case 0:
		m.server.Focus()
	case 1:
		m.adminUser.Focus()
	case 2:
		m.adminPass.Focus()
	}
}

func (m *Model) findLoginKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		// Set it up by hand.
		m.toServer()
		return m, nil
	case "tab", "down":
		m.findFocus = (m.findFocus + 1) % 3
		m.focusFind()
		return m, nil
	case "shift+tab", "up":
		m.findFocus = (m.findFocus + 2) % 3
		m.focusFind()
		return m, nil
	case "enter":
		if m.findFocus < 2 {
			m.findFocus++
			m.focusFind()
			return m, nil
		}
		srv, user := strings.TrimSpace(m.server.Value()), strings.TrimSpace(m.adminUser.Value())
		if srv == "" || user == "" {
			m.err = "Enter the server and an administrator login."
			return m, nil
		}
		m.keepAdmin = true
		m.busy, m.err = "Looking for the systems Ask Chief knows on "+srv+"…", ""
		return m, m.scan([]string{srv}, configure.Draft{Auth: "sql", Mode: "create", AdminUser: user, AdminPassword: m.adminPass.Value()}, false, false)
	}
	var cmd tea.Cmd
	switch m.findFocus {
	case 0:
		m.server, cmd = m.server.Update(k)
	case 1:
		m.adminUser, cmd = m.adminUser.Update(k)
	case 2:
		m.adminPass, cmd = m.adminPass.Update(k)
	}
	m.err = ""
	return m, cmd
}

// toFound shows what was found. Several: ticked, except two of the same
// system (neither is chosen over the other).
func (m *Model) toFound() {
	m.scr, m.err = scrFound, ""
	rem := m.remaining()
	m.foundCursor = 0
	m.foundTicked = make([]bool, len(rem))
	count := map[string]int{}
	for _, f := range rem {
		if !f.Unread {
			count[f.Product]++
		}
	}
	for i, f := range rem {
		m.foundTicked[i] = !f.Unread && count[f.Product] == 1
	}
}

func (m *Model) foundKey(s string) (tea.Model, tea.Cmd) {
	rem := m.remaining()
	switch s {
	case "up", "k":
		if m.foundCursor > 0 {
			m.foundCursor--
		}
	case "down", "j":
		if m.foundCursor < len(rem) {
			m.foundCursor++
		}
	case " ":
		if m.knownCount() > 1 && m.foundCursor < len(rem) && !rem[m.foundCursor].Unread {
			m.foundTicked[m.foundCursor] = !m.foundTicked[m.foundCursor]
		}
	case "esc":
		if m.laterRun {
			m.scr = scrHome
		} else {
			m.scr = scrCode
		}
	case "enter":
		m.err = ""
		if m.foundCursor == len(rem) {
			// Something else: the manual steps.
			m.toServer()
			return m, nil
		}
		if rem[m.foundCursor].Unread {
			m.toCheck(rem[m.foundCursor], scrFound)
			return m, nil
		}
		if m.knownCount() == 1 {
			m.startOne(rem[m.foundCursor])
			return m, nil
		}
		var sel []foundDB
		for i, f := range rem {
			if m.foundTicked[i] {
				sel = append(sel, f)
			}
		}
		switch len(sel) {
		case 0:
			m.err = "Tick what to set up (Space), or choose Something else…"
		case 1:
			m.startOne(sel[0])
		default:
			m.startBatch(sel)
		}
	}
	return m, nil
}

// startOne sets up one found database: straight to the sign-in.
func (m *Model) startOne(f foundDB) {
	m.fast, m.batch, m.changing, m.dbFirst = true, nil, false, false
	m.signinOpts = m.defaultSignin
	m.signinOpt = 0
	m.trustTouched = false
	m.server.SetValue(f.Server)
	m.autoTrust()
	m.database.SetValue(f.Database)
	m.toSignin()
}

// startBatch sets up several found databases: one sign-in per server, then
// each database's choices, then one review. The DBA path is one database at
// a time.
func (m *Model) startBatch(sel []foundDB) {
	sort.SliceStable(sel, func(i, j int) bool { return strings.ToLower(sel[i].Server) < strings.ToLower(sel[j].Server) })
	m.fast, m.changing, m.dbFirst = true, false, false
	m.batch = nil
	taken := map[string]bool{}
	for _, f := range sel {
		name := m.newName(connectionName(f.Database), f.Server, f.Database)
		for i := 2; taken[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s-%d", connectionName(f.Database), i)
		}
		taken[strings.ToLower(name)] = true
		m.batch = append(m.batch, &job{product: f.Product, draft: configure.Draft{Name: name, Server: f.Server, Database: f.Database,
			TrustServerCertificate: sqllocal.IsLocal(f.Server, m.hostname)}})
	}
	m.signinOpts = nil
	for _, o := range m.defaultSignin {
		if o != optDBA {
			m.signinOpts = append(m.signinOpts, o)
		}
	}
	m.signinOpt = 0
	m.signinFor(0)
}

// signinFor opens the sign-in for the server of job i.
func (m *Model) signinFor(i int) {
	m.bi = i
	m.draft = m.batch[i].draft
	m.server.SetValue(m.draft.Server)
	m.toSigninKeep()
}

// serverJobs: the jobs on the current sign-in's server.
func (m *Model) serverJobs() []int {
	var out []int
	for i, j := range m.batch {
		if strings.EqualFold(j.draft.Server, m.draft.Server) {
			out = append(out, i)
		}
	}
	return out
}

// batchInspect signs in to the server as chosen and reads each of its
// databases.
func (m *Model) batchInspect() tea.Cmd {
	d0 := m.signinDraft()
	idx := m.serverJobs()
	drs := make([]configure.Draft, len(idx))
	for k, i := range idx {
		d := m.batch[i].draft
		d.Mode, d.Auth, d.Login, d.AdminUser, d.AdminPassword = d0.Mode, d0.Auth, d0.Login, d0.AdminUser, d0.AdminPassword
		drs[k] = d
	}
	m.busy, m.err = "Reading what's in "+strings.Join(m.jobNames(idx), " and ")+"…", ""
	return func() tea.Msg {
		out := batchInspectMsg{idx: idx, drs: drs}
		for _, d := range drs {
			in, err := m.be.Inspect(m.ctx, d)
			if err != nil {
				out.err, out.errDB = err, d.Database
				return out
			}
			out.ins = append(out.ins, in)
		}
		return out
	}
}

func (m *Model) batchInspected(msg batchInspectMsg) {
	m.busy = ""
	if msg.err != nil {
		d := m.draft
		for _, x := range msg.drs {
			if x.Database == msg.errDB {
				d = x
			}
		}
		if m.mayElevate(msg.err, d) {
			m.toElevate("Your Windows account can't open "+msg.errDB+" from this window.", m.resumeHere(), scrSignin)
			return
		}
		m.fail(msg.err, d, msg.errDB)
		return
	}
	for k, i := range msg.idx {
		j := m.batch[i]
		j.draft, j.insp = msg.drs[k], msg.ins[k]
		j.rows = append([]configure.Row(nil), msg.ins[k].Rows...)
	}
	for i, j := range m.batch {
		if j.insp == nil {
			// Another server: its own sign-in.
			m.signinFor(i)
			return
		}
	}
	m.loadJob(0)
}

// loadJob shows job i's "What Ask Chief may read".
func (m *Model) loadJob(i int) {
	m.bi = i
	j := m.batch[i]
	m.draft, m.insp, m.rows = j.draft, j.insp, j.rows
	m.modCursor, m.showOther = 0, false
	m.scr = scrModules
}

func (m *Model) saveJob() {
	if len(m.batch) > 0 {
		m.batch[m.bi].rows = m.rows
	}
}

func (m *Model) jobNames(idx []int) []string {
	var out []string
	for _, i := range idx {
		out = append(out, m.batch[i].draft.Database)
	}
	return out
}

func (m *Model) allJobNames() []string {
	var out []string
	for _, j := range m.batch {
		out = append(out, j.draft.Database)
	}
	return out
}

// batchModulesNext moves on from a database's choices: the next database,
// or the combined review.
func (m *Model) batchModulesNext() tea.Cmd {
	m.saveJob()
	if m.bi < len(m.batch)-1 {
		m.loadJob(m.bi + 1)
		return nil
	}
	for _, j := range m.batch {
		ch, err := m.be.Changes(j.draft, choicesOf(j.rows))
		if err != nil {
			m.err = j.draft.Database + ": " + err.Error()
			return nil
		}
		j.changes = ch
	}
	m.showSQL, m.sqlScroll, m.savedPath, m.err = false, 0, "", ""
	m.yes.SetValue("")
	m.yes.Focus()
	m.scr = scrReview
	return nil
}

func (m *Model) batchModulesBack() {
	m.saveJob()
	if m.bi > 0 {
		m.loadJob(m.bi - 1)
		return
	}
	m.signinFor(0)
}

// jobDefers: Windows sign-in on a first setup (its login is made right
// after the install).
func (m *Model) jobDefers(j *job) bool {
	return j.draft.Auth == "windows" && j.draft.Mode == "create" && m.service != "" && !m.serviceInstalled
}

// anyDefer: the single database's, or any of several.
func (m *Model) anyDefer() bool {
	if len(m.batch) == 0 {
		return m.deferLogin()
	}
	for _, j := range m.batch {
		if m.jobDefers(j) {
			return true
		}
	}
	return false
}

func (m *Model) batchReviewKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	switch s {
	case "esc":
		m.loadJob(len(m.batch) - 1)
		return m, nil
	case "v", "s":
		if m.yes.Value() == "" {
			if s == "v" {
				m.showSQL = !m.showSQL
			} else {
				var b strings.Builder
				for _, j := range m.batch {
					b.WriteString("-- " + j.draft.Database + "\n" + strings.Join(j.changes.Statements, "\n") + "\n\n")
				}
				p, err := m.be.SaveScript("askchief-changes.sql", b.String())
				if err != nil {
					m.err = err.Error()
				} else {
					m.savedPath = p
				}
			}
			return m, nil
		}
	case "pgdown":
		m.sqlScroll += 10
		return m, nil
	case "pgup":
		m.sqlScroll = max(0, m.sqlScroll-10)
		return m, nil
	case "enter":
		none := true
		for _, j := range m.batch {
			if !j.changes.None() {
				none = false
			}
		}
		if none {
			m.err = "Nothing to change."
			return m, nil
		}
		if strings.ToLower(strings.TrimSpace(m.yes.Value())) != "yes" {
			m.err = "Type yes to apply these changes, or press Esc to go back."
			return m, nil
		}
		return m, m.batchApply()
	}
	var cmd tea.Cmd
	m.yes, cmd = m.yes.Update(k)
	m.err = ""
	return m, cmd
}

// batchApply applies each database's changes in turn (in order, so a second
// database on a server finds the login the first one made).
func (m *Model) batchApply() tea.Cmd {
	type one struct {
		d       configure.Draft
		choices []configure.Choice
	}
	var all []one
	for _, j := range m.batch {
		d := j.draft
		if m.jobDefers(j) {
			d.Stage = "config"
		}
		all = append(all, one{d, choicesOf(j.rows)})
	}
	m.busy, m.err = "Applying the changes…", ""
	return func() tea.Msg {
		out := batchAppliedMsg{}
		for _, o := range all {
			res, err := m.be.Apply(m.ctx, o.d, o.choices)
			out.res = append(out.res, res)
			e := ""
			if err != nil {
				e, _ = readable(err, o.d, "")
			}
			out.errs = append(out.errs, e)
		}
		return out
	}
}

func (m *Model) batchApplied(msg batchAppliedMsg) {
	m.busy = ""
	for i, j := range m.batch {
		j.result, j.err = msg.res[i], msg.errs[i]
	}
	m.scr = scrApplied
}

// batchLogin makes the deferred Windows sign-ins' logins after the install.
func (m *Model) batchLogin() tea.Cmd {
	type one struct {
		i       int
		d       configure.Draft
		choices []configure.Choice
	}
	var all []one
	for i, j := range m.batch {
		if j.err == "" && m.jobDefers(j) {
			d := j.draft
			d.Stage = "database"
			all = append(all, one{i, d, choicesOf(j.rows)})
		}
	}
	m.busy = "Setting up the Windows sign-in…"
	return func() tea.Msg {
		out := batchLoginMsg{res: map[int]*configure.Result{}, errs: map[int]string{}}
		for _, o := range all {
			res, err := m.be.Apply(m.ctx, o.d, o.choices)
			if err != nil {
				out.errs[o.i], _ = readable(err, o.d, "")
			} else {
				out.res[o.i] = res
			}
		}
		return out
	}
}

// choicesOf is what is chosen in a database's rows.
func choicesOf(rows []configure.Row) []configure.Choice {
	var out []configure.Choice
	for _, r := range rows {
		if !r.Read {
			continue
		}
		c := configure.Choice{Key: r.Key, Write: r.Write}
		if r.Partial {
			for _, col := range r.Columns {
				if col.Ticked {
					c.Columns = append(c.Columns, col.Name)
				}
			}
			if len(c.Columns) == 0 {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// tablesIn counts the tables (and functions) chosen in rows.
func tablesIn(rows []configure.Row) int {
	n := 0
	for _, r := range rows {
		if r.Read {
			n++
		}
	}
	return n
}
