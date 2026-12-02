// Package tui is the bridge's setup and configuration app in the terminal:
// the setup code, then each connection's database, how the bridge signs in,
// what Ask Chief may read, a review of every change to the SQL Server, and
// applying and checking it. It works in PowerShell, Windows Terminal, SSH
// sessions and Linux consoles; the logic underneath is package configure's.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/relay"
	"github.com/lateralus-ai/askchief-local/internal/sqllocal"
	"github.com/lateralus-ai/askchief-local/internal/status"
	"github.com/lateralus-ai/askchief-local/internal/update"
)

// Backend is what the screens do; tests give a fake.
type Backend interface {
	// Enroll exchanges a setup code for the bridge's credential and saves it.
	Enroll(ctx context.Context, code string) (*relay.Enrollment, error)
	// Reenroll exchanges a new setup code for a revoked bridge's new
	// credential, and saves nothing; KeepEnrollment saves it as this
	// bridge's (its databases, logins and choices kept as they are).
	Reenroll(ctx context.Context, code string) (*relay.Enrollment, error)
	KeepEnrollment(e *relay.Enrollment) error
	Connections() []configure.Summary
	// Skipped are the saved databases this version can't read (a newer
	// bridge's type or sign-in, after a rollback): shown, left alone.
	Skipped() []config.Skipped
	// Reachable checks that the database server answers on the network.
	Reachable(ctx context.Context, server string, port int) error
	// Databases lists the server's databases for the pick-list, signing in
	// as the draft does to list (with Windows authentication and no login:
	// the account running the screen). The draft's database may be empty.
	Databases(ctx context.Context, d configure.Draft) ([]configure.DatabaseChoice, error)
	Inspect(ctx context.Context, d configure.Draft) (*configure.Inspection, error)
	Changes(d configure.Draft, choices []configure.Choice) (*configure.Changes, error)
	Apply(ctx context.Context, d configure.Draft, choices []configure.Choice) (*configure.Result, error)
	// SaveScript writes SQL to a file next to the configuration and returns
	// its path.
	SaveScript(name, sql string) (string, error)
	DBAScript(d configure.Draft, choices []configure.Choice) (string, error)
	// Install installs the bridge as a service from this setup (the one step
	// that asks for administrator rights: Windows' UAC, or sudo). The app
	// hands it the terminal while it runs; its failure (a declined prompt
	// among them) is shown, and the other choices stay open.
	Install() error
	// ContinueElevated saves r and runs the setup again as an administrator
	// (Windows: a window of its own, after the UAC prompt; Linux: sudo in
	// this terminal), which resumes at r. It returns once that run has ended;
	// ErrDeclined when the prompt was declined and nothing ran.
	ContinueElevated(r Resume) error
	// LocalServers are the SQL Server instances found on this machine, to
	// suggest on the server screen ("localhost", `localhost\SQLEXPRESS`).
	LocalServers(ctx context.Context) []string
	// Status is whether the running bridge is online with Ask Chief, and if
	// not, why (from its status file).
	Status() Status
	// CheckLink asks Ask Chief whether it still accepts this bridge (the
	// catalog's fetch, which the setup needs anyway): catalog.ErrRevoked
	// when it was revoked. Home calls it when it opens, so a revoked bridge
	// is said even when its service isn't running.
	CheckLink(ctx context.Context) error

	// Removing the bridge from this server ("Remove the bridge"):
	// UninstallService stops and uninstalls the service (as an
	// administrator: UAC or sudo; declined, nothing is removed).
	UninstallService() error
	// CheckAdmin signs in as an administrator to a database's server, and
	// changes nothing: the sign-in checked before anything is removed.
	CheckAdmin(ctx context.Context, name, adminUser, adminPass string) error
	// DropLogin drops the SQL Server login (and its user) the setup created
	// for a database, signing in as an administrator.
	DropLogin(ctx context.Context, name, adminUser, adminPass string) error
	// SelfRevoke tells Ask Chief to revoke this bridge.
	SelfRevoke(ctx context.Context) error
	// ForgetLocal deletes the bridge's settings from this server; the next
	// run starts at the setup code.
	ForgetLocal() error

	// Removing one database ("Remove this database"): Removal is what it
	// does on its SQL Server; RemoveDatabase makes it, signed in as an
	// administrator (adminUser empty: this Windows account), and forgets
	// the database; ForgetDatabase forgets it alone (its SQL goes to a DBA).
	Removal(name string) (*configure.Removal, error)
	RemoveDatabase(ctx context.Context, name, adminUser, adminPass string) error
	ForgetDatabase(name string) error
	// RotateSoon makes a database's login password due for rotation (the
	// running bridge rotates it when it starts again).
	RotateSoon(name string) error
}

// Status is the bridge's link to Ask Chief as Home shows it.
type Status struct {
	// Online: connected, with a recent heartbeat.
	Online bool
	// Unreachable: running but can't reach Ask Chief (Reason says why);
	// otherwise offline (not running, or no recent heartbeat).
	Unreachable bool
	// Revoked: Ask Chief refused the bridge's credential (revoked in Ask
	// Chief, or rotated without this bridge saving the new token).
	Revoked bool
	Reason  string
	// Version is the running bridge's, Update what its updates are doing
	// ("" when nothing).
	Version string
	Update  string
}

// Live is the real backend: the configuration file, the relay and SQL Server.
type Live struct {
	Path    string
	Cfg     *config.Config
	Session *configure.Session
	Version string
	// Enrolled is called after a successful enrollment (the session's catalog
	// is fetched with the new token).
	Enrolled func()
	// InstallService installs the bridge as a service from this setup's
	// configuration (install.InstallElevated); nil: not offered here.
	InstallService func() error
	// Uninstall stops and uninstalls the service as an administrator; nil:
	// no service here.
	Uninstall func() error
	// Relaunch starts the setup elevated with these arguments (-open <step>,
	// or -resume <file>) and waits for it (install.Elevate); nil: not
	// offered here. With a file, declined is told apart by it: the resumed
	// run deletes it first.
	Relaunch func(at []string) error
	// HandoffDir is where a resume file is written; empty: the user's own
	// cache folder.
	HandoffDir string
	// Public is the service's public status, for Home in an ordinary window
	// that can't read the service's configuration: its databases and link.
	Public *status.Public
	// RelaunchDetached: Relaunch returns once the elevated run has started
	// (Windows: a window of its own), not when it ends, so nil is "started"
	// and only ErrDeclined is a decline.
	RelaunchDetached bool
	// FindLocal finds this machine's SQL Server instances; nil: sqllocal.Here.
	FindLocal func(ctx context.Context) []string

	mu sync.Mutex // l.Cfg's lock when there is no Session (with)
}

func (l *Live) UninstallService() error {
	if l.Uninstall == nil {
		return fmt.Errorf("no service to uninstall here")
	}
	return l.Uninstall()
}

// openAdmin signs in as an administrator to the server of the database
// name (adminUser empty: the Windows account running this).
func (l *Live) openAdmin(ctx context.Context, name, adminUser, adminPass string) (*db.Admin, config.Connection, error) {
	var conns []config.Connection
	l.with(func(cfg *config.Config) error { conns = append(conns, cfg.Connections...); return nil }) //nolint:errcheck
	for _, c := range conns {
		if c.Name != name {
			continue
		}
		admin := c
		admin.Auth = "sql"
		if strings.TrimSpace(adminUser) == "" {
			admin.Auth = "windows"
		}
		a, err := db.OpenAdmin(ctx, admin, adminUser, adminPass)
		if err != nil {
			return nil, c, fmt.Errorf("signing in as an administrator: %w", err)
		}
		return a, c, nil
	}
	return nil, config.Connection{}, fmt.Errorf("no database %q", name)
}

func (l *Live) CheckAdmin(ctx context.Context, name, adminUser, adminPass string) error {
	a, _, err := l.openAdmin(ctx, name, adminUser, adminPass)
	if err != nil {
		return err
	}
	return a.Close()
}

func (l *Live) DropLogin(ctx context.Context, name, adminUser, adminPass string) error {
	a, c, err := l.openAdmin(ctx, name, adminUser, adminPass)
	if err != nil {
		return err
	}
	defer a.Close()
	login := c.User
	if c.Auth == "windows" {
		login = configure.WindowsServiceAccount
	}
	_, err = a.DropLogin(ctx, login)
	return err
}

func (l *Live) Removal(name string) (*configure.Removal, error) { return l.Session.Removal(name) }

func (l *Live) RemoveDatabase(ctx context.Context, name, adminUser, adminPass string) error {
	_, err := l.Session.RemoveDatabase(ctx, name, adminUser, adminPass)
	return err
}

func (l *Live) ForgetDatabase(name string) error { return l.Session.Forget(name) }

func (l *Live) RotateSoon(name string) error { return l.Session.RotateSoon(name) }

func (l *Live) SelfRevoke(ctx context.Context) error {
	var relayURL, token string
	l.with(func(cfg *config.Config) error { relayURL, token = cfg.RelayURL, cfg.BridgeToken; return nil }) //nolint:errcheck
	if token == "" {
		return nil
	}
	return relay.SelfRevoke(ctx, relayURL, l.Version, token)
}

func (l *Live) CheckLink(ctx context.Context) error {
	var token string
	l.with(func(cfg *config.Config) error { token = cfg.BridgeToken; return nil }) //nolint:errcheck
	if l.Public != nil || token == "" {
		return nil // this window can't read the token: the service's status says
	}
	_, _, err := l.Session.Catalog(ctx)
	return err
}

func (l *Live) ForgetLocal() error {
	l.with(func(cfg *config.Config) error { //nolint:errcheck
		cfg.BridgeID, cfg.BridgeToken, cfg.EnrollmentToken = "", "", ""
		cfg.BridgeName, cfg.OrgName = "", ""
		cfg.Connections = nil
		return nil
	})
	var first error
	for _, p := range []string{l.Path, status.PathFor(l.Path), update.StatePathFor(l.Path), update.RunsPathFor(l.Path), filepath.Join(filepath.Dir(l.Path), "install-result.json"), config.LockPath(l.Path)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

func (l *Live) Status() Status {
	out := l.linkStatus()
	out.Update = update.Describe(update.LoadState(update.StatePathFor(l.Path)))
	return out
}

func (l *Live) linkStatus() Status {
	if l.Public != nil {
		return linkOf(l.Public.State)
	}
	out, ok := StatusAt(l.Path)
	if !ok {
		return Status{Reason: "not running yet"}
	}
	return out
}

// StatusAt is the link to Ask Chief of the bridge whose configuration is at
// cfgPath, from its status file; false when that can't be read (none yet,
// or not from this window).
func StatusAt(cfgPath string) (Status, bool) {
	st, err := status.Read(status.PathFor(cfgPath))
	if err != nil {
		return Status{}, false
	}
	return linkOf(st), true
}

// replacedFor is how long a bridge replaced by another copy of itself says
// so: the longest wait before it tries again, and a heartbeat's freshness.
const replacedFor = 5*time.Minute + status.FreshFor

func linkOf(st status.State) Status {
	ok, why := status.Healthy(st, time.Now())
	switch {
	case !st.Connected && strings.Contains(st.Error, relay.ErrRejected.Error()):
		return Status{Revoked: true, Reason: st.Error, Version: st.Version}
	case ok:
		return Status{Online: true, Version: st.Version}
	case !st.Connected && st.Error != "" && time.Since(st.At) <= status.FreshFor:
		return Status{Unreachable: true, Reason: st.Error, Version: st.Version}
	case !st.Connected && strings.HasPrefix(st.Error, relay.ErrReplaced.Error()) && time.Since(st.At) <= replacedFor:
		// Replaced by another copy of itself, it waits minutes before
		// trying again: said all that while, not "is it running?".
		return Status{Unreachable: true, Reason: st.Error, Version: st.Version}
	default:
		return Status{Reason: why, Version: st.Version}
	}
}

func (l *Live) LocalServers(ctx context.Context) []string {
	if l.FindLocal != nil {
		return l.FindLocal(ctx)
	}
	return sqllocal.Here(ctx)
}

func (l *Live) Enroll(ctx context.Context, code string) (*relay.Enrollment, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, fmt.Errorf("enter the setup code")
	}
	e, err := relay.Enroll(ctx, l.relayURL(), l.Version, code)
	if err != nil {
		return nil, err
	}
	if err := l.KeepEnrollment(e); err != nil {
		return nil, err
	}
	return e, nil
}

func (l *Live) Reenroll(ctx context.Context, code string) (*relay.Enrollment, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, fmt.Errorf("enter the setup code")
	}
	return relay.Enroll(ctx, l.relayURL(), l.Version, code)
}

func (l *Live) relayURL() string {
	var u string
	l.with(func(cfg *config.Config) error { u = cfg.RelayURL; return nil }) //nolint:errcheck
	return u
}

// with runs fn on the configuration under the lock its saves take (the
// session's): a save reads what it wrote back into it, which a read from
// another of the app's goroutines must never see half way.
func (l *Live) with(fn func(cfg *config.Config) error) error {
	if l.Session != nil {
		return l.Session.With(fn)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return fn(l.Cfg)
}

// KeepEnrollment saves e as this bridge's credential. The status the
// running bridge last wrote (revoked, for a bridge set up again) is
// cleared: it is no longer this bridge's.
func (l *Live) KeepEnrollment(e *relay.Enrollment) error {
	revoked := false
	err := l.with(func(cfg *config.Config) error {
		revoked = cfg.BridgeToken != "" && cfg.BridgeToken != e.Token
		cfg.EnrollmentToken = ""
		cfg.BridgeID, cfg.BridgeToken = e.BridgeID, e.Token
		cfg.BridgeName, cfg.OrgName = e.Name, e.OrgName
		if err := os.MkdirAll(filepath.Dir(l.Path), 0o700); err != nil {
			return err
		}
		if err := cfg.Save(l.Path); err != nil {
			return fmt.Errorf("saving the bridge's credential: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if revoked {
		os.Remove(status.PathFor(l.Path)) //nolint:errcheck // the running bridge writes it again
	}
	if l.Enrolled != nil {
		l.Enrolled()
	}
	return nil
}

func (l *Live) Skipped() []config.Skipped {
	if l.Cfg == nil {
		return nil
	}
	var out []config.Skipped
	l.with(func(cfg *config.Config) error { out = append(out, cfg.Skipped...); return nil }) //nolint:errcheck
	return out
}

func (l *Live) Connections() []configure.Summary {
	if l.Public != nil {
		out := []configure.Summary{}
		for _, d := range l.Public.Databases {
			out = append(out, configure.Summary{Name: d.Name, Server: d.Server, Database: d.Database, Product: d.Product, Objects: d.Tables})
		}
		return out
	}
	return l.Session.Connections()
}

func (l *Live) Reachable(ctx context.Context, server string, port int) error {
	host, instance, _ := strings.Cut(server, `\`)
	if instance != "" && port == 0 {
		// A named instance's port is found through SQL Server Browser
		// (UDP 1434); signing in checks it.
		return nil
	}
	if port == 0 {
		port = 1433
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("no answer from %s on port %d: %w", host, port, err)
	}
	return c.Close()
}

func (l *Live) Databases(ctx context.Context, d configure.Draft) ([]configure.DatabaseChoice, error) {
	return l.Session.Databases(ctx, d)
}

func (l *Live) Inspect(ctx context.Context, d configure.Draft) (*configure.Inspection, error) {
	return l.Session.Inspect(ctx, d)
}

func (l *Live) Changes(d configure.Draft, choices []configure.Choice) (*configure.Changes, error) {
	return l.Session.Changes(d, choices)
}

func (l *Live) Apply(ctx context.Context, d configure.Draft, choices []configure.Choice) (*configure.Result, error) {
	return l.Session.Apply(ctx, d, choices)
}

func (l *Live) SaveScript(name, sql string) (string, error) {
	p := filepath.Join(filepath.Dir(l.Path), name)
	if err := os.WriteFile(p, []byte(sql), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

func (l *Live) DBAScript(d configure.Draft, choices []configure.Choice) (string, error) {
	return l.Session.DBAScript(d, choices, time.Now())
}

func (l *Live) Install() error {
	if l.InstallService == nil {
		return fmt.Errorf("installing as a service isn't available here: run the bridge in this window, or install it later with askchief-bridge install")
	}
	return l.InstallService()
}

// handoffDir is where an elevated run's state waits: the user's own cache
// folder, which the same user's administrator window (or root, under sudo)
// can read, never beside the configuration (the service's can't be
// written from an ordinary window).
func (l *Live) handoffDir() (string, error) {
	if l.HandoffDir != "" {
		return l.HandoffDir, nil
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "AskChief"), nil
}

// ContinueElevated starts this setup again as an administrator at r. A
// change chosen on Home goes as arguments (-open); the setup's own state
// (a sign-in's reading) in a file of the user's own.
func (l *Live) ContinueElevated(r Resume) error {
	if l.Relaunch == nil {
		return errors.New("not available here")
	}
	if at, ok := r.openArg(); ok {
		return l.Relaunch([]string{"-open", at})
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	dir, err := l.handoffDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "resume-*.json")
	if err != nil {
		return err
	}
	path := f.Name()
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(path) //nolint:errcheck
		return werr
	}
	err = l.Relaunch([]string{"-resume", path})
	if l.RelaunchDetached {
		if err != nil {
			os.Remove(path) //nolint:errcheck
		}
		return err
	}
	if _, serr := os.Stat(path); serr == nil {
		// Never started: declined (or sudo refused).
		os.Remove(path) //nolint:errcheck
		if err == nil {
			err = ErrDeclined
		}
		return err
	}
	return nil
}

// ReadResume reads and deletes an elevated run's state.
func ReadResume(path string) (*Resume, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	os.Remove(path) //nolint:errcheck
	var r Resume
	return &r, json.Unmarshal(b, &r)
}

// execFunc runs a function while the app has handed over the terminal
// (tea.Exec): sudo asks for its password there.
type execFunc func() error

func (f execFunc) Run() error          { return f() }
func (f execFunc) SetStdin(io.Reader)  {}
func (f execFunc) SetStdout(io.Writer) {}
func (f execFunc) SetStderr(io.Writer) {}

// revocationWatch is the backend as the app uses it: every call that reaches Ask
// Chief (the catalog, through Databases, Inspect, Apply and CheckLink)
// notes a revoked bridge, so the app says so wherever it was found out.
type revocationWatch struct {
	Backend
	revoked *atomic.Bool
}

func (w revocationWatch) note(err error) error {
	if revoked(err) {
		w.revoked.Store(true)
	}
	return err
}

func (w revocationWatch) CheckLink(ctx context.Context) error {
	return w.note(w.Backend.CheckLink(ctx))
}

func (w revocationWatch) Databases(ctx context.Context, d configure.Draft) ([]configure.DatabaseChoice, error) {
	out, err := w.Backend.Databases(ctx, d)
	return out, w.note(err)
}

func (w revocationWatch) Inspect(ctx context.Context, d configure.Draft) (*configure.Inspection, error) {
	out, err := w.Backend.Inspect(ctx, d)
	return out, w.note(err)
}

func (w revocationWatch) Apply(ctx context.Context, d configure.Draft, choices []configure.Choice) (*configure.Result, error) {
	out, err := w.Backend.Apply(ctx, d, choices)
	return out, w.note(err)
}
