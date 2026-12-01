// Package secret protects the database passwords in the bridge's
// configuration file: with Windows DPAPI (machine scope) on Windows; on other
// systems the file itself is readable by its owner only, and Available is
// false.
package secret
