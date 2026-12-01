//go:build linux

package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

const (
	linuxUser = "askchief-bridge"
	// The binary lives where the service's own user can replace it (updates);
	// /usr/local/bin/askchief-bridge points at it for the command line.
	linuxState  = "/var/lib/askchief-bridge"
	linuxBinary = linuxState + "/bin/askchief-bridge"
	linuxLink   = "/usr/local/bin/askchief-bridge"
	linuxConfig = "/etc/askchief-bridge/config.json"
	linuxUnit   = "/etc/systemd/system/askchief-bridge.service"
)

// UserConfigPath is the setup's configuration, in the user's profile.
func UserConfigPath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(base, "askchief-bridge", "config.json")
}

// System is this machine's platform.
func System() Platform { return linuxPlatform{run: runCmd} }

type linuxPlatform struct {
	run func(name string, args ...string) error
}

func runCmd(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (linuxPlatform) Name() string       { return "Linux" }
func (linuxPlatform) Elevated() bool     { return os.Geteuid() == 0 }
func (linuxPlatform) BinaryPath() string { return linuxBinary }
func (linuxPlatform) ConfigPath() string { return linuxConfig }

func (linuxPlatform) Installed() bool { _, err := os.Stat(linuxUnit); return err == nil }

func (l linuxPlatform) Running() bool {
	return l.run("systemctl", "is-active", "--quiet", "askchief-bridge") == nil
}

func (linuxPlatform) PlaceBinary() (bool, error) {
	changed, err := placeBinary(linuxBinary)
	if err != nil {
		return false, err
	}
	// The command line's name for it: a link (replacing a binary an older
	// version installed there).
	if target, err := os.Readlink(linuxLink); err != nil || target != linuxBinary {
		os.Remove(linuxLink) //nolint:errcheck
		if err := os.Symlink(linuxBinary, linuxLink); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

// PrepareAccount creates the system user the service runs as: no home, no
// login shell.
func (l linuxPlatform) PrepareAccount() error {
	if _, err := user.Lookup(linuxUser); err == nil {
		return nil
	}
	shell := "/usr/sbin/nologin"
	if _, err := os.Stat(shell); err != nil {
		shell = "/sbin/nologin"
	}
	return l.run("useradd", "--system", "--no-create-home", "--home-dir", "/nonexistent", "--shell", shell, linuxUser)
}

// Unit is the systemd unit: the bridge in the foreground as its own user,
// restarted on failure, with the system read-only but for its folder.
const Unit = `[Unit]
Description=Ask Chief bridge (https://github.com/lateralus-ai/askchief-local)
Wants=network-online.target
After=network-online.target

[Service]
User=askchief-bridge
Group=askchief-bridge
ExecStart=/var/lib/askchief-bridge/bin/askchief-bridge run -config /etc/askchief-bridge/config.json
Restart=always
RestartSec=10
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/etc/askchief-bridge /var/lib/askchief-bridge

[Install]
WantedBy=multi-user.target
`

func (l linuxPlatform) RegisterService() error {
	if err := os.WriteFile(linuxUnit, []byte(Unit), 0o644); err != nil {
		return err
	}
	if err := l.run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	return l.run("systemctl", "enable", "askchief-bridge")
}

// SecureData gives /etc/askchief-bridge (0700) and what is in it to the
// service's user.
func (linuxPlatform) SecureData() error {
	dir := filepath.Dir(linuxConfig)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	u, err := user.Lookup(linuxUser)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	// Its binary's folder: the service's user replaces the binary on updates.
	if err := filepath.Walk(linuxState, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	}); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			if err := os.Chmod(p, 0o600); err != nil {
				return err
			}
		}
		return os.Lchown(p, uid, gid)
	})
}

// ProtectForService has nothing to do: on Linux the folder's access is the
// protection.
func (linuxPlatform) ProtectForService(*config.Config) error { return nil }

func (l linuxPlatform) Start() error { return l.run("systemctl", "restart", "askchief-bridge") }
func (l linuxPlatform) Stop() error  { return l.run("systemctl", "stop", "askchief-bridge") }

func (l linuxPlatform) RemoveService() error {
	l.run("systemctl", "disable", "askchief-bridge") //nolint:errcheck // removed anyway
	if err := os.Remove(linuxUnit); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return l.run("systemctl", "daemon-reload")
}

func (linuxPlatform) RemoveFiles(keepConfig bool) error {
	if target, err := os.Readlink(linuxLink); err == nil && target == linuxBinary {
		os.Remove(linuxLink) //nolint:errcheck
	}
	if err := os.RemoveAll(linuxState); err != nil {
		return err
	}
	if !keepConfig {
		return os.RemoveAll(filepath.Dir(linuxConfig))
	}
	return nil
}

func (l linuxPlatform) RemoveAccount() error {
	if _, err := user.Lookup(linuxUser); err != nil {
		return nil
	}
	return l.run("userdel", linuxUser)
}

// Elevate runs `sudo <this program> <args>` in this terminal and waits for
// it, returning its exit code. (sudo's own refusal is an exit code too;
// InstallElevated tells it apart by the result file.)
func Elevate(args ...string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	cmd := exec.Command("sudo", append([]string{exe}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}

// StartElevated on Linux is Elevate: sudo runs in this same terminal, so
// "started" is "ran" (it returns when that run ends).
func StartElevated(args ...string) error {
	_, err := Elevate(args...)
	return err
}

// OwnWindow is false on Linux: sudo runs in the same terminal.
func OwnWindow() bool { return false }
