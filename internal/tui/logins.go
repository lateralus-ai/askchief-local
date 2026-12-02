package tui

import "github.com/lateralus-ai/askchief-local/internal/configure"

// bridgeLogins are the databases whose SQL Server login is the bridge's
// own (configure.OwnLogin): the ones the setup created, and the Windows
// sign-in's.
func (m *Model) bridgeLogins() []configure.Summary {
	var out []configure.Summary
	for _, c := range m.be.Connections() {
		if c.CreatedLogin || c.Auth == "windows" {
			out = append(out, c)
		}
	}
	return out
}

// loginName is the login a database signs in with.
func loginName(c configure.Summary) string {
	if c.Auth == "windows" || c.Login == "" {
		return configure.WindowsServiceAccount
	}
	return c.Login
}
