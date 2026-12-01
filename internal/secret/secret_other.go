//go:build !windows

package secret

import "errors"

// Available reports whether passwords can be protected on this system.
func Available() bool { return false }

// Protect is not available on this system.
func Protect(string) (string, error) { return "", errors.New("DPAPI is only available on Windows") }

// Unprotect is not available on this system.
func Unprotect(string) (string, error) {
	return "", errors.New("this password was protected on Windows and can only be read there")
}
