// Package install puts the bridge on this machine as a service, and takes it
// off again. The binary installs itself (no installer scripts).
//
// The setup (configure) runs as the user, without administrator rights, and
// keeps its configuration in the user's profile (UserConfigPath: on Windows
// %LOCALAPPDATA%\AskChief\Bridge with passwords protected by DPAPI for that
// user; on Linux ~/.config/askchief-bridge, 0600). Only installing the
// service needs an administrator: `askchief-bridge install --from-setup
// PATH`, which the setup launches elevated (Elevate: a UAC prompt on
// Windows, sudo on Linux). It moves the configuration to the protected
// folder (ConfigPath), protects its passwords for the service, deletes the
// user's copy, registers and starts the service and waits for it to connect.
//
// On Windows the service is askchief-bridge running as the virtual account
// NT SERVICE\askchief-bridge; on Linux a systemd system service running as
// the user askchief-bridge. The steps are the same on both (Install,
// Uninstall); a Platform does each one the system's way, and tests drive the
// steps with a fake Platform.
package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/status"
)

// ErrDeclined is returned by Elevate when the user declined the
// administrator prompt.
var ErrDeclined = errors.New("the administrator prompt was declined")

// Platform is one system's way of doing each step.
type Platform interface {
	// Name is the system, for messages ("Windows", "Linux").
	Name() string
	// Elevated reports whether this process may install (administrator or
	// root).
	Elevated() bool
	// BinaryPath is where the installed binary lives; ConfigPath where the
	// service's configuration lives.
	BinaryPath() string
	ConfigPath() string
	// Installed reports whether the service is registered; Running whether
	// it runs.
	Installed() bool
	Running() bool
	// PlaceBinary copies the running binary to BinaryPath (when it is not
	// already the one there) and reports whether it changed.
	PlaceBinary() (bool, error)
	// PrepareAccount creates the service's account where the system needs
	// one made (Linux); Windows' virtual account comes with the service.
	PrepareAccount() error
	// RegisterService registers (or updates) the service for BinaryPath and
	// ConfigPath, not started.
	RegisterService(restart time.Duration) error
	// SecureData creates ConfigPath's folder and gives it, and what is in it,
	// to the service's account and administrators alone.
	SecureData() error
	// ProtectForService re-protects the configuration's passwords for the
	// service (Windows: DPAPI machine scope, readable by the service).
	ProtectForService(c *config.Config) error
	Start() error
	Stop() error
	// RemoveService unregisters the service.
	RemoveService() error
	// RemoveFiles deletes the binary and, unless keepConfig, the service's
	// configuration; RemoveAccount the service's account (Linux).
	RemoveFiles(keepConfig bool) error
	RemoveAccount() error
	// RegisterApp lists the installed bridge among the system's apps, to be
	// uninstalled from there (Windows' Apps: the entry and the
	// administrators-only copy of the program it runs, refreshed to this
	// version); nothing on Linux.
	RegisterApp(version string) error
}

// Options are what `askchief-bridge install` was given.
type Options struct {
	// FromSetup is the setup's configuration (in the user's profile) to move
	// in. Empty: keep the installed configuration (a repair or an update).
	FromSetup string
	// Wait is how long to wait for the service to report connected.
	Wait time.Duration
	// Poll is how often to look (tests make it short).
	Poll time.Duration
	// Version is this program's, for the Apps entry.
	Version string
}

// Result is what Install reports back to the setup that launched it, in
// ResultPath(FromSetup) as well as by its exit code.
type Result struct {
	OK      bool      `json:"ok"`
	Error   string    `json:"error,omitempty"`
	Message string    `json:"message,omitempty"`
	At      time.Time `json:"at"`
}

// ResultPath is where Install leaves its Result for a setup at setupPath.
func ResultPath(setupPath string) string {
	return filepath.Join(filepath.Dir(setupPath), "install-result.json")
}

// ReadResult reads the Result an elevated Install left for setupPath.
func ReadResult(setupPath string) (*Result, error) {
	b, err := os.ReadFile(ResultPath(setupPath))
	if err != nil {
		return nil, err
	}
	var r Result
	return &r, json.Unmarshal(b, &r)
}

// InstallElevated is the setup's "Install as a service": it runs `install
// --from-setup setupPath` as an administrator (Elevate: a UAC prompt, or
// sudo in this terminal) and returns its Result. ErrDeclined when the prompt
// was declined (or sudo refused) and nothing ran: the setup's configuration
// is untouched, so the bridge can run in the foreground or be installed
// later.
func InstallElevated(setupPath string) (*Result, error) {
	os.Remove(ResultPath(setupPath)) //nolint:errcheck // a previous attempt's
	code, err := Elevate("install", "--from-setup", setupPath)
	if err != nil {
		return nil, err
	}
	r, rerr := ReadResult(setupPath)
	if rerr != nil {
		if code == 0 {
			return nil, fmt.Errorf("the installer left no result: %w", rerr)
		}
		return nil, ErrDeclined
	}
	return r, nil
}

// Install installs, repairs or updates the bridge as a service: the binary,
// the service's account and registration, its protected folder, the
// configuration moved in from the setup (FromSetup), then starts the service
// and waits for it to connect. Without FromSetup it keeps the installed
// configuration.
func Install(ctx context.Context, p Platform, o Options, out io.Writer) (err error) {
	if o.FromSetup != "" {
		defer func() { writeResult(o.FromSetup, err) }()
	}
	if !p.Elevated() {
		return fmt.Errorf("installing the service needs an administrator (%s)", p.Name())
	}
	var setup *config.Config
	if o.FromSetup != "" {
		if setup, err = config.Load(o.FromSetup); err != nil {
			return fmt.Errorf("reading the setup's configuration: %w", err)
		}
	} else if _, err := os.Stat(p.ConfigPath()); err != nil {
		return errors.New("nothing to install yet: run the setup first (askchief-bridge)")
	}
	if p.Installed() && p.Running() {
		// The binary may be replaced: stop the service first.
		if err := p.Stop(); err != nil {
			return fmt.Errorf("stopping the service: %w", err)
		}
	}
	changed, err := p.PlaceBinary()
	if err != nil {
		return fmt.Errorf("installing the program: %w", err)
	}
	if changed {
		fmt.Fprintf(out, "Installed %s\n", p.BinaryPath())
	}
	if err := p.PrepareAccount(); err != nil {
		return fmt.Errorf("creating the service's account: %w", err)
	}
	// The service manager's wait before a restart: the configuration's
	// (the setup's, or the installed one being repaired).
	timings := setup
	if timings == nil {
		timings, _ = config.Load(p.ConfigPath())
	}
	if err := p.RegisterService(timings.ServiceRestart()); err != nil {
		return fmt.Errorf("registering the service: %w", err)
	}
	if err := p.SecureData(); err != nil {
		return fmt.Errorf("securing %s: %w", filepath.Dir(p.ConfigPath()), err)
	}
	if setup != nil {
		if err := p.ProtectForService(setup); err != nil {
			return fmt.Errorf("protecting the passwords for the service: %w", err)
		}
		if err := setup.Save(p.ConfigPath()); err != nil {
			return fmt.Errorf("writing %s: %w", p.ConfigPath(), err)
		}
		if err := p.SecureData(); err != nil {
			return fmt.Errorf("securing %s: %w", p.ConfigPath(), err)
		}
		// The user's copy (with its credentials) goes.
		if err := os.Remove(o.FromSetup); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing the setup's copy %s: %w", o.FromSetup, err)
		}
		os.Remove(status.PathFor(o.FromSetup))  //nolint:errcheck // a foreground run's status, if any
		os.Remove(config.LockPath(o.FromSetup)) //nolint:errcheck
		fmt.Fprintf(out, "Moved the configuration to %s\n", p.ConfigPath())
	}
	// Before starting it: a service that then fails to connect can still be
	// uninstalled from Apps.
	if err := p.RegisterApp(o.Version); err != nil {
		fmt.Fprintf(out, "The Apps entry couldn't be written: %v\n", err)
	}
	if err := p.Start(); err != nil {
		return fmt.Errorf("starting the service: %w", err)
	}
	fmt.Fprintln(out, "Waiting for the bridge to connect to Ask Chief…")
	if err := waitConnected(ctx, status.PathFor(p.ConfigPath()), o); err != nil {
		return fmt.Errorf("the service started but did not report connected: %w", err)
	}
	fmt.Fprintln(out, "Installed and running.")
	return nil
}

func waitConnected(ctx context.Context, statusPath string, o Options) error {
	wait, poll := o.Wait, o.Poll
	if wait == 0 {
		wait = 90 * time.Second
	}
	if poll == 0 {
		poll = time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	last := errors.New("no status yet")
	for {
		if st, err := status.Read(statusPath); err == nil {
			if ok, why := status.Healthy(st, time.Now().UTC()); ok {
				return nil
			} else {
				last = errors.New(why)
			}
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(poll):
		}
	}
}

func writeResult(setupPath string, err error) {
	r := Result{OK: err == nil, At: time.Now().UTC()}
	if err != nil {
		r.Error = err.Error()
	} else {
		r.Message = "Installed and running"
	}
	b, _ := json.Marshal(r)
	os.WriteFile(ResultPath(setupPath), b, 0o600) //nolint:errcheck // the exit code says it too
}

// Uninstall stops and removes the service, then its files (the
// configuration too unless keepConfig) and its account. Dropping the
// database logins is the caller's, before this (it needs the
// configuration).
func Uninstall(p Platform, keepConfig bool, out io.Writer) error {
	if !p.Elevated() {
		return fmt.Errorf("uninstalling needs an administrator (%s)", p.Name())
	}
	if p.Installed() {
		if p.Running() {
			if err := p.Stop(); err != nil {
				return fmt.Errorf("stopping the service: %w", err)
			}
		}
		if err := p.RemoveService(); err != nil {
			return fmt.Errorf("removing the service: %w", err)
		}
		fmt.Fprintln(out, "Removed the service.")
	}
	if err := p.RemoveFiles(keepConfig); err != nil {
		return err
	}
	if err := p.RemoveAccount(); err != nil {
		return fmt.Errorf("removing the service's account: %w", err)
	}
	if keepConfig {
		fmt.Fprintf(out, "Removed the program; kept the configuration in %s.\n", p.ConfigPath())
	} else {
		fmt.Fprintln(out, "Removed the program and its configuration.")
	}
	return nil
}
