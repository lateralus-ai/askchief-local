// SQL Server's own self-generated TLS certificate has a negative serial number
// on SQL Server 2017 and older, which Go refuses to parse by default (even
// when the certificate is trusted). Accepting it only affects parsing: an
// untrusted certificate is still checked.
//go:debug x509negativeserial=1

// Command askchief-bridge connects local databases to Ask Chief through one
// outbound connection to Ask Chief's relay. See README.md.
//
//	askchief-bridge                       the setup (as the user, no administrator), then
//	                                      "install as a service?" (elevates for that step only)
//	askchief-bridge configure [-config FILE] [-code CODE] …
//	                                      the setup alone (the configuration screen)
//	askchief-bridge install [--from-setup FILE]
//	                                      install, repair or update the service (administrator)
//	askchief-bridge uninstall [--keep-config] [--database]
//	                                      remove the service and its files (administrator)
//	askchief-bridge run [-config FILE]    run in the foreground, without installing
//	askchief-bridge status [-config FILE] is the running bridge connected? (exit 0 if so)
//	askchief-bridge version
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/mcp"
	"github.com/lateralus-ai/askchief-local/internal/relay"
	"github.com/lateralus-ai/askchief-local/internal/secret"
	"github.com/lateralus-ai/askchief-local/internal/status"
	"github.com/lateralus-ai/askchief-local/internal/tui"
	"github.com/lateralus-ai/askchief-local/internal/update"
	"github.com/lateralus-ai/askchief-local/internal/winsvc"
)

// version is set at build time (-ldflags "-X main.version=…").
var version = "dev"

// serviceConfigPath is the installed service's configuration.
func serviceConfigPath() string { return install.System().ConfigPath() }

// localConfigPath is the configuration `status` reads by default: the
// installed service's when there is one, else the setup's.
func localConfigPath() string {
	if p := serviceConfigPath(); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return install.UserConfigPath()
}

func main() {
	if winsvc.IsService() {
		// Started by the Windows service manager: its command line names
		// the configuration file; logs go to the Event Log and a file.
		secret.UseMachineScope()
		path := serviceConfigPath()
		if len(os.Args) > 2 && os.Args[1] == "-config" {
			path = os.Args[2]
		}
		err := winsvc.Run(func(ctx context.Context, log *slog.Logger) error {
			return run(ctx, path, log)
		}, path)
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if p := install.System(); serviceCopyElevated(p.Elevated(), p.BinaryPath()) {
		fmt.Fprintln(os.Stderr, "error: "+errServiceCopy)
		os.Exit(1)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cmd, args := "", []string(nil)
	if len(os.Args) > 1 {
		cmd, args = os.Args[1], os.Args[2:]
	}
	var err error
	switch cmd {
	case "":
		if err = setupCmd(log); err != nil && install.OwnWindow() {
			// Started from Explorer: the window would close on the error.
			fmt.Fprintln(os.Stderr, "error:", err)
			pauseIfOwnWindow()
			os.Exit(1)
		}
	case "run":
		err = runCmd(args, log)
	case "configure":
		err = configureCmd(args, log)
	case "install":
		err = installCmd(args)
	case "uninstall":
		err = uninstallCmd(args, log)
	case "restart":
		err = restartCmd()
	case "status":
		os.Exit(statusCmd(args))
	case "version", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Println(usage)
	default:
		err = fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const usage = `askchief-bridge: connects this server's chosen databases to Ask Chief.

  askchief-bridge                 set up (as you, no administrator needed), then install as a service
  askchief-bridge configure       change what Ask Chief may read
  askchief-bridge install         install, repair or update the service (administrator)
  askchief-bridge uninstall [--keep-config] [--database]
                                  remove the service and its files (administrator); --database
                                  first removes the bridge's SQL Server logins, as Remove the bridge does
  askchief-bridge restart         restart the service (administrator)
  askchief-bridge run             run in this window, without installing
  askchief-bridge status          is the installed bridge connected?
  askchief-bridge version

Source and how to verify this program: https://github.com/lateralus-ai/askchief-local`

// setupCmd is what running the program with no arguments does: with the
// service installed, change its configuration (administrator: its folder is
// protected); otherwise the setup as the user, then the offer to install it
// as a service. (A terminal screen replaces the console prompts here.)
func setupCmd(log *slog.Logger) error {
	p := install.System()
	if p.Installed() {
		// The installed bridge's Home, on the service's configuration: never
		// the setup code again. From an ordinary window, each change starts
		// it again as an administrator, right at that change.
		return configureCmd([]string{"-config", p.ConfigPath()}, log)
	}
	return configureCmd([]string{"-config", install.UserConfigPath()}, log)
}

// restartCmd restarts the installed service (administrator).
func restartCmd() error {
	if err := restartService(install.System()); err != nil {
		return err
	}
	fmt.Println("The service was restarted.")
	return nil
}

// restartService stops (when it runs) and starts the installed service, so
// it takes its new settings. It needs an administrator.
func restartService(p install.Platform) error {
	if !p.Elevated() {
		return errors.New("restarting the service needs an administrator")
	}
	if !p.Installed() {
		return errors.New("the bridge isn't installed as a service")
	}
	if p.Running() {
		if err := p.Stop(); err != nil {
			return fmt.Errorf("stopping the service: %w", err)
		}
	}
	if err := p.Start(); err != nil {
		return fmt.Errorf("starting the service: %w", err)
	}
	return nil
}

// publicOf is what anyone on the server may read about the bridge: its
// names, its link to Ask Chief and its databases (no secrets).
func publicOf(cfg *config.Config, st status.State) status.Public {
	p := status.Public{State: st, Bridge: cfg.BridgeName, Organization: cfg.OrgName, Databases: []status.PublicDatabase{}}
	for _, c := range cfg.Connections {
		d := status.PublicDatabase{Name: c.Name, Server: c.Server, Database: c.Database}
		if c.Selection != nil {
			d.Product, d.Tables = c.Selection.ProductName, len(c.Selection.Objects)
		}
		p.Databases = append(p.Databases, d)
	}
	return p
}

// servedByService refuses to run the bridge by hand (in a window) on the
// configuration the installed service runs: the two would take each other's
// place on the relay over and over.
func servedByService(p install.Platform, path, kind string) error {
	if kind != update.RuntimeForeground || !p.Installed() || !p.Running() || !sameFile(path, p.ConfigPath()) {
		return nil
	}
	return fmt.Errorf("the bridge already runs as a %s service on this configuration: stop it first, or use askchief-bridge restart", p.Name())
}

// runsHere says whether the bridge runs in this window once the setup ends:
// asked for ("run it in this window"), or with no service to install (a
// container); never while the bridge is installed as a service.
func runsHere(asked bool, service string, installed bool, cfg *config.Config) bool {
	if installed {
		return false
	}
	return asked || (service == "" && cfg.BridgeToken != "" && len(cfg.Connections) > 0)
}

// runCmd runs the bridge in the foreground (no service, no administrator).
func runCmd(args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	path := fs.String("config", install.UserConfigPath(), "path to the configuration file")
	fs.Parse(args) //nolint:errcheck
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *path == serviceConfigPath() {
		secret.UseMachineScope() // the installed service's configuration (Linux: the unit runs this)
	}
	return run(ctx, *path, log)
}

// installCmd installs, repairs or updates the service. It needs an
// administrator; the setup launches it elevated (install.InstallElevated).
func installCmd(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	from := fs.String("from-setup", "", "the setup's configuration to move in (default: the setup's, if any)")
	fs.Parse(args) //nolint:errcheck
	p := install.System()
	if *from == "" {
		if _, err := os.Stat(install.UserConfigPath()); err == nil && !p.Installed() {
			*from = install.UserConfigPath()
		}
	}
	err := install.Install(context.Background(), p, install.Options{FromSetup: *from}, os.Stdout)
	if err == nil {
		// Where the service tells everyone on the server how it is.
		if perr := install.PreparePublic(); perr != nil && install.PublicStatusPath() != "" {
			fmt.Println("The public status folder couldn't be made:", perr)
		}
		// Windows: the bridge in Apps (Programs and Features), to uninstall.
		if rerr := install.RegisterUninstall(version); rerr != nil {
			fmt.Println("The Apps entry couldn't be written:", rerr)
		}
	}
	pauseIfOwnWindow()
	return err
}

// uninstallCmd removes the service, its files and its account; with
// --database first the bridge's own SQL Server logins (removeLoginsCmd).
func uninstallCmd(args []string, log *slog.Logger) error {
	keep, dropDB, resume := uninstallArgs(args)
	p := install.System()
	if resume != nil {
		return setup(setupArgs{path: p.ConfigPath()}, resume, log)
	}
	if !p.Elevated() {
		return errors.New("uninstalling needs an administrator: run it from an administrator's terminal (Windows) or with sudo (Linux)")
	}
	if !keep {
		// As "Remove the bridge" does: Ask Chief revokes it first.
		if cfg, err := config.Load(p.ConfigPath()); err == nil {
			revokeBeforeUninstall(cfg, relay.SelfRevoke, os.Stdout)
		}
	}
	if dropDB {
		// The service first, so its login is no longer in use.
		if p.Installed() && p.Running() {
			if err := p.Stop(); err != nil {
				return fmt.Errorf("stopping the service: %w", err)
			}
		}
		if err := removeLoginsCmd(p.ConfigPath(), adminPrompt(), os.Stdout); err != nil {
			return err
		}
	}
	return install.Uninstall(p, keep, os.Stdout)
}

// uninstallArgs are uninstall's flags. --interactive (the command line of
// every Apps entry since v0.5.6, install.UninstallValues) opens the setup
// at its uninstall step: resume.
func uninstallArgs(args []string) (keep, dropDB bool, resume *tui.Resume) {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	k := fs.Bool("keep-config", false, "keep the configuration")
	d := fs.Bool("database", false, "also drop the SQL Server logins the setup created (and the Windows sign-in's), as Remove the bridge does")
	interactive := fs.Bool("interactive", false, "the uninstall screen (what Windows' Apps runs)")
	fs.Parse(args) //nolint:errcheck
	if *interactive {
		resume = &tui.Resume{Step: "uninstall"}
	}
	return *k, *d, resume
}

// removeDatabaseCmd removes one database without the screen (a server with
// no desktop): the same removal as "Remove this database". sqlOnly changes
// nothing on the SQL Server and prints its SQL for a DBA.
func removeDatabaseCmd(ctx context.Context, s *configure.Session, name string, sqlOnly bool,
	admin func(server string) (user, password string), restart func() error, out io.Writer) error {
	r, err := s.Removal(name)
	if err != nil {
		return err
	}
	if sqlOnly {
		fmt.Fprintf(out, "-- For the DBA: what removing %s from the Ask Chief bridge takes on %s.\n", r.Database, r.Server)
		fmt.Fprintln(out, strings.Join(r.Statements, "\n"))
		if err := s.Forget(name); err != nil {
			return err
		}
	} else {
		user, pass := admin(r.Server)
		if _, err := s.RemoveDatabase(ctx, name, user, pass); err != nil {
			return err
		}
		fmt.Fprintf(out, "Removed the bridge's access to %s on %s.\n", r.Database, r.Server)
	}
	fmt.Fprintf(out, "Ask Chief no longer reads %s.\n", r.Database)
	if restart != nil {
		if err := restart(); err != nil {
			return fmt.Errorf("the settings are saved, but the service couldn't be restarted: %w (run askchief-bridge restart)", err)
		}
		fmt.Fprintln(out, "The service was restarted.")
	}
	return nil
}

// adminPrompt is the SQL Server administrator's sign-in for the command
// line, asked once per server: ASKCHIEF_ADMIN_USER /
// ASKCHIEF_ADMIN_PASSWORD, else asked for (Windows: none is this Windows
// account).
func adminPrompt() func(server string) (string, string) {
	return adminFromEnvOrAsk(os.Getenv, runtime.GOOS == "windows", bufio.NewReader(os.Stdin), os.Stdout)
}

func adminFromEnvOrAsk(getenv func(string) string, windows bool, in *bufio.Reader, out io.Writer) func(server string) (string, string) {
	type signIn struct{ user, pass string }
	asked := map[string]signIn{}
	return func(server string) (string, string) {
		user, pass := getenv("ASKCHIEF_ADMIN_USER"), getenv("ASKCHIEF_ADMIN_PASSWORD")
		if user != "" || windows {
			return user, pass
		}
		key := strings.ToLower(server)
		if a, ok := asked[key]; ok {
			return a.user, a.pass
		}
		fmt.Fprintf(out, "SQL Server administrator login on %s: ", server)
		line, _ := in.ReadString('\n')
		user = strings.TrimSpace(line)
		if pass == "" {
			fmt.Fprint(out, "Password (shown as you type; or set ASKCHIEF_ADMIN_PASSWORD): ")
			line, _ = in.ReadString('\n')
			pass = strings.TrimRight(line, "\r\n")
		}
		asked[key] = signIn{user, pass}
		return user, pass
	}
}

// removeLoginsCmd is `uninstall --database`: the bridge's own logins
// removed from its SQL Servers (configure.Session.RemoveLogins: the same as
// "Remove the bridge"), each server's administrator sign-in from admin.
// Any failure is an error, after the others were tried: the uninstall
// stops before the settings it needs again are deleted.
func removeLoginsCmd(path string, admin func(server string) (string, string), out io.Writer) error {
	cfg, err := config.Load(path)
	if err != nil {
		return fmt.Errorf("reading the configuration (to find its logins): %w", err)
	}
	s := &configure.Session{Path: path, Cfg: cfg}
	return reportLogins(s.RemoveLogins(context.Background(), admin), cfg, out)
}

// reportLogins says what removing the bridge's logins did, and which
// databases' logins were left alone (not the bridge's own).
func reportLogins(done []configure.LoginRemoval, cfg *config.Config, out io.Writer) error {
	var failed []string
	for _, d := range done {
		r := d.Removal
		switch {
		case d.Err != nil:
			failed = append(failed, r.Name)
			fmt.Fprintf(out, "%s: %v\n", r.Name, d.Err)
		case r.DropLogin:
			fmt.Fprintf(out, "%s: dropped the login %s and its user on %s\n", r.Name, r.Login, r.Server)
		default:
			fmt.Fprintf(out, "%s: dropped the user %s and its permissions in %s; the login stays while another database uses it\n", r.Name, r.User, r.Database)
		}
	}
	for _, c := range cfg.Connections {
		if !configure.OwnLogin(c) {
			fmt.Fprintf(out, "%s: the login %s was not created by the setup; left alone.\n", c.Name, c.User)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("the logins of %s couldn't be removed; nothing else was uninstalled", strings.Join(failed, ", "))
	}
	return nil
}

// revokeBeforeUninstall tells Ask Chief to revoke the bridge before it is
// removed (its credential then works nowhere); Ask Chief unreachable, it
// says so and the uninstall goes on.
func revokeBeforeUninstall(cfg *config.Config, revoke func(ctx context.Context, relayURL, version, token string) error, out io.Writer) {
	if cfg.BridgeToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := revoke(ctx, cfg.RelayURL, version, cfg.BridgeToken); err != nil {
		fmt.Fprintf(out, "Couldn't reach Ask Chief to revoke the bridge (%v): revoke it in Ask Chief, Connectors → Organization → Bridges.\n", err)
		return
	}
	fmt.Fprintln(out, "Ask Chief revoked the bridge.")
}

// pauseIfOwnWindow keeps an elevated window open until Enter, so its output
// can be read (Windows' UAC relaunch opens a window of its own).
func pauseIfOwnWindow() {
	if install.OwnWindow() {
		fmt.Print("\nPress Enter to close this window.")
		bufio.NewReader(os.Stdin).ReadString('\n') //nolint:errcheck
	}
}

// setupArgs are configure's flags.
type setupArgs struct {
	path, selection, catalogFile, code, relayURL, removeDB string
	sqlOnly                                                bool
}

func configureCmd(args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("configure", flag.ExitOnError)
	var a setupArgs
	fs.StringVar(&a.path, "config", install.UserConfigPath(), "path to the configuration file")
	fs.StringVar(&a.selection, "selection", "", "apply a selection file instead of opening the setup app (unattended)")
	fs.StringVar(&a.catalogFile, "catalog", "", "a signed catalog file to use instead of fetching it from the relay")
	fs.StringVar(&a.code, "code", "", "the bridge's one-time setup code, from Ask Chief's Connectors page (asked for when there is no configuration yet)")
	fs.StringVar(&a.relayURL, "relay", "", "the relay's address (default "+config.DefaultRelayURL+")")
	resumeFile := fs.String("resume", "", "continue in an administrator window where the setup in an ordinary window left off (the setup passes it when it continues as administrator)")
	fs.StringVar(&a.removeDB, "remove", "", "remove this database from the bridge: its grants revoked, the login and user the setup made dropped (unless shared), the settings saved, the service restarted (signs in with ASKCHIEF_ADMIN_USER / ASKCHIEF_ADMIN_PASSWORD, or asks; Windows: empty is your Windows account)")
	fs.BoolVar(&a.sqlOnly, "sql-only", false, "with -remove: change nothing on the SQL Server, print its SQL for a DBA")
	fs.Parse(args) //nolint:errcheck
	var resume *tui.Resume
	if *resumeFile != "" {
		r, err := tui.ReadResume(*resumeFile)
		if err != nil {
			return fmt.Errorf("continuing the setup: %w", err)
		}
		resume = r
		defer giveBack(a.path)
		defer pauseIfOwnWindow()
	}
	return setup(a, resume, log)
}

// homeIdentity is what Home says of the bridge: enrolled, and its name and
// organization's. An ordinary window that can't read the service's
// configuration (locked) has them from the service's public status, when
// it can read that; the configuration itself is never given them, so no
// stand-in for its token can reach Ask Chief.
func homeIdentity(cfg *config.Config, public *status.Public, locked bool) (enrolled bool, name, org string) {
	if public != nil {
		return true, public.Bridge, public.Organization
	}
	return cfg.BridgeToken != "" || locked, cfg.BridgeName, cfg.OrgName
}

// setup opens the setup app (or applies a selection, or removes a
// database) on the configuration at a.path, picking up at resume when
// given.
func setup(a setupArgs, resume *tui.Resume, log *slog.Logger) error {
	if a.path == serviceConfigPath() {
		// The installed service's configuration (an administrator changing
		// it): passwords protected for the service, not this user.
		secret.UseMachineScope()
	}
	p := install.System()
	serviceConfig := a.path == serviceConfigPath() && p.Installed()
	cfg, fresh, err := loadConfig(a.path, a.relayURL)
	locked := false
	var unreadable *config.UnreadableError
	if err != nil && serviceConfig && !p.Elevated() && !errors.As(err, &unreadable) {
		// The service's configuration, not readable from an ordinary window:
		// Home shows the service's state, and each change asks for an
		// administrator.
		cfg, fresh, err, locked = &config.Config{RelayURL: config.DefaultRelayURL, Connections: []config.Connection{}}, false, nil, true
	}
	if err != nil {
		return err
	}
	var public *status.Public
	if locked {
		// What the service tells everyone on the server (no secrets): Home
		// shows it as it would from the service's own files.
		if pub, err := status.ReadPublic(install.PublicStatusPath()); err == nil {
			public, locked = &pub, false
		}
	} else if serviceConfig && p.Elevated() {
		// Compatibility: drop after v0.7.0. An install made by v0.5.0–v0.5.5
		// and updated by itself since has no Apps entry (only `install`
		// writes it, since v0.5.6): written here, by an administrator. The
		// internal test bridge was installed so (v0.5.5).
		if err := install.RegisterUninstall(version); err != nil {
			log.Warn("writing the Apps entry failed", "err", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := &configure.Session{Path: a.path, Cfg: cfg, Log: log}
	if a.catalogFile != "" {
		c, err := catalog.ReadSigned(a.catalogFile)
		if err != nil {
			return err
		}
		s.UseCatalog(c, "file "+a.catalogFile)
	}
	if a.removeDB != "" {
		if locked || public != nil {
			return errors.New("removing a database needs an administrator: run it from an administrator's terminal (Windows) or with sudo (Linux)")
		}
		var restart func() error
		if serviceConfig {
			restart = func() error { return restartService(p) }
		}
		return removeDatabaseCmd(ctx, s, a.removeDB, a.sqlOnly, adminPrompt(), restart, os.Stdout)
	}
	live := &tui.Live{Path: a.path, Cfg: cfg, Session: s, Version: version, Public: public}
	if a.selection != "" {
		// Unattended: enroll with the code first (when given), then apply.
		if strings.TrimSpace(a.code) != "" {
			ectx, cancel := context.WithTimeout(ctx, 30*time.Second)
			e, err := live.Enroll(ectx, a.code)
			cancel()
			if err != nil {
				return err
			}
			fmt.Printf("Enrolled with Ask Chief as %q (%s).\n", e.Name, e.OrgName)
		} else if fresh {
			return errors.New("no configuration yet: give the bridge's setup code (-code) from Ask Chief's Connectors page")
		}
		return configure.RunUnattended(ctx, s, a.selection, os.Stdout)
	}
	if strings.TrimSpace(a.code) != "" {
		// A new code (re)enrolls: this server becomes the bridge it names.
		cfg.BridgeID, cfg.BridgeToken = "", ""
	}
	enrolled, name, org := homeIdentity(cfg, public, locked)
	opts := tui.Options{
		Backend:    live,
		Enrolled:   enrolled,
		Locked:     locked,
		BridgeName: name, OrgName: org,
		Code:    strings.TrimSpace(a.code),
		Windows: runtime.GOOS == "windows",
		Resume:  resume,
	}
	opts.Elevated = p.Elevated()
	opts.Service, opts.Elevation, live.InstallService = serviceChoice(ctx, a.path, opts.Elevated, inContainer(os.Getenv, fileExists))
	if serviceConfig {
		// The installed service's own settings: shown with its state, and
		// it restarts to take new ones (the bridge never runs here too).
		opts.ServiceConfig = true
		opts.ServiceState = func() string {
			switch {
			case !p.Installed():
				return "not installed"
			case p.Running():
				return "running"
			}
			return "stopped"
		}
		opts.RestartService = func() error { return restartService(p) }
		opts.StopService = p.Stop
		opts.StartService = p.Start
	}
	if (opts.Service != "" || serviceConfig) && !opts.Elevated {
		// "Continue as administrator": this setup again, elevated, resuming
		// where this one stands (tui.Resume, in a file).
		opts.CanElevate = true
		live.Relaunch = func(at []string) error {
			return relaunch(a, at, install.StartElevated)
		}
		live.RelaunchDetached = install.OwnWindow()
	}
	opts.ServiceInstalled = p.Installed()
	live.Uninstall = uninstallService
	if opts.Service == "" && !opts.ServiceInstalled {
		opts.Finish = "The bridge starts now and keeps running here."
	}
	app := tui.New(ctx, opts)
	// The alternate screen: every frame replaces the last one whole (a
	// Windows console drew an inline frame twice); what was set up is
	// printed once the app ends, so it stays in the terminal.
	_, err = tea.NewProgram(app, tui.ProgramOptions(tea.WithContext(ctx))...).Run()
	if summary := app.Summary(); summary != "" {
		fmt.Println(summary)
	}
	if errors.Is(err, tea.ErrProgramKilled) || errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}
	if app.Continued() {
		return nil
	}
	// "Just run it in this window" (or no service to install, as in a
	// container): the bridge runs in the foreground from here.
	if runsHere(app.RunHere(), opts.Service, opts.ServiceInstalled, cfg) {
		fmt.Println("The bridge is running. Press Ctrl+C to stop it.")
		return run(ctx, a.path, log)
	}
	return nil
}

// relaunch starts this setup again as an administrator (start: UAC or
// sudo) on the same configuration, catalog and relay, with at (-resume
// FILE). Windows: the administrator window opens on its own and this one
// ends at once; Linux: sudo runs it here, then this ends.
func relaunch(a setupArgs, at []string, start func(args ...string) error) error {
	args := append([]string{"configure", "-config", a.path}, at...)
	if a.catalogFile != "" {
		args = append(args, "-catalog", a.catalogFile)
	}
	if a.relayURL != "" {
		args = append(args, "-relay", a.relayURL)
	}
	err := start(args...)
	if errors.Is(err, install.ErrDeclined) {
		return tui.ErrDeclined
	}
	return err
}

// serviceChoice is what the "Run the bridge" screen offers on this machine:
// the service it installs, what that asks for, and the install itself
// (install.InstallElevated: UAC or sudo; declined, nothing is touched). In a
// container (inContainer), or when configuring the installed service's own
// configuration: nothing.
func serviceChoice(ctx context.Context, path string, elevated, container bool) (string, string, func() error) {
	if path == serviceConfigPath() || container {
		return "", "", nil
	}
	var service, elevation string
	switch runtime.GOOS {
	case "windows":
		service, elevation = "Windows service", "Windows will ask for administrator permission for this step only."
	case "linux":
		service, elevation = "systemd service", "It asks for your password (sudo) for this step only."
	default:
		return "", "", nil
	}
	if elevated {
		// Already an administrator (continued as one): no second prompt.
		return service, "", func() error {
			return install.Install(ctx, install.System(), install.Options{FromSetup: path}, io.Discard)
		}
	}
	return service, elevation, func() error {
		r, err := install.InstallElevated(path)
		if err != nil {
			return err
		}
		if !r.OK {
			return errors.New(r.Error)
		}
		return nil
	}
}

// setupFiles are what an elevated setup may have made in the user's own
// folder, given back to the user (giveBack): the settings, their lock file,
// and the folder. The installed service's are never the user's: none.
func setupFiles(path string) []string {
	if path == serviceConfigPath() {
		return nil
	}
	return []string{path, config.LockPath(path), filepath.Dir(path)}
}

// giveBack returns a setup's files that root wrote (continued with sudo) to
// the user who started it.
func giveBack(path string) {
	uid, gid := os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID")
	if runtime.GOOS != "linux" || uid == "" {
		return
	}
	u, err1 := strconv.Atoi(uid)
	g, err2 := strconv.Atoi(gid)
	if err1 != nil || err2 != nil {
		return
	}
	for _, p := range setupFiles(path) {
		if _, err := os.Stat(p); err == nil {
			os.Chown(p, u, g) //nolint:errcheck
		}
	}
}

// uninstallService is "Remove the bridge"'s first step: the service stopped
// and uninstalled with its files, as an administrator (in this process when
// it already is one, else elevated: UAC or sudo). Its logins are dropped by
// the screen afterwards.
func uninstallService() error {
	p := install.System()
	if p.Elevated() {
		if p.Installed() && p.Running() {
			if err := p.Stop(); err != nil {
				return fmt.Errorf("stopping the service: %w", err)
			}
		}
		return install.Uninstall(p, false, io.Discard)
	}
	code, err := install.Elevate("uninstall")
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("the uninstall didn't finish (exit code %d)", code)
	}
	return nil
}

// loadConfig loads the configuration file, or starts a new one (fresh,
// not saved until the bridge enrolls with its setup code).
func loadConfig(path, relayURL string) (cfg *config.Config, fresh bool, err error) {
	cfg, err = config.Load(path)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		cfg, fresh = &config.Config{RelayURL: config.DefaultRelayURL, Connections: []config.Connection{}}, true
	default:
		return nil, false, err
	}
	if relayURL != "" {
		cfg.RelayURL = relayURL
	}
	return cfg, fresh, nil
}

func run(ctx context.Context, path string, log *slog.Logger) error {
	kind := detectRuntime(winsvc.IsService())
	if err := servedByService(install.System(), path, kind); err != nil {
		return err
	}
	return runAs(ctx, path, log, kind)
}

// runAs runs the bridge, started as kind (update.Runtime*).
func runAs(ctx context.Context, path string, log *slog.Logger, kind string) error {
	if kind != update.RuntimeWindowsService { // the service logs to this file already
		if f, err := winsvc.OpenLog(logFile(path)); err == nil {
			defer f.Close()
			log = slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, f), nil))
		}
	}
	if kind == update.RuntimeWindowsService {
		// After a self-update: the Apps entry shows this version.
		if err := install.RefreshUninstallVersion(version); err != nil {
			log.Info("the Apps entry's version can't be updated", "err", err)
		}
	}
	// A crash loop: report it, and wait longer before each next try.
	runsPath := update.RunsPathFor(path)
	crashes := update.MarkStart(runsPath, time.Now())
	clean := func() { update.MarkClean(runsPath) }
	if kind != update.RuntimeForeground {
		waitBackoff(ctx, log, crashes)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var server *mcp.Server
	updater := &update.Updater{
		Current:    version,
		Runtime:    kind,
		BinaryPath: install.System().BinaryPath(),
		StatePath:  update.StatePathFor(path),
		Key:        update.PublicKey(),
		Log:        log,
		Drain: func() {
			if server != nil {
				server.DrainFor(2 * time.Minute)
			}
		},
		Undrain: func() {
			if server != nil {
				server.Undrain()
			}
		},
		Restart: func(reason string) {
			clean()
			cancel(errRestart{reason})
		},
	}
	// Before anything else: a new version that keeps failing goes back.
	if err := updater.Start(); err != nil {
		clean()
		return err
	}
	err := serve(ctx, path, log, kind, updater, &server, crashes)
	if cause := context.Cause(ctx); errors.As(cause, new(errRestart)) {
		return cause // the service manager starts the bridge again
	}
	if err == nil || errors.Is(err, context.Canceled) {
		clean() // stopped on purpose
	}
	return err
}

func serve(ctx context.Context, path string, log *slog.Logger, kind string, updater *update.Updater, server **mcp.Server, crashes int) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	for _, sk := range cfg.Skipped {
		log.Warn("a database this version can't read is left out; update the bridge", "connection", sk.Name, "database", sk.Database, "why", sk.Why)
	}
	// A password rotation interrupted last time is finished first.
	for i := 0; i < len(cfg.Connections); i++ {
		changed, err := db.Recover(ctx, &cfg.Connections[i])
		if err != nil {
			return fmt.Errorf("connection %q: %w", cfg.Connections[i].Name, err)
		}
		if changed {
			if err := cfg.Save(path); err != nil {
				return err
			}
		}
	}
	var sources []db.Source
	var mssql []*db.MSSQL
	for _, c := range cfg.Connections {
		src, err := db.OpenMSSQL(c)
		if err != nil {
			return fmt.Errorf("connection %q: %w", c.Name, err)
		}
		defer src.Close()
		sources = append(sources, src)
		mssql = append(mssql, src)
	}
	serveDebug(log)
	log.Info("starting", "version", version, "relay", cfg.RelayURL, "connections", len(sources), "runtime", kind)
	creds := &fileCredentials{path: path, cfg: cfg}
	statusPath := status.PathFor(path)
	var publicFailed atomic.Bool
	go maintain(ctx, log, cfg, mssql, creds)
	srv := mcp.NewServer(version, sources)
	srv.OnIdentity = func(name, org string) {
		if err := creds.Named(name, org); err != nil {
			log.Warn("saving the bridge's name from Ask Chief failed", "err", err)
		} else {
			log.Info("the bridge's name in Ask Chief", "name", name, "organization", org)
		}
	}
	*server = srv
	updater.ProbationFor, updater.StableFor = cfg.UpdateProbation(), cfg.UpdateStable()
	go updater.Watch(ctx, cfg.UpdateCheck())
	client := &relay.Client{
		RelayURL:       cfg.RelayURL,
		HeartbeatEvery: cfg.Heartbeat(),
		Version:        version,
		Server:         srv,
		Credentials:    creds,
		Log:            log,
		State: func(connected bool, err error) {
			st := status.State{Connected: connected, Version: version, At: time.Now().UTC()}
			if err != nil {
				st.Error = err.Error()
			}
			if werr := status.Write(statusPath, st); werr != nil {
				log.Warn("writing the status file failed", "err", werr)
			}
			if public := install.PublicStatusPath(); public != "" && kind != update.RuntimeForeground && kind != update.RuntimeDocker {
				// The service: what anyone on the server may read (Home in an
				// ordinary window). Its folder is made at install.
				if werr := status.WritePublic(public, creds.public(st)); werr != nil && !publicFailed.Swap(true) {
					log.Info("the public status can't be written yet", "err", werr)
				}
			}
			updater.Link(connected && err == nil)
		},
		Extra: func() map[string]any {
			return map[string]any{
				"runtime":    kind,
				"platform":   runtime.GOOS + "/" + runtime.GOARCH,
				"timezone":   timezone(time.Now()),
				"update":     updater.Report(),
				"crash_loop": update.CrashLoop(crashes),
			}
		},
	}
	srv.OnDesiredVersion = func(params json.RawMessage) {
		o, err := offerFrom(params)
		if err != nil {
			log.Warn("an unreadable desired version", "err", err)
			return
		}
		go updater.Offer(ctx, o)
	}
	srv.OnRestart = func() {
		if !update.SelfUpdates(kind) {
			log.Info("Ask Chief asked for a restart; ignored: not running as an installed service", "runtime", kind)
			return
		}
		log.Info("Ask Chief asked for a restart")
		go func() {
			srv.DrainFor(time.Minute)
			updater.Restart("asked by Ask Chief")
		}()
	}
	srv.OnDiagnostics = func(params json.RawMessage) {
		var req diagnosticsRequest
		if err := json.Unmarshal(params, &req); err != nil {
			log.Warn("an unreadable diagnostics request", "err", err)
			return
		}
		go func() {
			log.Info("Ask Chief asked for this bridge's logs", "request", req.RequestID)
			header := fmt.Sprintf("askchief-bridge %s · %s · %s/%s · %s · update %v · crashes in the last %s: %d · connections: %d",
				version, kind, runtime.GOOS, runtime.GOARCH, time.Now().UTC().Format(time.RFC3339),
				updater.Report(), update.CrashWindow, crashes, len(sources))
			report, err := diagnosticsReport(req, logFile(path), header, creds.secrets())
			if err == nil {
				err = client.Notify("bridge/diagnostics_report", report)
			}
			if err != nil {
				log.Warn("sending the logs failed", "err", err)
			}
		}()
	}
	return client.Run(ctx)
}

// maintain checks each connection's effective permissions against its
// selection (at start, then daily; the result goes in the heartbeat) and
// rotates the passwords of logins the screen created.
func maintain(ctx context.Context, log *slog.Logger, cfg *config.Config, conns []*db.MSSQL, creds *fileCredentials) {
	tick := time.NewTimer(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		failed := false
		for _, m := range conns {
			r := m.SelfCheck(ctx)
			switch {
			case r.Error != "":
				failed = true
				log.Warn("self-check failed", "connection", m.Name(), "err", r.Error)
			case !r.OK:
				log.Warn("the login's permissions differ from its selection", "connection", m.Name(),
					"missing", len(r.Missing), "extra", len(r.Extra), "roles", r.Roles, "sysadmin", r.Sysadmin, "database_wide", r.DatabaseWide)
			}
			// The connection as the settings have it now (the setup may have
			// changed them since the start; a database it removed is left).
			creds.mu.Lock()
			var conn config.Connection
			found := false
			if k := cfg.Index(m.Name()); k >= 0 {
				conn, found = cfg.Connections[k], true
			}
			creds.mu.Unlock()
			// A rotation left unsettled (its next password kept) is
			// settled first, and no new one starts until it is.
			pending, pw, shared, serr := settleRotation(&conn,
				func(c *config.Connection) (bool, error) { return db.Recover(ctx, c) },
				func(c config.Connection) ([]string, error) {
					creds.mu.Lock()
					defer creds.mu.Unlock()
					return saveRotation(cfg, creds.path, c)
				})
			if found && pending {
				if serr != nil {
					failed = true // tried again in a minute
					log.Warn("a password rotation left unfinished isn't settled yet", "connection", m.Name(), "err", serr)
				} else {
					log.Info("settled a password rotation left unfinished", "connection", m.Name(), "new_password", pw != "")
					if pw != "" {
						m.UsePassword(pw) //nolint:errcheck
						for _, other := range conns {
							if slices.ContainsFunc(shared, func(n string) bool { return strings.EqualFold(n, other.Name()) }) {
								other.UsePassword(pw) //nolint:errcheck
							}
						}
					}
				}
				continue
			}
			if found && db.RotationDue(conn, time.Now()) {
				var shared []string
				err := m.Rotate(ctx, &conn, func() error {
					creds.mu.Lock()
					defer creds.mu.Unlock()
					var err error
					shared, err = saveRotation(cfg, creds.path, conn)
					return err
				})
				if err != nil && !errors.Is(err, context.Canceled) {
					failed = true // settled in a minute: the server may have changed it
					log.Warn("rotating the login's password failed; the current one is kept", "connection", m.Name(), "err", err)
				} else if err == nil {
					log.Info("rotated the login's password", "connection", m.Name(), "sharing_it", len(shared))
					pw, _ := conn.Secret()
					for _, other := range conns {
						if slices.ContainsFunc(shared, func(n string) bool { return strings.EqualFold(n, other.Name()) }) {
							other.UsePassword(pw) //nolint:errcheck
						}
					}
				}
			}
		}
		// Daily; a minute after a check that could not run (the database
		// still starting after a reboot, say).
		if failed {
			tick.Reset(time.Minute)
		} else {
			tick.Reset(24 * time.Hour)
		}
	}
}

// saveRotation saves a step of conn's password rotation (the next password
// before the server's change, the new one after it) to conn and to every
// connection sharing its login, in one save: whichever of them the setup
// removes meanwhile, the others always hold the password the login has. It
// returns the others' names. It starts from the file as it is now; with none
// of them left there, it refuses (before the server's change, so the login
// isn't rotated for nothing).
func saveRotation(cfg *config.Config, path string, conn config.Connection) ([]string, error) {
	var shared []string
	err := cfg.Update(path, func(now *config.Config) error {
		shared = nil
		wrote := false
		for i := range now.Connections {
			c := &now.Connections[i]
			self := strings.EqualFold(c.Name, conn.Name)
			if !self && !conn.SharesLogin(*c) {
				continue
			}
			c.TakeSecrets(conn)
			wrote = true
			if !self {
				shared = append(shared, c.Name)
			}
		}
		if !wrote {
			return errors.New("the database was removed from the bridge meanwhile, and no other database uses its login")
		}
		return nil
	})
	return shared, err
}

// settleRotation settles conn's rotation left unsettled (a next password
// saved: the server's change failed, or its answer was lost) with recover
// (db.Recover: whichever password signs in), and saves the outcome to it
// and the connections sharing its login with save. pending: there was one;
// pw: the password the login has now, when it changed; shared: the others
// given it. An error leaves it pending, to try again.
func settleRotation(conn *config.Connection, recover func(*config.Connection) (bool, error), save func(config.Connection) ([]string, error)) (pending bool, pw string, shared []string, err error) {
	if next, _ := conn.NextSecret(); next == "" {
		return false, "", nil, nil
	}
	before, _ := conn.Secret()
	changed, err := recover(conn)
	if err == nil && !changed {
		err = errors.New("neither the saved password nor the next one signs in yet")
	}
	if err != nil {
		return true, "", nil, err
	}
	if shared, err = save(*conn); err != nil {
		return true, "", nil, err
	}
	if now, _ := conn.Secret(); now != before {
		pw = now
	}
	return true, pw, shared, nil
}

// fileCredentials keeps the bridge's credential in its configuration file.
type fileCredentials struct {
	mu   sync.Mutex
	path string
	cfg  *config.Config
}

// secrets are the credentials the logs must never show: the bridge's own and
// the connections' passwords.
func (f *fileCredentials) secrets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{f.cfg.BridgeToken}
	for i := range f.cfg.Connections {
		if pw, err := f.cfg.Connections[i].Secret(); err == nil {
			out = append(out, pw)
		}
		if next, err := f.cfg.Connections[i].NextSecret(); err == nil {
			out = append(out, next) // a rotation under way
		}
	}
	return out
}

func (f *fileCredentials) Token() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg.BridgeToken
}

// Named keeps the bridge's name and its organization's as Ask Chief has them
// (a rename on the Connectors page), so Home and the public status show
// them; unchanged, nothing is written.
func (f *fileCredentials) Named(name, org string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == f.cfg.BridgeName && (org == "" || org == f.cfg.OrgName) {
		return nil
	}
	f.cfg.BridgeName = name
	if org != "" {
		f.cfg.OrgName = org
	}
	return f.cfg.Save(f.path)
}

// public is what anyone on the server may read, from the settings as they
// are now (under the lock: a rename may be writing them).
func (f *fileCredentials) public(st status.State) status.Public {
	f.mu.Lock()
	defer f.mu.Unlock()
	return publicOf(f.cfg, st)
}

func (f *fileCredentials) Rotated(token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg.BridgeToken = token
	return f.cfg.Save(f.path)
}

// statusCmd prints whether the running bridge is connected to the relay
// (from the status file it keeps beside its configuration) and returns the
// exit code: 0 connected, 1 not.
func statusCmd(args []string) int {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	path := fs.String("config", localConfigPath(), "path to the configuration file")
	fs.Parse(args) //nolint:errcheck
	st, err := status.Read(status.PathFor(*path))
	if err != nil {
		fmt.Println(err)
		return 1
	}
	ok, why := status.Healthy(st, time.Now().UTC())
	fmt.Println(why)
	if ok {
		return 0
	}
	return 1
}
