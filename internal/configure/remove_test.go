package configure

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

func removable(t *testing.T) *Session {
	sel := &config.Selection{Objects: []config.Grant{{Schema: "dbo", Name: "PLWO", Kind: "table", Read: true}}}
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "t", Connections: []config.Connection{
		{Type: "mssql", Name: "BDEMO", Server: `OFFICE\SQLEXPRESS`, Database: "BDEMO", User: "askchief", CreatedLogin: true, Selection: sel},
		{Type: "mssql", Name: "BDEMO_ARCHIVE", Server: `office\sqlexpress`, Database: "BDEMO_ARCHIVE", User: "askchief", CreatedLogin: true, Selection: sel},
		{Type: "mssql", Name: "DANAOS", Server: "DB-02", Database: "DANAOS", User: "dba_made", Selection: sel},
		{Type: "mssql", Name: "WIN", Server: "DB-03", Database: "WIN", Auth: "windows", Selection: sel},
	}}
	return &Session{Path: filepath.Join(t.TempDir(), "config.json"), Cfg: cfg}
}

func TestRemovingADatabaseKeepsASharedLogin(t *testing.T) {
	s := removable(t)
	r, err := s.Removal("BDEMO")
	if err != nil {
		t.Fatal(err)
	}
	// BDEMO_ARCHIVE on the same server signs in with the same login: only
	// this database's user and grants go.
	sql := strings.Join(r.Statements, "\n")
	if !r.Shared || r.DropLogin || !r.DropUser || strings.Contains(sql, "DROP LOGIN") || !strings.Contains(sql, "DROP USER [askchief]") {
		t.Fatalf("%+v\n%s", r, sql)
	}
	// A login a DBA made: its grants alone.
	r, _ = s.Removal("DANAOS")
	if r.DropUser || r.DropLogin || strings.Contains(strings.Join(r.Statements, "\n"), "DROP") {
		t.Fatalf("%+v", r)
	}
	// Windows sign-in: the service account's user and login.
	r, _ = s.Removal("WIN")
	if !r.DropLogin || r.Login != WindowsServiceAccount {
		t.Fatalf("%+v", r)
	}
	// The last database on that server signing in as askchief: the login too.
	if err := s.Forget("BDEMO_ARCHIVE"); err != nil {
		t.Fatal(err)
	}
	r, _ = s.Removal("BDEMO")
	if r.Shared || !r.DropLogin || !strings.Contains(strings.Join(r.Statements, "\n"), "DROP LOGIN [askchief]") {
		t.Fatalf("%+v", r)
	}
}

func TestForgettingADatabaseSavesTheSettings(t *testing.T) {
	s := removable(t)
	if err := s.Forget("danaos"); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range saved.Connections {
		if c.Name == "DANAOS" {
			t.Fatal("still saved")
		}
	}
	if len(saved.Connections) != 3 {
		t.Fatalf("saved %d", len(saved.Connections))
	}
	if err := s.Forget("DANAOS"); err == nil {
		t.Fatal("forgot one that isn't there")
	}
}

// Making a password due for rotation starts from the file as it is now:
// a rotation the running bridge saved meanwhile is kept, never replaced by
// the screen's older password.
func TestRotateSoonKeepsARotationSavedMeanwhile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &config.Config{RelayURL: "https://relay.example", BridgeToken: "tok", Connections: []config.Connection{
		{Name: "A", Type: "mssql", Server: "s", Database: "A", User: "askchief", Password: "old", CreatedLogin: true, PasswordRotatedAt: time.Now().UTC()}}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	screen, _ := config.Load(path)
	service, _ := config.Load(path)
	service.Connections[0].Password = "rotated"
	if err := service.Save(path); err != nil {
		t.Fatal(err)
	}
	s := &Session{Cfg: screen, Path: path}
	if err := s.RotateSoon("A"); err != nil {
		t.Fatal(err)
	}
	got, _ := config.Load(path)
	if c := got.Connections[0]; c.Password != "rotated" || !c.PasswordRotatedAt.IsZero() {
		t.Fatalf("%+v", c)
	}
}

// removal is one removal a fake SQL Server was asked to make.
type removal struct{ server, auth, admin, login, sql string }

func fakeServer(fail map[string]bool) (*[]removal, func(ctx context.Context, admin config.Connection, user, pass, login string, statements []string) error) {
	var got []removal
	return &got, func(_ context.Context, admin config.Connection, user, _, login string, statements []string) error {
		if fail[admin.Database] {
			return errors.New("login failed for user 'sa'")
		}
		got = append(got, removal{admin.Server, admin.Auth, user, login, strings.Join(statements, "\n")})
		return nil
	}
}

// Removing the bridge's logins: each database whose login is the bridge's
// own, in turn, as "Remove this database" does. A login two databases share
// goes with the second; the Windows sign-in's service account goes too; a
// login a DBA made is left alone, with its database.
func TestRemoveLoginsDropsTheBridgesOwnOnce(t *testing.T) {
	s := removable(t)
	got, run := fakeServer(nil)
	s.RunRemoval = run
	var asked []string
	done := s.RemoveLogins(context.Background(), func(server string) (string, string) {
		asked = append(asked, server)
		if server == "DB-03" {
			return "", "" // Windows authentication
		}
		return "sa", "pw"
	})
	if len(done) != 3 {
		t.Fatalf("done %+v", done)
	}
	for _, d := range done {
		if d.Err != nil {
			t.Fatal(d.Err)
		}
	}
	if done[0].Removal.DropLogin || !done[0].Removal.Shared || !done[1].Removal.DropLogin || !done[2].Removal.DropLogin {
		t.Fatalf("drops: %+v %+v %+v", done[0].Removal, done[1].Removal, done[2].Removal)
	}
	r := *got
	if len(r) != 3 || strings.Contains(r[0].sql, "DROP LOGIN") || !strings.Contains(r[0].sql, "DROP USER [askchief]") ||
		!strings.Contains(r[1].sql, "DROP LOGIN [askchief]") || r[1].auth != "sql" || r[1].admin != "sa" ||
		r[2].login != WindowsServiceAccount || !strings.Contains(r[2].sql, `DROP LOGIN [NT SERVICE\askchief-bridge]`) || r[2].auth != "windows" {
		t.Fatalf("removals %+v", r)
	}
	if strings.Join(asked, ",") != `OFFICE\SQLEXPRESS,office\sqlexpress,DB-03` {
		t.Fatalf("asked %v", asked)
	}
	// The DBA's database stays, saved so.
	saved, err := config.Load(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Connections) != 1 || saved.Connections[0].Name != "DANAOS" {
		t.Fatalf("left %+v", saved.Connections)
	}
}

// A login shared with a database whose own removal failed stays: that
// database still signs in with it. The failure is said, and the rest go on.
func TestRemoveLoginsKeepsALoginStillInUse(t *testing.T) {
	s := removable(t)
	got, run := fakeServer(map[string]bool{"BDEMO": true})
	s.RunRemoval = run
	done := s.RemoveLogins(context.Background(), func(string) (string, string) { return "sa", "pw" })
	if len(done) != 3 || done[0].Err == nil || !strings.Contains(done[0].Err.Error(), "settings are unchanged") {
		t.Fatalf("done %+v", done)
	}
	if done[1].Err != nil || done[1].Removal.DropLogin || !done[1].Removal.Shared {
		t.Fatalf("BDEMO_ARCHIVE %+v %v", done[1].Removal, done[1].Err)
	}
	for _, r := range *got {
		if strings.Contains(r.sql, "DROP LOGIN [askchief]") {
			t.Fatalf("dropped a login BDEMO still uses: %+v", r)
		}
	}
	if s.Cfg.Index("BDEMO") < 0 || s.Cfg.Index("BDEMO_ARCHIVE") >= 0 {
		t.Fatalf("settings %+v", s.Cfg.Connections)
	}
}

// The Windows sign-in's login (the service account), which a database a
// DBA set up on the same server signs in with too: it stays while that
// database uses it.
func TestRemoveLoginsKeepsALoginAnotherDatabaseUses(t *testing.T) {
	s := removable(t)
	s.Cfg.Connections = append(s.Cfg.Connections, config.Connection{Type: "mssql", Name: "WIN_DBA", Server: "db-03",
		Database: "OTHER", Auth: "windows"})
	s.Cfg.Connections[3].Auth = "sql" // WIN: a DBA's login named as the service account
	s.Cfg.Connections[3].User = WindowsServiceAccount
	got, run := fakeServer(nil)
	s.RunRemoval = run
	done := s.RemoveLogins(context.Background(), func(string) (string, string) { return "sa", "pw" })
	for _, d := range done {
		if d.Removal.Name == "WIN_DBA" && (d.Removal.DropLogin || !d.Removal.Shared) {
			t.Fatalf("WIN_DBA %+v", d.Removal)
		}
	}
	for _, r := range *got {
		if strings.Contains(r.sql, "DROP LOGIN [NT SERVICE") {
			t.Fatalf("dropped a login WIN still uses: %+v", r)
		}
	}
}
