//go:build windows

package secret

import (
	"encoding/base64"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Available reports whether passwords can be protected on this system.
func Available() bool { return true }

// Protect encrypts p with DPAPI, as base64: for the user running this
// process, or for this machine after UseMachineScope.
func Protect(p string) (string, error) {
	in := []byte(p)
	flags := uint32(windows.CRYPTPROTECT_UI_FORBIDDEN)
	if MachineScope() {
		flags |= windows.CRYPTPROTECT_LOCAL_MACHINE
	}
	var out windows.DataBlob
	if err := windows.CryptProtectData(blob(in), nil, nil, 0, nil, flags, &out); err != nil {
		if !MachineScope() {
			return "", fmt.Errorf("protecting the password for this Windows account (DPAPI) failed: %w; run the setup from your own signed-in session (a remote shell signed in with a key has no account password to protect it with)", err)
		}
		return "", fmt.Errorf("protecting the password for this machine (DPAPI) failed: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return base64.StdEncoding.EncodeToString(unsafe.Slice(out.Data, out.Size)), nil
}

// Unprotect decrypts a value made by Protect.
func Unprotect(s string) (string, error) {
	in, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(blob(in), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return string(unsafe.Slice(out.Data, out.Size)), nil
}

func blob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}
