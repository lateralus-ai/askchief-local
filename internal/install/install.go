// Package install puts the bridge on this machine as a service, and takes it
// off again. The binary installs itself (no installer scripts).
//
// Everything here runs as an administrator (root on Linux): the program
// starts itself again as one (cmd: UAC, or sudo) before the setup or any
// command that changes the machine. The setup keeps its settings where the
// service reads them (ConfigPath), in a folder only administrators and the
// service's account may open (PrepareConfig, SecureData); installing then
// places the binary, registers and starts the service and waits for it to
// connect.
//
// On Windows the service is askchief-bridge running as the virtual account
// NT SERVICE\askchief-bridge; on Linux a systemd system service running as
// the user askchief-bridge. The steps are the same on both (Install,
// Uninstall); a Platform does each one the system's way, and tests drive the
// steps with a fake Platform.
package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/status"
)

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
	// PrepareConfig creates ConfigPath's folder, before the setup first
	// writes its settings there, for administrators (and the service's
	// account, once it exists) alone.
	PrepareConfig() error
	// SecureData creates ConfigPath's folder and gives it, and what is in it,
	// to the service's account and administrators alone.
	SecureData() error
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

// Options are what Install takes.
type Options struct {
	// Wait is how long to wait for the service to report connected.
	Wait time.Duration
	// Poll is how often to look (tests make it short).
	Poll time.Duration
	// Version is this program's, for the Apps entry.
	Version string
}

// Install installs, repairs or updates the bridge as a service on the
// setup's configuration (ConfigPath): the binary, the service's account and
// registration, its protected folder, its Apps entry, then starts the
// service and waits for it to connect.
func Install(ctx context.Context, p Platform, o Options, out io.Writer) error {
	if !p.Elevated() {
		return fmt.Errorf("installing the service needs an administrator (%s)", p.Name())
	}
	if _, err := os.Stat(p.ConfigPath()); err != nil {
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
	// The service manager's wait before a restart: the configuration's.
	timings, _ := config.Load(p.ConfigPath())
	if err := p.RegisterService(timings.ServiceRestart()); err != nil {
		return fmt.Errorf("registering the service: %w", err)
	}
	if err := p.SecureData(); err != nil {
		return fmt.Errorf("securing %s: %w", filepath.Dir(p.ConfigPath()), err)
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

// ErrNoSudo: a command that needs root, run by another user where sudo
// isn't installed.
var ErrNoSudo = errors.New("this needs root, and sudo isn't installed here: run it as root")

// sudoArgs are sudo's arguments to run exe with args as root, keeping the
// ASKCHIEF_* variables of env (the administrator's sign-in for an uninstall,
// a selection's passwords, ...): only those set, so that sudo is asked to
// keep nothing when there are none.
func sudoArgs(exe string, args, env []string) []string {
	var keep []string
	for _, kv := range env {
		if name, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(name, "ASKCHIEF_") {
			keep = append(keep, name)
		}
	}
	out := []string{}
	if len(keep) > 0 {
		out = append(out, "--preserve-env="+strings.Join(keep, ","))
	}
	return append(append(out, "--", exe), args...)
}

// ErrDeclined is returned by Elevate when the administrator prompt was
// declined.
var ErrDeclined = errors.New("the administrator prompt was declined")
