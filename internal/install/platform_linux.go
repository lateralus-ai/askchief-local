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
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

const (
	linuxUser = "askchief-bridge"
	// The binary lives where the service's own user can replace it
	// (updates). That copy is never run as root (see cmd's refusal): the
	// administrator's commands are the downloaded release's.
	linuxState  = "/var/lib/askchief-bridge"
	linuxBinary = linuxState + "/bin/askchief-bridge"
	// Where versions without automatic updates put the program.
	linuxLegacy = "/usr/local/bin/askchief-bridge"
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
	// The folders are root's while the binary is written (the service's
	// user, which owns them otherwise, cannot swap one for a link meanwhile);
	// SecureData gives them back.
	if err := rootDir(linuxState); err != nil {
		return false, err
	}
	if err := rootDir(filepath.Dir(linuxBinary)); err != nil {
		return false, err
	}
	changed, err := placeBinary(linuxBinary)
	if err == nil {
		os.Remove(linuxLegacy) //nolint:errcheck // an older install's
	}
	return changed, err
}

// rootDir makes d a real folder owned by root, replacing a link or file.
// Its parent must be root's (then nothing else can change d meanwhile).
func rootDir(d string) error {
	if fi, err := os.Lstat(d); err == nil && !fi.IsDir() {
		if err := os.Remove(d); err != nil {
			return err
		}
	}
	if err := os.Mkdir(d, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fi, err := os.Lstat(d)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", d)
	}
	if err := os.Lchown(d, 0, 0); err != nil {
		return err
	}
	return os.Chmod(d, 0o755)
}

// giveTo hands p to the service's user, refusing a link (never followed).
func giveTo(p string, uid, gid int, dir bool) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() != dir {
		return fmt.Errorf("%s is not what was installed there", p)
	}
	return os.Lchown(p, uid, gid)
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
const unitTemplate = `[Unit]
Description=Ask Chief bridge (https://github.com/lateralus-ai/askchief-local)
Wants=network-online.target
After=network-online.target

[Service]
User=askchief-bridge
Group=askchief-bridge
ExecStart=/var/lib/askchief-bridge/bin/askchief-bridge run -config /etc/askchief-bridge/config.json
Restart=always
RestartSec=%d
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/etc/askchief-bridge /var/lib/askchief-bridge

[Install]
WantedBy=multi-user.target
`

// Unit is the unit for a restart wait (0: 10 seconds).
func Unit(restart time.Duration) string {
	sec := int(restart / time.Second)
	if sec <= 0 {
		sec = 10
	}
	return fmt.Sprintf(unitTemplate, sec)
}

func (l linuxPlatform) RegisterService(restart time.Duration) error {
	if err := os.WriteFile(linuxUnit, []byte(Unit(restart)), 0o644); err != nil {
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
	// Its binary and folders (root's while it was placed), innermost
	// first: the service's user replaces the binary on updates.
	for _, p := range []struct {
		path string
		dir  bool
	}{{linuxBinary, false}, {filepath.Dir(linuxBinary), true}, {linuxState, true}} {
		if err := giveTo(p.path, uid, gid, p.dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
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
	if target, err := os.Readlink(linuxLegacy); err == nil && target == linuxBinary {
		os.Remove(linuxLegacy) //nolint:errcheck // a link an earlier build of this branch made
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

// PublicStatusPath is the status file everyone on the server may read (no
// secrets).
func PublicStatusPath() string { return filepath.Join(linuxState, "public", "status.json") }

// PreparePublic makes the public status folder, readable by everyone and
// written by the service's account.
func PreparePublic() error {
	dir := filepath.Dir(PublicStatusPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}
	if u, err := user.Lookup(linuxUser); err == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		return os.Chown(dir, uid, gid)
	}
	return nil
}
