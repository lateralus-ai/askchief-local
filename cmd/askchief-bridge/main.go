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
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/mcp"
	"github.com/lateralus-ai/askchief-local/internal/relay"
	"github.com/lateralus-ai/askchief-local/internal/secret"
	"github.com/lateralus-ai/askchief-local/internal/status"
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
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cmd, args := "", []string(nil)
	if len(os.Args) > 1 {
		cmd, args = os.Args[1], os.Args[2:]
	}
	if strings.HasPrefix(cmd, "-") {
		// Flags alone: run (as v0.1's containers do: --config FILE).
		cmd, args = "run", os.Args[1:]
	}
	var err error
	switch cmd {
	case "":
		err = setupCmd(log)
	case "run":
		err = runCmd(args, log)
	case "configure":
		err = configureCmd(args, log)
	case "install":
		err = installCmd(args)
	case "uninstall":
		err = uninstallCmd(args)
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
                                  also drops the SQL Server login the setup created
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
		fmt.Println("The bridge is installed as a service. To change what Ask Chief may read, run as an administrator:")
		fmt.Println("  askchief-bridge configure -config " + p.ConfigPath())
		fmt.Println("then restart the service; to update the program, run: askchief-bridge install")
		return nil
	}
	path := install.UserConfigPath()
	if err := configureCmd([]string{"-config", path}, log); err != nil {
		return err
	}
	fmt.Print("Install it as a service (starts with the server; asks for an administrator)? [Y/n] ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(answer)); a == "n" || a == "no" {
		fmt.Println("Not installed. Run it in a window with: askchief-bridge run   (or install later: askchief-bridge install --from-setup " + path + ")")
		return nil
	}
	r, err := install.InstallElevated(path)
	if errors.Is(err, install.ErrDeclined) {
		fmt.Println("Not installed (the administrator prompt was declined). Run it in this window with: askchief-bridge run")
		return nil
	}
	if err != nil {
		return err
	}
	if !r.OK {
		return errors.New(r.Error)
	}
	fmt.Println("✓ Installed and running.")
	return nil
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
	pauseIfOwnWindow()
	return err
}

// uninstallCmd removes the service, its files and its account; with
// --database first the SQL Server logins the setup created.
func uninstallCmd(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	keep := fs.Bool("keep-config", false, "keep the configuration")
	dropDB := fs.Bool("database", false, "also drop the SQL Server login and user the setup created")
	fs.Parse(args) //nolint:errcheck
	p := install.System()
	if !p.Elevated() {
		return errors.New("uninstalling needs an administrator: run it from an administrator's terminal (Windows) or with sudo (Linux)")
	}
	if *dropDB {
		// The service first, so its login is no longer in use.
		if p.Installed() && p.Running() {
			if err := p.Stop(); err != nil {
				return fmt.Errorf("stopping the service: %w", err)
			}
		}
		if err := dropLogins(p.ConfigPath()); err != nil {
			return err
		}
	}
	return install.Uninstall(p, *keep, os.Stdout)
}

// dropLogins drops, for each connection, the login the setup created (or
// the Windows service account's login), signing in as an administrator: with
// Windows authentication as this user, else with the login named by
// ASKCHIEF_ADMIN_USER / ASKCHIEF_ADMIN_PASSWORD (asked for when not set).
func dropLogins(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return fmt.Errorf("reading the configuration (to find its logins): %w", err)
	}
	ctx := context.Background()
	in := bufio.NewReader(os.Stdin)
	for _, c := range cfg.Connections {
		if c.Auth != "windows" && !c.CreatedLogin {
			fmt.Printf("%s: the login %s was not created by the setup; left alone.\n", c.Name, c.User)
			continue
		}
		admin := c
		user, pw := "", ""
		if os.Getenv("ASKCHIEF_ADMIN_USER") != "" || c.Auth != "windows" {
			admin.Auth = "sql"
			user, pw = os.Getenv("ASKCHIEF_ADMIN_USER"), os.Getenv("ASKCHIEF_ADMIN_PASSWORD")
			if user == "" {
				fmt.Printf("%s: SQL Server administrator login: ", c.Name)
				line, _ := in.ReadString('\n')
				user = strings.TrimSpace(line)
				fmt.Print("Password (shown as you type; or set ASKCHIEF_ADMIN_PASSWORD): ")
				line, _ = in.ReadString('\n')
				pw = strings.TrimRight(line, "\r\n")
			}
		} else {
			admin.Auth = "windows"
		}
		a, err := db.OpenAdmin(ctx, admin, user, pw)
		if err != nil {
			return fmt.Errorf("%s: signing in as an administrator: %w", c.Name, err)
		}
		done, err := a.DropLogin(ctx, c.User)
		a.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
		fmt.Printf("%s: dropped %s\n", c.Name, strings.Join(done, ", "))
	}
	return nil
}

// pauseIfOwnWindow keeps an elevated window open until Enter, so its output
// can be read (Windows' UAC relaunch opens a window of its own).
func pauseIfOwnWindow() {
	if install.OwnWindow() {
		fmt.Print("\nPress Enter to close this window.")
		bufio.NewReader(os.Stdin).ReadString('\n') //nolint:errcheck
	}
}

func configureCmd(args []string, log *slog.Logger) error {
	fs := flag.NewFlagSet("configure", flag.ExitOnError)
	path := fs.String("config", install.UserConfigPath(), "path to the configuration file")
	selection := fs.String("selection", "", "apply a selection file instead of opening the screen")
	catalogFile := fs.String("catalog", "", "a signed catalog file to use instead of fetching it from the relay")
	port := fs.Int("port", 0, "local port for the screen (default: a random free port)")
	noBrowser := fs.Bool("no-browser", false, "don't open a browser; print the address")
	listen := fs.String("listen", "127.0.0.1", "address to listen on; anything but 127.0.0.1 needs -in-container")
	inContainer := fs.Bool("in-container", false, "running in a container whose port is published on the host's 127.0.0.1 only (lets -listen 0.0.0.0)")
	code := fs.String("code", "", "the bridge's one-time setup code, from Ask Chief's Connectors page (asked for when there is no configuration yet)")
	relayURL := fs.String("relay", "", "the relay's address (default "+config.DefaultRelayURL+")")
	fs.Parse(args) //nolint:errcheck
	if *listen != "127.0.0.1" && *listen != "localhost" {
		if !*inContainer {
			return errors.New("-listen other than 127.0.0.1 is only allowed with -in-container, where the container's port is published on the host's 127.0.0.1 alone")
		}
		if *port == 0 {
			return errors.New("-listen in a container needs a fixed -port (the one published on the host)")
		}
	}
	if *path == serviceConfigPath() {
		// The installed service's configuration (an administrator changing
		// it): passwords protected for the service, not this user.
		secret.UseMachineScope()
	}
	cfg, err := setupConfig(*path, *code, *relayURL, os.Stdin, os.Stdout)
	if err != nil {
		return err
	}
	// On a fresh install the file holds only the one-time enrollment token:
	// enroll now (as the service would on its first connection) so the
	// screen can fetch the signed detection catalog with the bridge token.
	if cfg.BridgeToken == "" && cfg.EnrollmentToken != "" && *catalogFile == "" {
		ectx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		id, token, err := relay.Enroll(ectx, cfg.RelayURL, version, cfg.EnrollmentToken)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, "Could not enroll with Ask Chief yet (", err, "); the screen uses its built-in catalog.")
		} else {
			cfg.BridgeID, cfg.BridgeToken, cfg.EnrollmentToken = id, token, ""
			if err := cfg.Save(*path); err != nil {
				return fmt.Errorf("saving the bridge token: %w", err)
			}
			fmt.Println("Enrolled with Ask Chief.")
		}
	}
	s := &configure.Session{Path: *path, Cfg: cfg, Log: log}
	if *catalogFile != "" {
		c, err := catalog.ReadSigned(*catalogFile)
		if err != nil {
			return err
		}
		s.UseCatalog(c, "file "+*catalogFile)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *selection != "" {
		return configure.RunUnattended(ctx, s, *selection, os.Stdout)
	}
	srv := &configure.Server{
		Session: s, Port: *port, OpenBrowser: !*noBrowser && !*inContainer, Listen: *listen,
		Ready: func(url string) {
			fmt.Println("The configuration screen is open at:")
			fmt.Println("  " + url)
			fmt.Println("(only from this machine; press Ctrl+C or click Done to finish)")
		},
	}
	return srv.Run(ctx)
}

// setupConfig loads the configuration, or creates it from the bridge's
// one-time setup code (from Ask Chief's Connectors page; asked for on the
// console when not given). A new code given for an existing configuration
// replaces its credential: the bridge enrolls again as the bridge that code
// belongs to.
func setupConfig(path, code, relayURL string, in io.Reader, out io.Writer) (*config.Config, error) {
	code = strings.TrimSpace(code)
	cfg, err := config.Load(path)
	switch {
	case err == nil:
		if code != "" {
			cfg.EnrollmentToken, cfg.BridgeID, cfg.BridgeToken = code, "", ""
		}
		if relayURL != "" {
			cfg.RelayURL = relayURL
		}
		if code == "" && relayURL == "" {
			return cfg, nil
		}
	case errors.Is(err, os.ErrNotExist):
		if code == "" {
			fmt.Fprint(out, "Setup code (shown once when the bridge was created on Ask Chief's Connectors page): ")
			line, _ := bufio.NewReader(in).ReadString('\n')
			code = strings.TrimSpace(line)
		}
		if code == "" {
			return nil, errors.New("no configuration yet: give the bridge's setup code (-code) from Ask Chief's Connectors page")
		}
		if relayURL == "" {
			relayURL = config.DefaultRelayURL
		}
		cfg = &config.Config{RelayURL: relayURL, EnrollmentToken: code, Connections: []config.Connection{}}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.Save(path); err != nil {
		return nil, err
	}
	return cfg, nil
}

func run(ctx context.Context, path string, log *slog.Logger) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	// A password rotation interrupted last time is finished first.
	for i := range cfg.Connections {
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
	log.Info("starting", "version", version, "relay", cfg.RelayURL, "connections", len(sources))
	creds := &fileCredentials{path: path, cfg: cfg}
	statusPath := status.PathFor(path)
	go maintain(ctx, log, cfg, mssql, creds)
	client := &relay.Client{
		RelayURL:    cfg.RelayURL,
		Version:     version,
		Server:      mcp.NewServer(version, sources),
		Credentials: creds,
		Log:         log,
		State: func(connected bool, err error) {
			st := status.State{Connected: connected, Version: version, At: time.Now().UTC()}
			if err != nil {
				st.Error = err.Error()
			}
			if werr := status.Write(statusPath, st); werr != nil {
				log.Warn("writing the status file failed", "err", werr)
			}
		},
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
		for i, m := range conns {
			r := m.SelfCheck(ctx)
			switch {
			case r.Error != "":
				failed = true
				log.Warn("self-check failed", "connection", m.Name(), "err", r.Error)
			case !r.OK:
				log.Warn("the login's permissions differ from its selection", "connection", m.Name(),
					"missing", len(r.Missing), "extra", len(r.Extra), "roles", r.Roles, "sysadmin", r.Sysadmin, "database_wide", r.DatabaseWide)
			}
			creds.mu.Lock()
			c := &cfg.Connections[i]
			due := db.RotationDue(*c, time.Now())
			creds.mu.Unlock()
			if due {
				err := m.Rotate(ctx, c, func() error {
					creds.mu.Lock()
					defer creds.mu.Unlock()
					return cfg.Save(creds.path)
				})
				if err != nil && !errors.Is(err, context.Canceled) {
					log.Warn("rotating the login's password failed; the current one is kept", "connection", m.Name(), "err", err)
				} else if err == nil {
					log.Info("rotated the login's password", "connection", m.Name())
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

// fileCredentials keeps the bridge's credential in its configuration file.
type fileCredentials struct {
	mu   sync.Mutex
	path string
	cfg  *config.Config
}

func (f *fileCredentials) Current() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg.EnrollmentToken, f.cfg.BridgeToken
}

func (f *fileCredentials) Enrolled(id, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg.BridgeID, f.cfg.BridgeToken, f.cfg.EnrollmentToken = id, token, ""
	return f.cfg.Save(f.path)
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
