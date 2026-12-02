package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/diag"
	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/update"
	"github.com/lateralus-ai/askchief-local/internal/winsvc"
)

// How Ask Chief looks after a running bridge: updates (internal/update), a
// restart, its logs for support (internal/diag) and crash loops. All of it
// is asked for by the relay, which only Ask Chief's platform admins drive.

// runtimeKind is how this run was started. Only an installed service runs the
// installed binary and is restarted by its service manager: a bridge started
// any other way (a window, a container, a unit of the customer's own) never
// replaces its binary and ignores a restart.
func runtimeKind(service bool, getenv func(string) string, exists func(string) bool, exe, installed string) string {
	own := installed != "" && sameFile(exe, installed)
	switch {
	case service && own:
		return update.RuntimeWindowsService
	case runtime.GOOS == "linux" && getenv("INVOCATION_ID") != "" && own:
		return update.RuntimeSystemd
	case inContainer(getenv, exists):
		return update.RuntimeDocker
	}
	return update.RuntimeForeground
}

// inContainer reports whether the bridge runs in a container: the image
// says so (ASKCHIEF_BRIDGE_RUNTIME=docker), or Docker's marker file is
// there. A container has no service to install and never updates itself.
func inContainer(getenv func(string) string, exists func(string) bool) bool {
	return getenv("ASKCHIEF_BRIDGE_RUNTIME") == update.RuntimeDocker || exists("/.dockerenv")
}

// fileExists is exists for this machine.
func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func sameFile(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func detectRuntime(service bool) string {
	exe, _ := os.Executable()
	return runtimeKind(service, os.Getenv, fileExists, exe, install.System().BinaryPath())
}

// errRestart ends a run on purpose so the service manager starts the bridge
// again (an update, a rollback, a restart Ask Chief asked for).
type errRestart struct{ reason string }

func (e errRestart) Error() string { return "restarting: " + e.reason }

// timezone is the bridge's local time zone for the heartbeat (the window is
// read in it): its IANA name when the system says, else its UTC offset.
func timezone(now time.Time) string {
	if tz := os.Getenv("TZ"); tz != "" && !strings.HasPrefix(tz, ":") {
		return tz
	}
	if runtime.GOOS != "windows" {
		if target, err := os.Readlink("/etc/localtime"); err == nil {
			if i := strings.Index(target, "zoneinfo/"); i >= 0 {
				return target[i+len("zoneinfo/"):]
			}
		}
	}
	_, offset := now.Zone()
	sign := "+"
	if offset < 0 {
		sign, offset = "-", -offset
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, offset/3600, offset%3600/60)
}

// diagnosticsRequest is `bridge/diagnostics`'s params.
type diagnosticsRequest struct {
	RequestID string `json:"request_id"`
	MaxBytes  int    `json:"max_bytes"`
}

// diagnosticsReport answers a diagnostics request: the log files (the
// rotated one first), redacted, newest DefaultMax bytes at most, gzipped,
// under the gzip size the relay accepts.
func diagnosticsReport(req diagnosticsRequest, logPath, header string, secrets []string) (map[string]any, error) {
	if req.RequestID == "" {
		return nil, errors.New("a diagnostics request without its id")
	}
	max := diag.DefaultMax
	for {
		gz, truncated, _ := diag.Collect([]string{logPath + ".1", logPath}, header, secrets, max)
		if req.MaxBytes <= 0 || len(gz) <= req.MaxBytes || max < 4096 {
			if req.MaxBytes > 0 && len(gz) > req.MaxBytes {
				return nil, errors.New("the logs do not fit the size asked for")
			}
			return map[string]any{
				"request_id":       req.RequestID,
				"content_gzip_b64": base64.StdEncoding.EncodeToString(gz),
				"truncated":        truncated,
			}, nil
		}
		max /= 2
	}
}

// waitBackoff waits out a crash loop's backoff (or until ctx ends).
func waitBackoff(ctx context.Context, log *slog.Logger, crashes int) {
	d := update.CrashBackoff(crashes)
	if d <= 0 {
		return
	}
	log.Warn("the bridge keeps stopping: waiting before starting again", "crashes", crashes, "window", update.CrashWindow, "wait", d)
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// offerFrom reads a `bridge/desired_version`'s params.
func offerFrom(params json.RawMessage) (update.Offer, error) {
	var o update.Offer
	err := json.Unmarshal(params, &o)
	return o, err
}

// logFile is where this run's log goes for diagnostics: beside the
// configuration (the Windows service's own, winsvc.LogPath).
func logFile(configPath string) string { return winsvc.LogPath(configPath) }

// errServiceCopy is why the service's own copy of the program never runs as
// an administrator: its service account may replace it (updates), so running
// it elevated would hand that account the administrator's rights.
const errServiceCopy = "this is the service's own copy of the program, which the service may replace when it updates, so it never runs as an administrator: run the program you downloaded from the releases instead"

// refreshesApp says whether this run refreshes the Apps entry and its
// uninstaller: an administrator's setup, configure or restart of an
// installed bridge (install does it itself; uninstall removes them).
func refreshesApp(cmd string, elevated, installed bool) bool {
	return elevated && installed && slices.Contains([]string{"", "configure", "restart"}, cmd)
}

// serviceCopyElevated reports whether this process is an administrator's run
// of the installed binary.
func serviceCopyElevated(elevated bool, installed string) bool {
	return elevated && isServiceCopy(installed)
}

// isServiceCopy reports whether this process runs the installed binary (the
// service's own copy).
func isServiceCopy(installed string) bool {
	if installed == "" {
		return false
	}
	exe, err := os.Executable()
	return err == nil && sameFile(exe, installed)
}

// adminCommand says whether cmd runs as an administrator (root on Linux):
// the setup and the commands that change the machine, on Windows and Linux,
// never in a container (which has no service and runs as its own user).
func adminCommand(cmd, goos string, container bool) bool {
	if container || (goos != "windows" && goos != "linux") {
		return false
	}
	return slices.Contains([]string{"", "configure", "install", "uninstall", "restart"}, cmd)
}

// asAdministrator runs this program again with args as an administrator
// (elevate: a UAC prompt, its window of its own; sudo in this terminal) and
// returns the exit code to end with. Started in a window of its own (opened
// from Explorer or the Apps entry), it hands over and ends, so that window
// closes and only the administrator's stays; in a terminal it waits and ends
// with the administrator run's exit code.
func asAdministrator(args []string, ownWindow bool, elevate func(wait bool, args ...string) (int, error), out io.Writer) int {
	if runtime.GOOS == "windows" && !ownWindow {
		fmt.Fprintln(out, "This needs an administrator: it continues in the administrator window.")
	}
	code, err := elevate(!ownWindow, args...)
	switch {
	case errors.Is(err, install.ErrDeclined):
		fmt.Fprintln(out, "Nothing was changed: the administrator prompt was declined.")
		return 1
	case err != nil:
		fmt.Fprintln(out, "error:", err)
		return 1
	}
	return code
}
