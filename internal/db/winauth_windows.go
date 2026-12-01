//go:build windows

package db

// On Windows the driver signs in as the account the bridge runs as.
const windowsAuthSupported = true
