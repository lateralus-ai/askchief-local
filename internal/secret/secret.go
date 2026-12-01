// Package secret protects the database passwords in the bridge's
// configuration file with Windows DPAPI. The setup, run as the user, protects
// them for that user (user scope, in the user's profile); the installed
// service's configuration protects them for the machine (machine scope, in a
// folder only the service's account and administrators can open): see
// UseMachineScope. On other systems the file itself is readable by its owner
// only, and Available is false.
package secret

import "sync/atomic"

var machineScope atomic.Bool

// UseMachineScope makes Protect protect for the machine rather than the
// user: the installed service, and the installer moving a configuration in
// for it.
func UseMachineScope() { machineScope.Store(true) }

// MachineScope reports whether Protect protects for the machine.
func MachineScope() bool { return machineScope.Load() }
