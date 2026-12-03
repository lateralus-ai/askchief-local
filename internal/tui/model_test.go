package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/relay"
)

// fake is the screens' backend: it records what they asked for.
type fake struct {
	codes      []string
	conns      []configure.Summary
	inspected  []configure.Draft
	applied    []configure.Draft
	choices    []configure.Choice
	saved      map[string]string
	unreach    error
	reached    []string
	inspection *configure.Inspection
	changes    *configure.Changes
	noInstall  bool
	local      []string
	status     Status
	// databases: what Databases lists; windowsLists: the screen's own
	// Windows account may list them; listed: the drafts it was asked with.
	dbs          []configure.DatabaseChoice
	dbErr        error
	windowsLists bool
	listed       []configure.Draft
	// windowsDBs: what the screen's own Windows account lists, when not
	// dbs (it sees databases it can't read inside).
	windowsDBs []configure.DatabaseChoice
	// windowsDenied: the screen's own Windows account can't open the
	// database.
	windowsDenied bool
	// sqlErr: what a SQL login's sign-in meets (e.g. a Windows-only server)
	sqlErr error
	// removal
	sharedLogin           bool
	removedDBs, forgotDBs []string
	rotateSoon            []string
	noUninstall           bool
	uninstalled           bool
	dropped               []string
	dropErr               error
	// adminErr: what the administrator's sign-in before a removal meets;
	// adminChecks: the sign-ins checked (name:user:password).
	adminErr        error
	adminChecks     []string
	revokeErr       error
	revoked, forgot bool
	// linkErr: what asking Ask Chief about the bridge meets (CheckLink);
	// inspectErr: what Inspect meets; enrollErr: what Enroll meets.
	linkErr, inspectErr, enrollErr error
	linkChecks                     int
	// kept: the credentials KeepEnrollment saved.
	kept []string
	// skipped: the saved databases this version can't read.
	skipped []config.Skipped
}

func (f *fake) UninstallService() error {
	if f.noUninstall {
		return errors.New("the service couldn't be stopped")
	}
	f.uninstalled = true
	return nil
}
func (f *fake) CheckAdmin(_ context.Context, name, user, pass string) error {
	f.adminChecks = append(f.adminChecks, name+":"+user+":"+pass)
	return f.adminErr
}
func (f *fake) RemoveLogins(_ context.Context, user, pass string) []configure.LoginRemoval {
	var out []configure.LoginRemoval
	for _, c := range f.conns {
		if !c.CreatedLogin && c.Auth != "windows" {
			continue
		}
		r, _ := f.Removal(c.Name)
		if f.dropErr != nil {
			out = append(out, configure.LoginRemoval{Removal: r, Err: f.dropErr})
			continue
		}
		f.dropped = append(f.dropped, c.Name+":"+user+":"+pass)
		out = append(out, configure.LoginRemoval{Removal: r})
	}
	return out
}
func (f *fake) Removal(name string) (*configure.Removal, error) {
	for _, c := range f.conns {
		if c.Name == name {
			login := c.Login
			if c.Auth == "windows" {
				login = configure.WindowsServiceAccount
			}
			r := &configure.Removal{Name: c.Name, Server: c.Server, Database: c.Database, Login: login, User: login,
				Granted: c.Objects, DropUser: c.CreatedLogin || c.Auth == "windows"}
			if f.sharedLogin {
				r.Shared = true
			}
			r.DropLogin = r.DropUser && !r.Shared
			r.Statements = []string{"USE [" + c.Database + "];", "REVOKE SELECT ON OBJECT::[dbo].[PLWO] FROM [" + c.Login + "];"}
			return r, nil
		}
	}
	return nil, errors.New("no such database")
}
func (f *fake) RemoveDatabase(_ context.Context, name, user, pass string) error {
	if f.dropErr != nil {
		return f.dropErr
	}
	f.removedDBs = append(f.removedDBs, name+":"+user+":"+pass)
	return f.ForgetDatabase(name)
}
func (f *fake) RotateSoon(name string) error {
	f.rotateSoon = append(f.rotateSoon, name)
	return nil
}
func (f *fake) ForgetDatabase(name string) error {
	var kept []configure.Summary
	for _, c := range f.conns {
		if c.Name != name {
			kept = append(kept, c)
		}
	}
	f.conns, f.forgotDBs = kept, append(f.forgotDBs, name)
	return nil
}
func (f *fake) SelfRevoke(context.Context) error {
	if f.revokeErr != nil {
		return f.revokeErr
	}
	f.revoked = true
	return nil
}
func (f *fake) ForgetLocal() error { f.forgot = true; return nil }

func (f *fake) LocalServers(context.Context) []string { return f.local }
func (f *fake) Status() Status                        { return f.status }
func (f *fake) CheckLink(context.Context) error {
	f.linkChecks++
	return f.linkErr
}

func (f *fake) Enroll(_ context.Context, code string) (*relay.Enrollment, error) {
	f.codes = append(f.codes, code)
	if f.enrollErr != nil {
		return nil, f.enrollErr
	}
	if code != "ACB-GOOD" {
		return nil, errors.New("the setup code was refused")
	}
	return &relay.Enrollment{BridgeID: "br_1", Token: "t", Name: "Office server", OrgName: "Tavia Shipping"}, nil
}
func (f *fake) Reenroll(ctx context.Context, code string) (*relay.Enrollment, error) {
	return f.Enroll(ctx, code)
}
func (f *fake) KeepEnrollment(e *relay.Enrollment) error {
	f.kept = append(f.kept, e.Token)
	return nil
}
func (f *fake) Connections() []configure.Summary { return f.conns }
func (f *fake) Skipped() []config.Skipped        { return f.skipped }
func (f *fake) Reachable(_ context.Context, server string, port int) error {
	f.reached = append(f.reached, fmt.Sprintf("%s|%d", server, port))
	return f.unreach
}
func (f *fake) Databases(_ context.Context, d configure.Draft) ([]configure.DatabaseChoice, error) {
	f.listed = append(f.listed, d)
	if d.Auth == "windows" && d.AdminUser == "" && !f.windowsLists {
		return nil, errors.New("login failed for the Windows account")
	}
	if f.dbErr != nil {
		return nil, f.dbErr
	}
	if d.Auth == "windows" && d.AdminUser == "" && f.windowsDBs != nil {
		return f.windowsDBs, nil
	}
	return f.dbs, nil
}

// taviaDBs: the server's databases, Benefit recognised in BTAVIA.
func taviaDBs() []configure.DatabaseChoice {
	return []configure.DatabaseChoice{{Name: "ACCOUNTS"}, {Name: "BTAVIA", Product: "Benefit ERP"},
		{Name: "master", System: true}, {Name: "msdb", System: true}}
}

func (f *fake) Inspect(_ context.Context, d configure.Draft) (*configure.Inspection, error) {
	f.inspected = append(f.inspected, d)
	if f.inspectErr != nil {
		return nil, f.inspectErr
	}
	if f.sqlErr != nil && d.AdminUser != "" {
		return nil, f.sqlErr
	}
	if f.windowsDenied && d.Auth == "windows" && d.AdminUser == "" {
		return nil, errors.New(`connecting to ` + d.Server + `/` + d.Database + `: mssql: login error: Cannot open database "` + d.Database + `" requested by the login. The login failed.`)
	}
	return f.inspection, nil
}
func (f *fake) Changes(d configure.Draft, c []configure.Choice) (*configure.Changes, error) {
	f.choices = c
	ch := *f.changes
	ch.Login = d.Login
	return &ch, nil
}
func (f *fake) Apply(_ context.Context, d configure.Draft, c []configure.Choice) (*configure.Result, error) {
	f.applied = append(f.applied, d)
	f.choices = c
	return &configure.Result{Statements: []string{"GRANT …"}, Created: d.Mode == "create",
		Check: &db.Report{OK: true}}, nil
}
func (f *fake) SaveScript(name, sql string) (string, error) {
	if f.saved == nil {
		f.saved = map[string]string{}
	}
	f.saved[name] = sql
	return "/cfg/" + name, nil
}
func (f *fake) Install() error {
	if f.noInstall {
		return errors.New("the service didn't start")
	}
	return nil
}
func (f *fake) DBAScript(d configure.Draft, c []configure.Choice) (string, error) {
	return "-- script for " + d.Login, nil
}

func benefit() *configure.Inspection {
	cols := func(names ...string) []configure.Column {
		var out []configure.Column
		for _, n := range names {
			out = append(out, configure.Column{Name: n, Ticked: true})
		}
		return out
	}
	crew := configure.Row{Key: "dbo.CWCREW", Name: "CWCREW", Kind: "table", Module: "crew", Read: true, Partial: true,
		Columns: append(cols("ID", "LAST_NAME"), configure.Column{Name: "PSPRT_NO", Excluded: "identity document"})}
	return &configure.Inspection{
		Product: &configure.ProductInfo{ID: "benefit", Name: "Benefit ERP", Found: 7, Of: 7},
		Modules: []configure.Module{{ID: "pms", Name: "Planned maintenance"}, {ID: "crew", Name: "Crew"},
			{ID: "payroll", Name: "Payroll"}, {ID: "other", Name: "Other"}},
		Rows: []configure.Row{
			{Key: "dbo.PLWO", Name: "PLWO", Kind: "table", Module: "pms", Read: true, Columns: cols("ID")},
			{Key: "dbo.PLJOB", Name: "PLJOB", Kind: "table", Module: "pms", Read: true, Columns: cols("ID")},
			crew,
			{Key: "dbo.MGSERV", Name: "MGSERV", Kind: "table", Module: "payroll", Sensitive: "salaries and bank accounts", Columns: cols("ID")},
			{Key: "dbo.ZZ", Name: "ZZ", Kind: "table", Module: "other", Columns: cols("ID")},
		},
		FirstTime: true,
	}
}

func newApp(f *fake, o Options) *Model {
	o.Backend = f
	m := New(context.Background(), o)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	return m
}

// press sends keys and runs the commands they return, as the program would.
func press(t *testing.T, m *Model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		case "space":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		case "left":
			msg = tea.KeyMsg{Type: tea.KeyLeft}
		case "right":
			msg = tea.KeyMsg{Type: tea.KeyRight}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		run(m, msg)
	}
}

func run(m *Model, msg tea.Msg) {
	_, cmd := m.Update(msg)
	drain(m, cmd)
}

// drain runs a command and feeds its results back, skipping the cursor's
// blinking (which never ends).
func drain(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	out := cmd()
	if out == nil || strings.Contains(strings.ToLower(fmt.Sprintf("%T", out)), "blink") {
		return
	}
	if batch, ok := out.(tea.BatchMsg); ok {
		for _, c := range batch {
			drain(m, c)
		}
		return
	}
	_, next := m.Update(out)
	drain(m, next)
}

func see(t *testing.T, m *Model, want ...string) {
	t.Helper()
	v := m.View()
	// Words, not lines: a long line is wrapped to the terminal's width.
	// and a box's sides are not words either.
	flat := strings.Join(strings.Fields(strings.ReplaceAll(v, "│", " ")), " ")
	for _, w := range want {
		if !strings.Contains(v, w) && !strings.Contains(flat, strings.Join(strings.Fields(w), " ")) {
			t.Fatalf("screen lacks %q:\n%s", w, v)
		}
	}
}

// quits says whether a command (or one in its batch) ends the program.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		for _, c := range msg {
			if quits(c) {
				return true
			}
		}
	}
	return false
}

func TestAFreshInstallOpensOnTheSetupCode(t *testing.T) {
	f := &fake{}
	m := newApp(f, Options{})
	see(t, m, "Setup code:", "Ask Chief → Connectors → Organization → Bridges → New bridge")
	press(t, m, "ACB-BAD", "enter")
	see(t, m, "refused")
	m.code.SetValue("")
	press(t, m, "ACB-GOOD", "enter")
	see(t, m, `✓ This is "Office server", for Tavia Shipping`)
	if len(f.codes) != 2 || f.codes[1] != "ACB-GOOD" {
		t.Fatalf("codes %v", f.codes)
	}
	press(t, m, "enter")
	// One kind of connection so far: no "What should it connect to?".
	see(t, m, "Step 1 of 6 · Database server")
	if m.scr != scrServer {
		t.Fatalf("screen %v", m.scr)
	}
}

func TestACodeOnTheCommandLineIsCheckedAtOnce(t *testing.T) {
	f := &fake{}
	m := newApp(f, Options{Code: "ACB-GOOD"})
	drain(m, m.Init())
	see(t, m, `This is "Office server"`)
}

// The whole first run, as an administrator goes through it.
func TestTheFirstRun(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs(), changes: &configure.Changes{Server: "TAVIA-01", Database: "BTAVIA",
		CreateLogin: true, CreateUser: true, FirstTime: true, Tables: 3, Partial: 1, Functions: 1,
		Statements: []string{"GRANT SELECT ON OBJECT::[dbo].[PLWO] TO [askchief];"}}}
	m := newApp(f, Options{Finish: "The bridge is installed as a Windows service and starts with the server."})
	press(t, m, "ACB-GOOD", "enter", "enter")
	see(t, m, "Step 1 of 6 · Database server")
	press(t, m, `TAVIA-01\SQLEXPRESS`, "enter")
	// The database isn't known yet: the sign-in comes first, then the list.
	see(t, m, "Step 2 of 6 · How the bridge reads the database", "CHANGES your SQL Server", `A dedicated SQL Server login "askchief"`,
		"Change nothing: give me the SQL for our DBA")
	signinSQL(t, m, "sa", "secret")
	if len(f.listed) != 1 || f.listed[0].AdminUser != "sa" || f.listed[0].Database != "" {
		t.Fatalf("listed %+v", f.listed)
	}
	see(t, m, "Step 3 of 6 · Which database", "ACCOUNTS", "BTAVIA", "looks like Benefit ERP", "master", "system", "Other…")
	if m.dbChoices[m.dbCursor].Name != "BTAVIA" {
		t.Fatalf("pre-selected %q", m.dbChoices[m.dbCursor].Name)
	}
	press(t, m, "enter")
	if len(f.inspected) != 1 {
		t.Fatalf("not inspected")
	}
	d := f.inspected[0]
	if d.Mode != "create" || d.Auth != "sql" || d.AdminUser != "sa" || d.AdminPassword != "secret" || d.Login != "askchief" || d.Name != "BTAVIA" {
		t.Fatalf("draft %+v", d)
	}
	see(t, m, "Step 4 of 6", "This looks like Benefit ERP (7 of 7")
	press(t, m, "enter")
	see(t, m, "Step 5 of 6 · What Ask Chief may read", "[x] Planned maintenance", "[~] Crew", "partial: no identity document in CWCREW",
		"[ ] Payroll", "salaries and bank accounts", "Everything else", "1 table Ask Chief doesn't use", "(Enter to browse)",
		"3 of 5 tables shared · read only")
	if flat := strings.Join(strings.Fields(m.View()), " "); !strings.Contains(flat,
		"BTAVIA has 5 tables. Ask Chief knows what 4 of them hold and suggests the ones it needs; nothing else is shared unless you tick it.") {
		t.Fatalf("intro:\n%s", m.View())
	}
	press(t, m, "c")
	see(t, m, "Step 6 of 6 · Review", "These changes will be made to SQL Server", "create login \"askchief\"",
		"create user \"askchief\" in database BTAVIA", "grant it SELECT on 3 tables (1 of them limited to some columns)",
		"EXECUTE on 1 function", "Nothing else is changed", "[ Apply ]", "[ Back ]")
	notOn(t, m, "type", "yes")
	// Apply asks first, in a plain box; Esc cancels.
	press(t, m, "enter")
	if len(f.applied) != 0 {
		t.Fatal("applied without asking")
	}
	see(t, m, "Apply these changes to TAVIA-01?", "[ Cancel ]")
	notOn(t, m, "⚠")
	press(t, m, "esc")
	if m.confirming || m.scr != scrReview {
		t.Fatalf("Esc didn't cancel: %v", m.scr)
	}
	press(t, m, "v")
	see(t, m, "GRANT SELECT ON OBJECT::[dbo].[PLWO]")
	press(t, m, "s")
	if _, ok := f.saved["askchief-changes-BTAVIA.sql"]; !ok {
		t.Fatalf("not saved: %v", f.saved)
	}
	press(t, m, "enter", "enter")
	if len(f.applied) != 1 {
		t.Fatal("not applied")
	}
	see(t, m, `✓ login "askchief" created`, "✓ can read exactly what was chosen", "askchief-bridge uninstall --database")
	// What was chosen: the two maintenance tables and the crew table's
	// allowed columns.
	keys := map[string][]string{}
	for _, c := range f.choices {
		keys[c.Key] = c.Columns
	}
	if len(keys) != 3 || len(keys["dbo.CWCREW"]) != 2 {
		t.Fatalf("choices %+v", f.choices)
	}
	press(t, m, "enter")
	see(t, m, "All set", "Office server → BTAVIA (Benefit ERP, 3 tables)", "Organization → Benefit ERP",
		"installed as a Windows service")
}

func TestAModuleIsTickedAndOpenedDownToItsColumns(t *testing.T) {
	f := &fake{inspection: benefit(), changes: &configure.Changes{}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	m.scr = scrDetected
	m.insp = f.inspection
	m.rows = append([]configure.Row(nil), f.inspection.Rows...)
	press(t, m, "enter")
	// Payroll is the third module: tick it on purpose.
	press(t, m, "down", "down", "space")
	see(t, m, "[x] Payroll")
	press(t, m, "space")
	see(t, m, "[ ] Payroll")
	// Crew: open it, then the crew table's columns.
	press(t, m, "up", "enter")
	see(t, m, "Crew", "CWCREW", "2 of 3 columns")
	press(t, m, "w")
	see(t, m, "[x] Write")
	press(t, m, "enter")
	see(t, m, "CWCREW · columns", "PSPRT_NO", "identity document")
	press(t, m, "down", "down", "space")
	press(t, m, "esc")
	see(t, m, "[x] CWCREW")
	press(t, m, "esc")
	see(t, m, "1 writable")
}

func TestTheDBAPathChangesNothing(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs(), changes: &configure.Changes{Server: "TAVIA-01", Database: "BTAVIA", Tables: 3}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	press(t, m, "down", "enter") // Home: "Add a connection" is the only item
	m.homeCursor = 0
	m.scr = scrType
	press(t, m, "enter", "SRV", "enter")
	pickSignin(t, m, optDBA)
	press(t, m, "enter", "reader", "tab", "pw", "enter")
	// The DBA path's reading login lists the databases too.
	if f.listed[0].Mode != "dba" || f.listed[0].AdminUser != "reader" {
		t.Fatalf("listed %+v", f.listed[0])
	}
	press(t, m, "enter") // BTAVIA, recognised, is pre-selected
	if f.inspected[0].Mode != "dba" || f.inspected[0].AdminUser != "reader" {
		t.Fatalf("draft %+v", f.inspected[0])
	}
	press(t, m, "enter", "c")
	see(t, m, "Nothing will be changed on TAVIA-01")
	press(t, m, "enter")
	see(t, m, "For your DBA", "Saved: /cfg/askchief-setup-BTAVIA.sql", "Nothing has been changed")
	if len(f.applied) != 0 {
		t.Fatal("changed something")
	}
	press(t, m, "dbapass", "enter")
	if len(f.applied) != 1 || f.applied[0].Mode != "existing" || f.applied[0].Login != "askchief" || f.applied[0].LoginPassword != "dbapass" {
		t.Fatalf("check %+v", f.applied)
	}
	see(t, m, "Checking the DBA's login", "✓ can read exactly what was chosen")
}

func TestALaterRunOpensOnHome(t *testing.T) {
	f := &fake{inspection: benefit(), conns: []configure.Summary{{Name: "BTAVIA", Server: "TAVIA-01", Database: "BTAVIA",
		Auth: "sql", Login: "askchief", Product: "Benefit ERP", Objects: 51}},
		changes: &configure.Changes{Server: "TAVIA-01", Database: "BTAVIA", Grants: 3, Revokes: 1, ResetPassword: true}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server", OrgName: "Tavia Shipping"})
	see(t, m, "Bridge", "Office server", "Organization", "Tavia Shipping", "Registered", "Running", "not yet: start the bridge to connect it", "Databases this bridge reads",
		"BTAVIA", "TAVIA-01 · Benefit ERP · 51 tables", "+ Add a database")
	press(t, m, "enter") // the database's screen
	see(t, m, "BTAVIA", "TAVIA-01", "Benefit ERP", "51 tables", "▸ Change what Ask Chief may read", "[ Remove this database ]", "[ Back ]")
	press(t, m, "enter")
	see(t, m, "Sign in as an administrator to change what's shared")
	signinSQL(t, m, "sa", "pw")
	if f.inspected[0].Login != "askchief" || f.inspected[0].Mode != "create" {
		t.Fatalf("draft %+v", f.inspected[0])
	}
	see(t, m, "Step 2 of 3") // straight to the choices
	press(t, m, "c")
	see(t, m, "grant 3 permissions it doesn't have yet", "revoke 1 permission you unticked", "new random password")
}

func TestTheServerMustAnswer(t *testing.T) {
	f := &fake{unreach: errors.New("no answer from TAVIA-01 on port 1433")}
	m := newApp(f, Options{Enrolled: true})
	m.scr = scrType
	press(t, m, "enter", "TAVIA-01", "enter")
	see(t, m, "no answer from TAVIA-01")
	if m.scr != scrServer {
		t.Fatal("moved on")
	}
}

func TestNarrowTerminalsStillRender(t *testing.T) {
	f := &fake{inspection: benefit()}
	m := newApp(f, Options{Enrolled: true})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.scr, m.insp = scrModules, f.inspection
	m.rows = f.inspection.Rows
	if v := m.View(); !strings.Contains(v, "Planned maintenance") {
		t.Fatalf("view %q", v)
	}
}

func appliedApp(f *fake, o Options) *Model {
	m := newApp(f, o)
	m.insp = f.inspection
	m.rows = f.inspection.Rows
	m.draft = configure.Draft{Name: "BTAVIA", Server: "S", Database: "BTAVIA", Login: "askchief"}
	m.result = &configure.Result{Check: &db.Report{OK: true}}
	m.scr = scrApplied
	return m
}

func TestRunTheBridgeOffersTheServiceThenThisWindow(t *testing.T) {
	f := &fake{inspection: benefit(), noInstall: true}
	m := appliedApp(f, Options{Service: "Windows service"})
	press(t, m, "enter")
	see(t, m, "Run the bridge", "The bridge needs to keep running so Ask Chief can reach BTAVIA.",
		"Install it as a Windows service", "(recommended)",
		"Just run it in this window for now", "askchief-bridge install")
	// The install failed: said, and "this window" is chosen.
	press(t, m, "enter")
	run(m, installMsg{f.Install()})
	see(t, m, "Not installed: the service didn't start.")
	if m.scr != scrRun || m.runOpt != runHere {
		t.Fatalf("screen %v opt %v", m.scr, m.runOpt)
	}
	press(t, m, "enter")
	if !m.RunHere() {
		t.Fatal("not running here")
	}
	see(t, m, "All set", "runs in this window")
}

func TestAnInstalledServiceIsSaidOnDone(t *testing.T) {
	f := &fake{inspection: benefit()}
	m := appliedApp(f, Options{Service: "systemd service"})
	press(t, m, "enter")
	run(m, installMsg{})
	if !m.Installed() || m.RunHere() {
		t.Fatal("not installed")
	}
	see(t, m, "installed as a systemd service, running, and starts")
}

func TestNoServiceScreenWithoutAServiceOrOnALaterRun(t *testing.T) {
	f := &fake{inspection: benefit()}
	m := appliedApp(f, Options{Finish: "The bridge starts now and keeps running here."})
	press(t, m, "enter")
	see(t, m, "All set", "keeps running here")
	m = appliedApp(f, Options{Service: "Windows service", Enrolled: true})
	m.laterRun = true
	press(t, m, "enter")
	if m.scr != scrDone {
		t.Fatalf("screen %v", m.scr)
	}
}

func TestTheServersOwnCertificateCanBeTrusted(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs()}
	m := newApp(f, Options{Enrolled: true})
	m.scr = scrType
	press(t, m, "enter", "SRV", "tab", "space")
	see(t, m, "[x] Trust the server's certificate")
	press(t, m, "enter")
	signinSQL(t, m, "sa", "pw")
	press(t, m, "enter")
	if !f.listed[0].TrustServerCertificate || !f.inspected[0].TrustServerCertificate {
		t.Fatalf("draft %+v", f.inspected[0])
	}
}

// Windows sign-in on a first setup: its login is the service's account, so
// the connection is saved first, nothing changed on the SQL Server, and the
// login and grants are made right after the install.
func TestWindowsSignInIsSetUpRightAfterInstalling(t *testing.T) {
	f := &fake{inspection: benefit()}
	m := appliedApp(f, Options{Service: "Windows service", Windows: true})
	m.draft.Auth, m.draft.Mode, m.draft.Login = "windows", "create", `NT SERVICE\askchief-bridge`
	m.scr = scrReview
	drain(m, m.apply(m.draft))
	if len(f.applied) != 1 || f.applied[0].Stage != "config" {
		t.Fatalf("applied %+v", f.applied)
	}
	// Nothing changed on the SQL Server yet: no "Saved" screen, straight on
	// to installing.
	on(t, m, scrRun)
	see(t, m, "Run the bridge", "installing also sets up its login")
	// Running it in this window can't use the service's account.
	press(t, m, "down", "enter")
	see(t, m, "runs as its service")
	if m.RunHere() {
		t.Fatal("ran here")
	}
	press(t, m, "up", "enter")
	run(m, installMsg{})
	if len(f.applied) != 2 || f.applied[1].Stage != "database" {
		t.Fatalf("applied %+v", f.applied)
	}
	see(t, m, "All set", "installed as a Windows service", `Windows sign-in set up for NT SERVICE\askchief-bridge: 1 permission`)
	notOn(t, m, "login ,")
	if m.onBtn != 1 {
		t.Fatal("Done isn't chosen on All set")
	}
}

func TestWindowsSignInDeclinedInstallChangesNothing(t *testing.T) {
	f := &fake{inspection: benefit(), noInstall: true}
	m := appliedApp(f, Options{Service: "Windows service", Windows: true})
	m.draft.Auth, m.draft.Mode = "windows", "create"
	drain(m, m.apply(m.draft))
	on(t, m, scrRun)
	press(t, m, "enter")
	run(m, installMsg{f.Install()})
	see(t, m, "Not installed", "Nothing was changed on the SQL Server")
	if len(f.applied) != 1 {
		t.Fatalf("applied %+v", f.applied)
	}
}

func TestWindowsSignInWithTheServiceInstalledAppliesAtOnce(t *testing.T) {
	f := &fake{inspection: benefit()}
	m := appliedApp(f, Options{Service: "Windows service", Windows: true, ServiceInstalled: true})
	m.draft.Auth, m.draft.Mode = "windows", "create"
	drain(m, m.apply(m.draft))
	if f.applied[0].Stage != "" {
		t.Fatalf("staged %q", f.applied[0].Stage)
	}
}

// A database of the same name on another server is a connection of its own.
func TestANewConnectionNeverTakesAnotherOnesName(t *testing.T) {
	f := &fake{conns: []configure.Summary{{Name: "BDEMO", Server: "office", Database: "BDEMO"}}}
	m := newApp(f, Options{Enrolled: true})
	if got := m.newName("BDEMO", "backup", 0, "BDEMO"); got != "BDEMO-2" {
		t.Fatalf("named %q", got)
	}
	if got := m.newName("BDEMO", "OFFICE", 0, "bdemo"); got != "BDEMO" {
		t.Fatalf("named %q", got)
	}
	f.conns = append(f.conns, configure.Summary{Name: "BDEMO-2", Server: "x", Database: "BDEMO"})
	if got := m.newName("BDEMO", "backup", 0, "BDEMO"); got != "BDEMO-3" {
		t.Fatalf("named %q", got)
	}
}

// A SQL Server on this machine is suggested, and its own certificate trusted.
func TestALocalSQLServerIsSuggested(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs(), local: []string{"localhost", `localhost\SQLEXPRESS`}}
	m := newApp(f, Options{})
	press(t, m, "ACB-GOOD", "enter", "enter")
	see(t, m, "Look for databases on this machine")
	press(t, m, "esc") // set it up by hand
	if m.server.Value() != "localhost" || !m.trustCert {
		t.Fatalf("server %q trust %v", m.server.Value(), m.trustCert)
	}
	see(t, m, "Found on this machine: localhost, localhost\\SQLEXPRESS", "[x] Trust the server's certificate", "Ticked for a SQL Server on this machine")
	press(t, m, "right")
	if m.server.Value() != `localhost\SQLEXPRESS` || !m.trustCert {
		t.Fatalf("server %q trust %v", m.server.Value(), m.trustCert)
	}
	press(t, m, "right") // "Other…": typed by hand
	if m.server.Value() != "" || m.trustCert {
		t.Fatalf("server %q trust %v", m.server.Value(), m.trustCert)
	}
	press(t, m, "TAVIA-01")
	see(t, m, "[ ] Trust the server's certificate")
	press(t, m, "left") // back to a suggestion
	if m.server.Value() != `localhost\SQLEXPRESS` || !m.trustCert {
		t.Fatalf("server %q trust %v", m.server.Value(), m.trustCert)
	}
	press(t, m, "enter")
	signinSQL(t, m, "sa", "pw")
	press(t, m, "enter")
	if d := f.inspected[0]; d.Server != `localhost\SQLEXPRESS` || !d.TrustServerCertificate || d.Database != "BTAVIA" {
		t.Fatalf("draft %+v", d)
	}
}

// A server on another machine isn't trusted unless ticked, and a box changed
// by hand stays as it was.
func TestTrustFollowsTheServerUntilChangedByHand(t *testing.T) {
	f := &fake{inspection: benefit()}
	m := newApp(f, Options{Enrolled: true})
	m.hostname = "BRIDGE-01"
	press(t, m, "enter")
	if m.scr != scrServer || m.trustCert {
		t.Fatalf("screen %v trust %v", m.scr, m.trustCert)
	}
	press(t, m, `BRIDGE-01\SQLEXPRESS`)
	if !m.trustCert {
		t.Fatal("this machine's own name should be trusted")
	}
	press(t, m, "tab", "space") // untick by hand
	if m.trustCert {
		t.Fatal("still ticked")
	}
	press(t, m, "tab")
	press(t, m, "x")
	if m.trustCert {
		t.Fatal("re-ticked after a hand change")
	}
}

func TestHomeSaysWhetherTheBridgeRuns(t *testing.T) {
	bdemo := []configure.Summary{{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Product: "Benefit ERP", Objects: 68}}
	cases := []struct {
		name      string
		status    Status
		conns     []configure.Summary
		service   string
		installed bool
		want      []string
		notWant   []string
	}{
		{"set up halfway, no database", Status{Reason: "not running yet"}, nil, "Windows service", false,
			[]string{"Registered", "✓ with Ask Chief", "Running", "not yet: it starts once you add a database and install it"},
			[]string{"Offline", "offline"}},
		{"database added, not installed", Status{Reason: "not running yet"}, bdemo, "Windows service", false,
			[]string{"✓ with Ask Chief", "not yet: install it as a service (i)"}, []string{"offline"}},
		{"installed and connected", Status{Online: true}, bdemo, "Windows service", true,
			[]string{"● online as a Windows service"}, nil},
		{"installed under systemd", Status{Online: true}, bdemo, "systemd service", true,
			[]string{"● online as a systemd service"}, nil},
		{"running in a window", Status{Online: true}, bdemo, "Windows service", false,
			[]string{"● online in a window"}, nil},
		{"installed but can't reach Ask Chief", Status{Unreachable: true, Reason: "dial tcp: lookup relay.askchief.ai: no such host"}, bdemo, "Windows service", true,
			[]string{"● offline: dial tcp: lookup relay.askchief.ai: no such host"}, nil},
		{"installed but not running", Status{Reason: "last connected 5m0s ago: is the bridge running?"}, bdemo, "Windows service", true,
			[]string{"● offline: last connected 5m0s ago: is the bridge running?"}, nil},
		{"updated and healthy", Status{Online: true, Version: "v9.1.0"}, bdemo, "systemd service", true,
			[]string{"Version", "v9.1.0"}, []string{"rolled back"}},
		{"an update rolled back", Status{Online: true, Version: "v9.1.0", Update: "v9.2.0 was rolled back: v9.2.0 stopped 2 times after starting"}, bdemo, "systemd service", true,
			[]string{"v9.1.0 · v9.2.0 was rolled back: v9.2.0 stopped 2 times after starting"}, nil},
		{"revoked", Status{Revoked: true, Reason: "the relay rejected this bridge's credential (403)"}, bdemo, "Windows service", true,
			[]string{"✗ revoked in Ask Chief", "✗ this bridge was revoked in Ask Chief: enter a new setup code (n), or remove it (r)"},
			[]string{"✓ with Ask Chief", "● offline"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &fake{status: c.status, conns: c.conns}
			m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", OrgName: "Lateralus", Service: c.service, ServiceInstalled: c.installed})
			see(t, m, append([]string{"GCP Test", "Lateralus"}, c.want...)...)
			v := m.View()
			for _, w := range c.notWant {
				if strings.Contains(v, w) {
					t.Fatalf("%q shown:\n%s", w, v)
				}
			}
		})
	}
}

func TestHomeWithNoDatabaseYet(t *testing.T) {
	f := &fake{}
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service"})
	see(t, m, "None yet. Add the database Ask Chief should read.", "▸ + Add a database", "not yet: it starts once you add a database and install it")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")}); cmd != nil { // nothing to install yet
		t.Fatal("install started with no database")
	}
	if m.scr != scrHome || m.installed {
		t.Fatal("installed with no database")
	}
	press(t, m, "enter")
	if m.scr != scrServer {
		t.Fatalf("screen %v", m.scr)
	}
}

// A setup closed before its install step: Home offers the install.
func TestHomeFinishesAnInterruptedInstall(t *testing.T) {
	f := &fake{conns: []configure.Summary{{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Product: "Benefit ERP", Objects: 68}}}
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service"})
	see(t, m, "not yet: install it as a service (i)", "BDEMO", `localhost\SQLEXPRESS · Benefit ERP · 68 tables`)
	// "i" hands the terminal to the install (tea.Exec); the program then
	// delivers its result, as here.
	f.noInstall = true
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")}); cmd == nil {
		t.Fatal("no install started")
	}
	run(m, installMsg{f.Install()})
	see(t, m, "Not installed: the service didn't start")
	f.noInstall = false
	run(m, installMsg{f.Install()})
	see(t, m, "✓ Installed as a Windows service")
	if !m.serviceInstalled || m.scr != scrHome {
		t.Fatalf("installed %v screen %v", m.serviceInstalled, m.scr)
	}
}

func removable() *fake {
	return &fake{conns: []configure.Summary{
		{Name: "BDEMO", Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Auth: "sql", Login: "askchief", CreatedLogin: true, Objects: 68},
		{Name: "OTHER", Server: "DB-02", Database: "OTHER", Auth: "sql", Login: "dba_made", Objects: 3},
	}}
}

func TestRemoveTheBridgeFromThisServer(t *testing.T) {
	f := removable()
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service", ServiceInstalled: true})
	see(t, m, "r remove the bridge")
	press(t, m, "r")
	see(t, m, "Remove the bridge from this server", "stop and uninstall the service",
		`drop the SQL login "askchief" it created on localhost\SQLEXPRESS`, `the login "dba_made" on DB-02 is left alone`,
		"delete its settings from this server", "tell Ask Chief to revoke it", "type the bridge's name (GCP Test)")
	press(t, m, "tab", "tab", "wrong", "enter")
	see(t, m, "Type the bridge's name, GCP Test")
	m.rmName.SetValue("")
	m.rmFocus = 0
	m.focusRemove()
	press(t, m, "sa", "tab", "pw", "tab", "gcp test")
	// Enter hands the terminal to the uninstall (tea.Exec); the
	// program then delivers its result, as here.
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Fatal("no uninstall started")
	}
	run(m, uninstallMsg{f.UninstallService()})
	see(t, m, "Removed", "✓ stopped and uninstalled the service", `✓ dropped the login "askchief"`, `left the login "dba_made"`,
		"✓ Ask Chief revoked it", "✓ deleted its settings", "starts fresh with a setup code")
	if len(f.dropped) != 1 || f.dropped[0] != "BDEMO:sa:pw" || !f.revoked || !f.forgot {
		t.Fatalf("dropped %v revoked %v forgot %v", f.dropped, f.revoked, f.forgot)
	}
}

func TestRemoveStopsWhenTheServiceCantBeUninstalled(t *testing.T) {
	f := removable()
	f.noUninstall = true
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service", ServiceInstalled: true})
	press(t, m, "r", "sa", "tab", "pw", "tab", "GCP Test")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	run(m, uninstallMsg{f.UninstallService()})
	see(t, m, "Nothing was removed: the service couldn't be stopped")
	if m.scr != scrRemove || len(f.dropped) != 0 || f.revoked || f.forgot {
		t.Fatalf("screen %v dropped %v revoked %v forgot %v", m.scr, f.dropped, f.revoked, f.forgot)
	}
}

// Never installed (setup only), and Ask Chief out of reach: removed here,
// and told to revoke it in Ask Chief.
func TestRemoveANeverInstalledBridgeOffline(t *testing.T) {
	f := &fake{revokeErr: fmt.Errorf("%w: no such host", relay.ErrUnreachable)}
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service"})
	press(t, m, "r")
	see(t, m, "delete its settings", "tell Ask Chief to revoke it")
	if strings.Contains(m.View(), "uninstall the service") || strings.Contains(m.View(), "Admin login") {
		t.Fatal("nothing installed and no login: no service or admin login")
	}
	press(t, m, "GCP Test", "enter")
	see(t, m, "couldn't reach Ask Chief (can't reach Ask Chief: no such host): revoke it in Ask Chief", "✓ deleted its settings")
	if f.uninstalled || !f.forgot {
		t.Fatalf("uninstalled %v forgot %v", f.uninstalled, f.forgot)
	}
}

// One SQL Server found here: just "Found on this machine", nothing to switch.
func TestOneLocalSQLServerHasNoSwitchHint(t *testing.T) {
	f := &fake{local: []string{`localhost\SQLEXPRESS`}}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "esc") // the look-for-databases sign-in, then by hand
	see(t, m, "Found on this machine")
	v := m.View()
	for _, w := range []string{"←/→", "switch", "type another"} {
		if strings.Contains(v, w) {
			t.Fatalf("%q shown:\n%s", w, v)
		}
	}
}

// On Windows, the screen's own account lists the databases right after the
// server: the pick-list comes before the sign-in, which then names it.
func TestTheWindowsAccountListsTheDatabasesFirst(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs(), windowsLists: true}
	m := newApp(f, Options{Enrolled: true, Windows: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	if len(f.listed) != 1 || f.listed[0].Auth != "windows" || f.listed[0].AdminUser != "" {
		t.Fatalf("listed %+v", f.listed)
	}
	see(t, m, "Step 2 of 6 · Which database", "Databases on TAVIA-01", "BTAVIA", "looks like Benefit ERP")
	press(t, m, "enter")
	// A SQL Server on another machine: the SQL login is recommended, and
	// Windows sign-in is listed greyed with why.
	see(t, m, "Step 3 of 6 · How the bridge reads BTAVIA", `▸ A dedicated SQL Server login "askchief"  (recommended)`,
		"Windows sign-in, no password  (only for a SQL Server on this machine)")
	signinSQL(t, m, "sa", "pw")
	if len(f.listed) != 1 {
		t.Fatalf("listed again %+v", f.listed)
	}
	if d := f.inspected[0]; d.Database != "BTAVIA" || d.Name != "BTAVIA" || d.AdminUser != "sa" {
		t.Fatalf("draft %+v", d)
	}
	see(t, m, "Step 4 of 6")
	// Back from "What's in BTAVIA" is the sign-in.
	press(t, m, "esc")
	if m.scr != scrSignin {
		t.Fatalf("screen %v", m.scr)
	}
}

// The Windows account can't list them: no error, the sign-in comes first.
func TestAWindowsAccountThatCantListIsNoError(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs()}
	m := newApp(f, Options{Enrolled: true, Windows: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	if m.scr != scrSignin || m.err != "" {
		t.Fatalf("screen %v err %q", m.scr, m.err)
	}
	see(t, m, "Step 2 of 6 · How the bridge reads the database")
}

// Listing fails after the sign-in: the name is typed instead.
func TestADatabaseCanBeTypedWhenTheyCantBeListed(t *testing.T) {
	f := &fake{inspection: benefit(), dbErr: &configure.ListError{Server: "TAVIA-01", Err: errors.New("VIEW ANY DATABASE permission denied")}}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	signinSQL(t, m, "sa", "pw")
	see(t, m, "The databases couldn't be listed", "VIEW ANY DATABASE permission denied", "Type its name below")
	press(t, m, "enter")
	see(t, m, "Type the database's name.")
	press(t, m, "BTAVIA", "enter")
	if d := f.inspected[0]; d.Database != "BTAVIA" || d.Name != "BTAVIA" {
		t.Fatalf("draft %+v", d)
	}
}

// "Other…" on the list: a database typed by hand.
func TestOtherLetsTheDatabaseBeTyped(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: taviaDBs()}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "TAVIA-01", "enter")
	signinSQL(t, m, "sa", "pw")
	press(t, m, "down", "down", "down") // past master and msdb to "Other…"
	see(t, m, "▸ Other…")
	notOn(t, m, "Name ") // highlighting reveals nothing
	press(t, m, "enter")
	see(t, m, "Name")
	press(t, m, "ARCHIVE", "enter")
	if d := f.inspected[0]; d.Database != "ARCHIVE" {
		t.Fatalf("draft %+v", d)
	}
}

// A module's partial note names the tables a reason's columns are left out
// of, so a table of the same kind that is shared whole is not hidden by it.
func TestPartialNoteNamesItsTables(t *testing.T) {
	m := &Model{rows: []configure.Row{
		{Key: "dbo.BGACC", Name: "BGACC", Module: "proc", Read: true, Partial: true, Columns: []configure.Column{
			{Name: "ID", Ticked: true}, {Name: "BANK_IBAN", Excluded: "bank details"}, {Name: "BANK_ACC", Excluded: "bank details"}}},
		{Key: "dbo.ADRS_BANK_DTLS", Name: "ADRS_BANK_DTLS", Module: "proc", Read: true, Columns: []configure.Column{
			{Name: "ID", Ticked: true}, {Name: "IBAN", Ticked: true}}},
	}}
	if _, _, note := m.moduleState("proc"); note != "partial: no bank details in BGACC" {
		t.Fatalf("note %q", note)
	}
}
