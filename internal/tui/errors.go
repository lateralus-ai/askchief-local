package tui

import (
	"errors"
	"os"
	"strings"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/relay"
	"github.com/lateralus-ai/askchief-local/internal/sqladdr"
	"github.com/lateralus-ai/askchief-local/internal/sqllocal"
)

// revokedText is what a revoked bridge says, wherever it is found out.
const revokedText = "Ask Chief has revoked this bridge (or it was set up again with a new code elsewhere), so nothing more can be set up with it here. " +
	"Enter a new setup code from Ask Chief's Connectors page (n) to connect it again with the same databases, or remove it from this server (r)."

// catalogUnreachableText: Ask Chief's list of known systems couldn't be
// fetched (no answer at all). The setup never goes on without it: it says
// so, and Enter tries again.
const catalogUnreachableText = "Can't reach Ask Chief from this server for its list of known systems: check its internet access (HTTPS to relay.askchief.ai), and its proxy (HTTPS_PROXY) if it uses one, then try again (Enter)."

// revoked: err is Ask Chief refusing this bridge's token.
func revoked(err error) bool { return err != nil && errors.Is(err, catalog.ErrRevoked) }

// enrollText says why a setup code didn't enroll.
func enrollText(err error) string {
	switch {
	case errors.Is(err, relay.ErrRejected):
		return "Ask Chief didn't accept this setup code: it may be mistyped, already used, expired or cancelled. Make a new one on Ask Chief's Connectors page."
	case errors.Is(err, relay.ErrUnreachable):
		return "Can't reach Ask Chief from this server: check its internet access (HTTPS to relay.askchief.ai), and its proxy (HTTPS_PROXY) if it uses one."
	}
	return err.Error()
}

// Driver errors read as what happened and what to do; the driver's own
// words are kept for the details line.

// who says whose sign-in a draft uses: an administrator login, the
// screen's own Windows account, or the login itself.
func who(d configure.Draft) string {
	switch {
	case d.AdminUser != "":
		return `The login "` + d.AdminUser + `"`
	case d.Auth == "windows":
		return "Your Windows account"
	case d.Login != "":
		return `The login "` + d.Login + `"`
	}
	return "The login"
}

// ownWindows: the draft signs in as the account running the screen.
func ownWindows(d configure.Draft) bool { return d.Auth == "windows" && d.AdminUser == "" }

// readable turns err, met signing in as d to database (on d's server),
// into a sentence; raw is the driver's text ("" when the sentence is it).
func readable(err error, d configure.Draft, database string) (text, raw string) {
	if err == nil {
		return "", ""
	}
	raw = err.Error()
	if revoked(err) {
		return revokedText, raw
	}
	if errors.Is(err, catalog.ErrUnreachable) {
		// Before the SQL Server's own network words: it's Ask Chief that
		// is out of reach, not the server.
		return catalogUnreachableText, raw
	}
	s := strings.ToLower(raw)
	server := d.Server
	if server == "" {
		server = "the server"
	}
	if database == "" {
		database = d.Database
	}
	w := who(d)
	switch {
	case integratedOnly(err):
		text = server + " only accepts Windows sign-in, so a SQL Server login can't be used. Choose \"Windows sign-in\" (on this machine), or ask your DBA."
	case strings.Contains(s, "certificate"):
		text = "The server's certificate isn't trusted. For a server on this machine or your own network, tick \"Trust the server's certificate\" on the server step (Esc, then set it up by hand)."
	case strings.Contains(s, "cannot open database") || strings.Contains(s, "is not able to access the database"):
		if ownWindows(d) {
			text = w + " can't open " + database + ": it has no access there, even as administrator. Ask your DBA, or choose another way to sign in."
		} else {
			text = w + " can't open " + database + ": it has no access to that database. Sign in with a login that has, or ask your DBA."
		}
	case strings.Contains(s, "login failed"):
		if ownWindows(d) {
			text = w + " can't sign in to " + server + ": it has no access there, even as administrator. Ask your DBA, or choose another way to sign in."
		} else {
			text = w + " can't sign in to " + server + ": check the name and password."
		}
	case strings.Contains(s, "no such host"), strings.Contains(s, "lookup "), strings.Contains(s, "connection refused"),
		strings.Contains(s, "actively refused"), strings.Contains(s, "i/o timeout"), strings.Contains(s, "unable to open tcp connection"),
		strings.Contains(s, "deadline exceeded"), strings.Contains(s, "connectex"), strings.Contains(s, "unable to get instances"),
		strings.Contains(s, "no route to host"), strings.Contains(s, "network is unreachable"):
		text = "Can't reach " + server + ": check its name, that SQL Server is running and accepts TCP connections, and that no firewall is in the way."
		if a := sqladdr.Parse(d.Server); a.Port == 0 && d.Port == 0 && a.Instance == "" && thisMachine(d.Server) {
			text = "Can't reach " + server + " on port 1433. SQL Server may listen on another port: in SSMS, run " +
				"EXEC xp_readerrorlog 0, 1, N'Server is listening on' and enter the server with the port it shows, as localhost,PORT."
		}
	case strings.Contains(s, "permission was denied") || strings.Contains(s, "permission denied"):
		text = w + " isn't allowed to do this on " + database + ". Sign in with an administrator login, or ask your DBA."
	default:
		return raw, ""
	}
	return text, raw
}

// thisMachine says whether server is on this machine.
func thisMachine(server string) bool {
	hostname, _ := os.Hostname()
	return sqllocal.IsLocal(server, hostname)
}

// integratedOnly: SQL Server refused a SQL login because it only accepts
// Windows sign-in (error 18452, "untrusted domain").
func integratedOnly(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "untrusted domain") || strings.Contains(s, "18452")
}

// fail shows err as a sentence, its driver text on the details line.
func (m *Model) fail(err error, d configure.Draft, database string) {
	m.err, m.errRaw = readable(err, d, database)
	if err != nil && integratedOnly(err) && m.scr == scrSignin {
		m.integratedOnly = true
		m.signinOpen, m.signinFocus = false, 0
		if m.signinUsable(optWindows) {
			m.signinOpt = m.optIndex(optWindows)
		}
	}
	m.errFor = m.err
}

// signinFailed shows a sign-in that failed on the sign-in screen, which
// stays: the cursor goes to the password, to try again (unless the server
// only accepts Windows sign-in, which fail has chosen instead).
func (m *Model) signinFailed(err error, d configure.Draft, database string) {
	m.fail(err, d, database)
	if m.scr != scrSignin || !m.signinOpen || m.signinOpts[m.signinOpt] == optWindows {
		return
	}
	m.onBtn, m.signinFocus = 0, 2
	m.focusSignin()
	m.adminPass.CursorEnd()
}
