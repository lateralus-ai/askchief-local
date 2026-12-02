//go:build !windows && !linux

package install

import (
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

// UserConfigPath is the setup's configuration, in the user's profile.
func UserConfigPath() string {
	base, _ := os.UserConfigDir()
	return filepath.Join(base, "askchief-bridge", "config.json")
}

// System is this machine's platform: installing as a service is for Windows
// and Linux; elsewhere `askchief-bridge run` runs it in the foreground.
func System() Platform { return otherPlatform{} }

// Elevate is for Windows and Linux.
func Elevate(...string) (int, error) { return 0, errUnsupported }

// StartElevated is for Windows and Linux.
func StartElevated(...string) error { return errUnsupported }

var errUnsupported = &unsupported{}

type unsupported struct{}

func (*unsupported) Error() string {
	return "installing as a service is for Windows and Linux; on " + runtime.GOOS + " use `askchief-bridge run`"
}

type otherPlatform struct{}

func (otherPlatform) Name() string                           { return runtime.GOOS }
func (otherPlatform) Elevated() bool                         { return false }
func (otherPlatform) BinaryPath() string                     { return "" }
func (otherPlatform) ConfigPath() string                     { return "" }
func (otherPlatform) Installed() bool                        { return false }
func (otherPlatform) Running() bool                          { return false }
func (otherPlatform) PlaceBinary() (bool, error)             { return false, errUnsupported }
func (otherPlatform) PrepareAccount() error                  { return errUnsupported }
func (otherPlatform) RegisterService(time.Duration) error    { return errUnsupported }
func (otherPlatform) SecureData() error                      { return errUnsupported }
func (otherPlatform) ProtectForService(*config.Config) error { return errUnsupported }
func (otherPlatform) Start() error                           { return errUnsupported }
func (otherPlatform) Stop() error                            { return errUnsupported }
func (otherPlatform) RemoveService() error                   { return errUnsupported }
func (otherPlatform) RemoveFiles(bool) error                 { return errUnsupported }
func (otherPlatform) RemoveAccount() error                   { return errUnsupported }
func (otherPlatform) RegisterApp(string) error               { return nil }

// OwnWindow is false here.
func OwnWindow() bool { return false }

// PublicStatusPath is only for Windows and Linux.
func PublicStatusPath() string { return "" }

// PreparePublic is only for Windows and Linux.
func PreparePublic() error { return errUnsupported }
