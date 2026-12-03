package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

func TestDriverErrorsReadAsSentences(t *testing.T) {
	open := errors.New(`connecting to localhost\SQLEXPRESS/BDEMO: mssql: login error: Cannot open database "BDEMO" requested by the login. The login failed. Using the user default database "master" instead.`)
	win := configure.Draft{Server: `localhost\SQLEXPRESS`, Database: "BDEMO", Auth: "windows"}
	sa := configure.Draft{Server: "DB-01", Database: "BDEMO", Auth: "sql", AdminUser: "sa"}
	dba := configure.Draft{Server: "DB-01", Database: "BDEMO", Auth: "sql", Mode: "dba", Login: "reader"}
	for _, c := range []struct {
		err  error
		d    configure.Draft
		want string
	}{
		{open, win, "Your Windows account can't open BDEMO: it has no access there, even as administrator."},
		{open, sa, `The login "sa" can't open BDEMO: it has no access`},
		{open, dba, `The login "reader" can't open BDEMO`},
		{errors.New("mssql: login error: Login failed for user 'sa'."), sa, `The login "sa" can't sign in to DB-01: check the name and password.`},
		{errors.New("unable to open tcp connection with host 'DB-01:1433': dial tcp: lookup DB-01: no such host"), sa, "Can't reach DB-01: check its name"},
		{errors.New("TLS Handshake failed: x509: certificate signed by unknown authority"), sa, "certificate isn't trusted"},
	} {
		text, raw := readable(c.err, c.d, "")
		if !strings.Contains(text, c.want) || raw != c.err.Error() || strings.Contains(text, "mssql") {
			t.Errorf("%v: %q", c.err, text)
		}
	}
	refused := errors.New("unable to open tcp connection with host 'localhost:1433': dial tcp [::1]:1433: connectex: No connection could be made because the target machine actively refused it.")
	for _, server := range []string{"localhost", `localhost\MSSQLSERVER`, "."} {
		text, _ := readable(refused, configure.Draft{Server: server}, "")
		if !strings.Contains(text, "xp_readerrorlog") || !strings.Contains(text, "localhost,PORT") {
			t.Errorf("%s: a local server refusing 1433 should suggest its port: %q", server, text)
		}
	}
	for _, d := range []configure.Draft{{Server: "localhost,60002"}, {Server: "localhost", Port: 60002}, {Server: `localhost\SQLEXPRESS`}, {Server: "DB-01"}} {
		if text, _ := readable(refused, d, ""); strings.Contains(text, "xp_readerrorlog") {
			t.Errorf("%+v: no port suggestion with a port, an instance or another server: %q", d, text)
		}
	}
	if text, raw := readable(errors.New("something else"), sa, ""); text != "something else" || raw != "" {
		t.Errorf("%q %q", text, raw)
	}
}
