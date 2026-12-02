package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/configure"
	"github.com/lateralus-ai/askchief-local/internal/relay"
	"github.com/lateralus-ai/askchief-local/internal/status"
)

// The setup app's failure matrix (docs/failure-matrix.md): what the screens
// say when Ask Chief or the files around the bridge fail.

// revokedErr is what the catalog's fetch meets for a revoked bridge.
var revokedErr = fmt.Errorf("%w (the relay answered 401)", catalog.ErrRevoked)

func bdelia() []configure.Summary {
	return []configure.Summary{{Name: "BDELIA", Server: "DELIA-01", Database: "BDELIA", Auth: "sql", Login: "askchief", Product: "Benefit ERP", Objects: 51}}
}

// The v0.6.0 report: the bridge revoked on the Bridges page while its app
// was open; adding a database back then found no known system, and nothing
// said the bridge was revoked.
func TestARevokedBridgeFoundWhileAddingADatabaseIsSaidAtOnce(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), conns: bdelia(), inspectErr: revokedErr}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
	press(t, m, "enter", "enter")
	signinSQL(t, m, "sa", "pw")
	if len(f.inspected) != 1 {
		t.Fatalf("not inspected")
	}
	if m.scr != scrHome {
		t.Fatalf("stayed on screen %d", m.scr)
	}
	see(t, m, "Ask Chief has revoked this bridge", "remove it from this server (r)", "Enter a new setup code from Ask Chief's Connectors page (n)",
		"✗ revoked in Ask Chief")
	notOn(t, m, "This isn't a system Ask Chief knows")
	press(t, m, "r") // and Home's remove is right there
	if m.scr != scrRemove {
		t.Fatalf("r didn't open removing it: screen %d", m.scr)
	}
}

func TestARevokedBridgeIsSaidWhenHomeOpens(t *testing.T) {
	f := &fake{conns: bdelia(), linkErr: revokedErr}
	m := newApp(f, Options{Enrolled: true})
	drain(m, m.Init())
	if f.linkChecks != 1 {
		t.Fatalf("Home asked Ask Chief %d times", f.linkChecks)
	}
	see(t, m, "✗ revoked in Ask Chief", "Ask Chief has revoked this bridge", "Enter a new setup code")
}

func TestHomeIsQuietWhenAskChiefCantBeAsked(t *testing.T) {
	for _, err := range []error{nil, fmt.Errorf("%w: dial tcp: no such host", catalog.ErrUnreachable), errors.New("Ask Chief couldn't send its list of known systems just now (the relay answered 503)")} {
		f := &fake{conns: bdelia(), linkErr: err}
		m := newApp(f, Options{Enrolled: true})
		drain(m, m.Init())
		see(t, m, "✓ with Ask Chief")
		notOn(t, m, "revoked")
	}
}

func TestARevokedBridgeFoundWhileLookingForSystems(t *testing.T) {
	f := &fake{local: []string{"localhost"}, dbErr: revokedErr, conns: bdelia()}
	m := newApp(f, Options{Enrolled: true})
	m.scr = scrHome
	press(t, m, "down", "enter") // + Add a database: the look through this machine
	if m.scr == scrFindLogin {
		press(t, m, "sa", "tab", "pw", "enter")
	}
	see(t, m, "Ask Chief has revoked this bridge")
	if m.scr != scrHome {
		t.Fatalf("screen %d", m.scr)
	}
}

// An enrolled bridge that can't reach Ask Chief for its list of known
// systems says so plainly (not as the SQL Server out of reach), never goes
// on with the built-in example, and tries again on Enter.
func TestAskChiefOutOfReachIsSaidAndTriedAgain(t *testing.T) {
	f := &fake{inspection: benefit(), dbs: deliaDBs(), conns: bdelia(),
		inspectErr: fmt.Errorf("%w: dial tcp: lookup relay.askchief.ai: no such host", catalog.ErrUnreachable)}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "enter")
	signinSQL(t, m, "sa", "pw")
	on(t, m, scrSignin)
	see(t, m, "Can't reach Ask Chief from this server for its list of known systems", "relay.askchief.ai", "try again (Enter)", "no such host")
	notOn(t, m, "Can't reach DELIA-01", "This isn't a system Ask Chief knows", "example built into")
	f.inspectErr = nil
	press(t, m, "enter")
	if len(f.inspected) != 2 {
		t.Fatalf("not tried again: %d", len(f.inspected))
	}
	notOn(t, m, "Can't reach Ask Chief")
	if m.scr == scrSignin {
		t.Fatalf("stayed on the sign-in")
	}
}

func TestACatalogTheRelayRefusesIsSaid(t *testing.T) {
	refusal := errors.New("Ask Chief's list of known systems was refused: the catalog's signature does not verify")
	f := &fake{inspection: benefit(), conns: bdelia(), inspectErr: refusal}
	m := newApp(f, Options{Enrolled: true})
	press(t, m, "enter", "enter")
	signinSQL(t, m, "sa", "pw")
	see(t, m, "list of known systems was refused")
	notOn(t, m, "This isn't a system Ask Chief knows", "revoked")
}

func TestSetupCodeFailuresReadPlainly(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: the setup code was refused (401): it may be mistyped, already used or expired", relay.ErrRejected),
			"Ask Chief didn't accept this setup code: it may be mistyped, already used, expired or cancelled"},
		{fmt.Errorf("enrolling: %w: dial tcp: lookup relay.askchief.ai: no such host", relay.ErrUnreachable),
			"Can't reach Ask Chief from this server"},
		{errors.New("Ask Chief couldn't take the setup code just now (the relay answered 503): try again in a minute"), "try again in a minute"},
	} {
		f := &fake{enrollErr: c.err}
		m := newApp(f, Options{})
		press(t, m, "ACB-GOOD", "enter")
		see(t, m, c.want)
		if m.scr != scrCode {
			t.Fatalf("left the code screen")
		}
	}
}

// What the running bridge wrote to its status file, as Home reads it.
func TestHomeReadsEachRelayFailureFromTheStatusFile(t *testing.T) {
	now := time.Now().UTC()
	closedWith := func(code int, why string) string {
		return fmt.Errorf("%w: %s (close %d)", relay.ErrRejected, why, code).Error()
	}
	for _, c := range []struct {
		name                          string
		err                           string
		revoked, unreachable, offline bool
	}{
		{name: "revoked at the handshake (403)", err: fmt.Errorf("%w (403): revoked, or rotated without this bridge saving the new token", relay.ErrRejected).Error(), revoked: true},
		{name: "closed 4001 revoked", err: closedWith(relay.CloseRevoked, "the bridge was revoked in Ask Chief"), revoked: true},
		{name: "closed 4002 set up again", err: closedWith(relay.CloseReenrolled, "the bridge was set up again with a new code"), revoked: true},
		{name: "closed 4401", err: closedWith(relay.CloseUnauthorized, "the relay no longer accepts this bridge's token"), revoked: true},
		{name: "closed 4000 replaced", err: fmt.Errorf("%w to Ask Chief with the same credential and replaced this one (close 4000)", relay.ErrReplaced).Error(), unreachable: true},
		{name: "relay down", err: "connecting: can't reach Ask Chief: dial tcp: lookup relay.askchief.ai: no such host", unreachable: true},
		{name: "relay 503", err: "connecting: the relay answered 503 Service Unavailable", unreachable: true},
	} {
		st := liveWithStatus(t, &status.State{Error: c.err, At: now}).Status()
		if st.Revoked != c.revoked || st.Unreachable != c.unreachable {
			t.Errorf("%s: %+v", c.name, st)
		}
	}
	// Replaced by another copy, the bridge waits minutes before trying
	// again: still said four minutes on (another error then reads as
	// "is it running?").
	replaced := fmt.Errorf("%w to Ask Chief with the same credential and replaced this one (close 4000)", relay.ErrReplaced).Error()
	if st := liveWithStatus(t, &status.State{Error: replaced, At: now.Add(-4 * time.Minute)}).Status(); !st.Unreachable || !strings.Contains(st.Reason, "another copy of this bridge is connected") {
		t.Errorf("replaced, 4 minutes on: %+v", st)
	}
	if st := liveWithStatus(t, &status.State{Error: "connecting: the relay answered 503", At: now.Add(-4 * time.Minute)}).Status(); st.Unreachable {
		t.Errorf("503, 4 minutes on: %+v", st)
	}
	// A status file that can't be read is "not running yet", never online.
	l := liveWithStatus(t, nil)
	writeFile(t, status.PathFor(l.Path), "{not json")
	if st := l.Status(); st.Online || st.Revoked {
		t.Errorf("corrupt status: %+v", st)
	}
}

// The real backend asks the relay itself: the catalog's endpoint, with the
// bridge's token.
func TestLiveCheckLinkAsksTheRelay(t *testing.T) {
	code := http.StatusUnauthorized
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bridges/catalog" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("asked %s", r.URL)
		}
		w.WriteHeader(code)
	}))
	defer srv.Close()
	live := func(token string, public *status.Public) *Live {
		cfg := &config.Config{RelayURL: srv.URL, BridgeToken: token}
		return &Live{Path: filepath.Join(t.TempDir(), "config.json"), Cfg: cfg, Public: public,
			Session: &configure.Session{Cfg: cfg, HTTP: srv.Client()}}
	}
	if err := live("tok", nil).CheckLink(context.Background()); !errors.Is(err, catalog.ErrRevoked) {
		t.Errorf("401: %v", err)
	}
	code = http.StatusForbidden
	if err := live("tok", nil).CheckLink(context.Background()); !errors.Is(err, catalog.ErrRevoked) {
		t.Errorf("403: %v", err)
	}
	code = http.StatusServiceUnavailable
	if err := live("tok", nil).CheckLink(context.Background()); err == nil || errors.Is(err, catalog.ErrRevoked) {
		t.Errorf("503: %v", err)
	}
	// Nothing to ask with: not enrolled, or an ordinary window that can't
	// read the service's token (its status says instead).
	if err := live("", nil).CheckLink(context.Background()); err != nil {
		t.Errorf("no token: %v", err)
	}
	if err := live("public", &status.Public{}).CheckLink(context.Background()); err != nil {
		t.Errorf("public: %v", err)
	}
}

func TestRevokedReadsPlainlyWherever(t *testing.T) {
	text, raw := readable(fmt.Errorf("connecting: %w", revokedErr), configure.Draft{Server: "DELIA-01", AdminUser: "sa"}, "BDELIA")
	if !strings.Contains(text, "Ask Chief has revoked this bridge") || raw == "" || strings.Contains(text, "DELIA-01") {
		t.Errorf("%q %q", text, raw)
	}
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Removing the bridge when Ask Chief answers but doesn't revoke it (a 503):
// said as that, not as out of reach, and to revoke it in Ask Chief.
func TestRemovingWhenAskChiefDoesntConfirmTheRevoke(t *testing.T) {
	f := &fake{revokeErr: errors.New("telling Ask Chief: the relay answered 503")}
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test"})
	press(t, m, "r", "GCP Test", "enter")
	see(t, m, "Ask Chief didn't confirm revoking it (telling Ask Chief: the relay answered 503): revoke it in Ask Chief", "✓ deleted its settings")
}

// A revoked bridge takes a new setup code on Home ("Enter a new setup
// code", n): it enrolls as the bridge the code is for, keeps its databases,
// logins and table choices, shows what it will share, and saves and
// reconnects (the service restarted) only once the admin confirms. Removing
// it stays on offer.
func TestARevokedBridgeTakesANewCodeKeepingItsDatabases(t *testing.T) {
	restarts := 0
	f := &fake{conns: bdelia(), linkErr: revokedErr}
	m := newApp(f, Options{Enrolled: true, BridgeName: "Old server", Service: "Windows service", ServiceInstalled: true,
		RestartService: func() error { restarts++; return nil }})
	drain(m, m.Init())
	see(t, m, "✗ revoked in Ask Chief", "Enter a new setup code", "Remove the bridge", "enter a new setup code (n), or remove it (r)")
	press(t, m, "n")
	if m.scr != scrCode {
		t.Fatalf("screen %d", m.scr)
	}
	see(t, m, "A new setup code for this bridge", "Its databases, logins and table choices stay as they are")
	press(t, m, "ACB-BAD", "enter")
	see(t, m, "the setup code was refused")
	on(t, m, scrCode)
	m.code.SetValue("")
	press(t, m, "ACB-GOOD", "enter")
	if len(f.codes) != 2 || f.forgot || len(f.kept) != 0 {
		t.Fatalf("codes %v forgot %v kept %v", f.codes, f.forgot, f.kept)
	}
	on(t, m, scrNewBridge)
	see(t, m, "Review what it will share", `The code is for "Office server", for Delia Shipping`,
		"Benefit ERP · BDELIA on DELIA-01", `read 51 tables, as the login "askchief"`, "Nothing is changed on the SQL Servers")
	if restarts != 0 {
		t.Fatal("reconnected before the admin confirmed")
	}
	press(t, m, "enter")
	if len(f.kept) != 1 || f.kept[0] != "t" || restarts != 1 || f.forgot {
		t.Fatalf("kept %v restarts %d forgot %v", f.kept, restarts, f.forgot)
	}
	on(t, m, scrHome)
	see(t, m, `This bridge is now "Office server" in Ask Chief, reading the same databases.`, "The service was restarted", "✓ with Ask Chief", "BDELIA")
	notOn(t, m, "revoked", "Enter a new setup code")
}

// Cancelled at the review, nothing is saved and the bridge stays revoked;
// Esc on the code goes back to Home.
func TestANewCodeCancelledSavesNothing(t *testing.T) {
	f := &fake{conns: bdelia(), linkErr: revokedErr}
	m := newApp(f, Options{Enrolled: true})
	drain(m, m.Init())
	press(t, m, "n", "esc")
	on(t, m, scrHome)
	press(t, m, "n", "ACB-GOOD", "enter")
	on(t, m, scrNewBridge)
	press(t, m, "esc")
	on(t, m, scrHome)
	if len(f.kept) != 0 {
		t.Fatalf("kept %v", f.kept)
	}
	see(t, m, "Nothing was saved: the bridge is still revoked", "✗ revoked in Ask Chief")
	// A bridge that isn't revoked has no new code to take.
	f2 := &fake{conns: bdelia()}
	m = newApp(f2, Options{Enrolled: true})
	drain(m, m.Init())
	press(t, m, "n")
	on(t, m, scrHome)
	notOn(t, m, "Enter a new setup code")
}

// The SQL Server's failures, as each screen says them (beside
// TestDriverErrorsReadAsSentences).
func TestSQLServerFailuresReadPlainly(t *testing.T) {
	sa := configure.Draft{Server: "DELIA-01", Database: "BDELIA", Auth: "sql", AdminUser: "sa"}
	for _, c := range []struct{ err, want string }{
		{"mssql: login error: Login failed for user 'sa'.", "can't sign in to DELIA-01: check the name and password"},
		{`mssql: Cannot open database "BDELIA" requested by the login. The login failed.`, "can't open BDELIA"},
		{"mssql: The server principal \"askchief\" is not able to access the database \"BDELIA\" under the current security context.", "can't open BDELIA"},
		{"mssql: The SELECT permission was denied on the object 'PLWO'", "isn't allowed to do this on BDELIA"},
		{"mssql: CREATE LOGIN permission denied in database 'master'", "isn't allowed to do this on BDELIA"},
		{"unable to open tcp connection with host 'DELIA-01:1433': dial tcp 10.0.0.5:1433: i/o timeout", "Can't reach DELIA-01"},
		{"dial tcp 10.0.0.5:1433: connect: connection refused", "Can't reach DELIA-01"},
		{"context deadline exceeded", "Can't reach DELIA-01"},
		{"mssql: login error: Login failed. The login is from an untrusted domain and cannot be used with Integrated authentication.", "only accepts Windows sign-in"},
		{"TLS Handshake failed: x509: certificate signed by unknown authority", "certificate isn't trusted"},
	} {
		text, raw := readable(errors.New(c.err), sa, "")
		if !strings.Contains(text, c.want) || raw != c.err {
			t.Errorf("%s: %q", c.err, text)
		}
	}
}

// Removing a database the SQL Server refuses to change: nothing is
// forgotten, and why is said plainly.
func TestRemovingADatabaseTheServerRefuses(t *testing.T) {
	f := twoDBs()
	f.dropErr = errors.New("mssql: Cannot drop the login 'askchief', because it does not exist or you do not have permission.")
	m, restarts := serviceApp(f, true, false)
	press(t, m, "enter")
	useButton(t, m, "Remove this database")
	useButton(t, m, "Remove")
	on(t, m, scrRemoveDB)
	see(t, m, "Cannot drop the login")
	if len(f.forgotDBs) != 0 || *restarts != 0 {
		t.Fatalf("forgot %v restarted %d", f.forgotDBs, *restarts)
	}
}

// Removing the bridge when its login can't be dropped (already gone, no
// permission): said, the rest goes on, and the DBA is told to drop it.
func TestRemovingTheBridgeWhenALoginCantBeDropped(t *testing.T) {
	f := removable()
	f.dropErr = errors.New("mssql: Cannot drop the login 'askchief', because it does not exist or you do not have permission.")
	m := newApp(f, Options{Enrolled: true, BridgeName: "GCP Test", Service: "Windows service", ServiceInstalled: true})
	press(t, m, "r", "sa", "tab", "pw", "tab", "GCP Test")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Fatal("no uninstall started")
	}
	run(m, uninstallMsg{f.UninstallService()})
	see(t, m, `✗ couldn't drop the login "askchief"`, "(drop it yourself)", "✓ Ask Chief revoked it", "✓ deleted its settings")
}

// The real backend: a new code enrolls with the relay and saves nothing
// until kept; kept, the new credential replaces the old one, the databases
// stay, and the revoked status the bridge last wrote is cleared.
func TestLiveReenrollKeepsTheDatabases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bridges/enroll" {
			t.Errorf("asked %s", r.URL)
		}
		w.Write([]byte(`{"bridge_id":"br_2","token":"tok2","name":"Office server","org_name":"Delia"}`)) //nolint:errcheck
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &config.Config{RelayURL: srv.URL, BridgeID: "br_1", BridgeToken: "tok1", BridgeName: "Old",
		Connections: []config.Connection{{Name: "BDELIA", Type: "mssql", Server: "DELIA-01", Database: "BDELIA", User: "askchief", CreatedLogin: true}}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := status.Write(status.PathFor(path), status.State{Error: fmt.Errorf("%w (403)", relay.ErrRejected).Error(), At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	l := &Live{Path: path, Cfg: cfg, Version: "t"}
	e, err := l.Reenroll(context.Background(), " ACB-NEW ")
	if err != nil || e.Token != "tok2" {
		t.Fatalf("%+v %v", e, err)
	}
	if back, _ := config.Load(path); back.BridgeToken != "tok1" {
		t.Fatal("saved before it was kept")
	}
	if err := l.KeepEnrollment(e); err != nil {
		t.Fatal(err)
	}
	back, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.BridgeToken != "tok2" || back.BridgeID != "br_2" || back.BridgeName != "Office server" || len(back.Connections) != 1 || !back.Connections[0].CreatedLogin {
		t.Fatalf("%+v", back)
	}
	if st := l.Status(); st.Revoked {
		t.Fatalf("still revoked: %+v", st)
	}
}

// A saved database this version can't read (a newer bridge's type, after a
// rollback) is shown on Home as needing a newer version; the others stay.
func TestHomeShowsADatabaseThatNeedsANewerBridge(t *testing.T) {
	f := &fake{conns: bdelia(), skipped: []config.Skipped{{Name: "ORCL", Database: "ORCL", Server: "ora-01", Why: `its type "oracle" needs a newer version of the bridge`}}}
	m := newApp(f, Options{Enrolled: true})
	drain(m, m.Init())
	see(t, m, "BDELIA", "✗ ORCL", `ora-01 · its type "oracle" needs a newer version of the bridge`)
}

// The app reads the configuration (the token, the relay, what is set aside)
// from other goroutines while a save reads what it wrote back into it:
// always under the lock (go test -race).
func TestLiveReadsTheConfigurationUnderItsLock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := (&config.Config{RelayURL: srv.URL, BridgeToken: "tok", Connections: []config.Connection{}}).Save(path); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	l := &Live{Path: path, Cfg: cfg, Session: &configure.Session{Cfg: cfg, Path: path}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20 {
			_ = l.relayURL()
			_ = l.Skipped()
			_ = l.SelfRevoke(context.Background()) // the token read; a loopback relay answers
		}
	}()
	for i := range 20 {
		if err := l.KeepEnrollment(&relay.Enrollment{BridgeID: "b", Token: fmt.Sprint("tok", i), Name: "N"}); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}
