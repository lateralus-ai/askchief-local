//go:build !windows

package winsvc

import (
	"context"
	"log/slog"
	"time"
)

// IsService reports whether the process was started by the Windows service
// manager: never, here.
func IsService() bool { return false }

// Run is only for Windows.
func Run(func(ctx context.Context, log *slog.Logger) error, string) error { return ErrUnsupported }

// Install is only for Windows.
func Install(string, string, time.Duration) error { return ErrUnsupported }

// Uninstall is only for Windows.
func Uninstall() error { return ErrUnsupported }

// Start is only for Windows.
func Start() error { return ErrUnsupported }

// Stop is only for Windows.
func Stop() error { return ErrUnsupported }

// State is only for Windows.
func State() (string, error) { return "", ErrUnsupported }
