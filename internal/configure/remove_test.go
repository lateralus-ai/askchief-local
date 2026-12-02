package configure

import (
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
