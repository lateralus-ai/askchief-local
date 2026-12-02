package db

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

// The server's answer to ALTER LOGIN lost (a timeout, a dropped
// connection): it may have changed the password all the same, so the next
// one stays saved for Recover to settle; nothing is cleared.
func TestARotationWhoseAnswerIsLostKeepsTheNextPassword(t *testing.T) {
	sqldb, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	mock.ExpectExec("ALTER LOGIN").WillReturnError(errors.New("read tcp: i/o timeout"))
	c := config.Connection{Name: "A", Type: "mssql", Server: "s", Database: "A", User: "askchief", Password: "old", CreatedLogin: true}
	m := &MSSQL{conn: c, db: sqldb}
	saves := 0
	var saved []config.Connection
	err = m.Rotate(context.Background(), &c, func() error { saves++; saved = append(saved, c); return nil })
	if err == nil {
		t.Fatal("no error")
	}
	next, _ := c.NextSecret()
	if savedNext, _ := saved[0].NextSecret(); next == "" || saves != 1 || savedNext != next {
		t.Fatalf("next %q saves %d", next, saves)
	}
	if pw, _ := c.Secret(); pw != "old" {
		t.Fatalf("password %q", pw)
	}
}

// Settling a rotation left unsettled, each way the server may stand.
func TestRecoverSettlesWhicheverPasswordTheServerHas(t *testing.T) {
	pending := func() config.Connection {
		c := config.Connection{Name: "A", User: "askchief", Password: "old", PasswordNext: "new"}
		return c
	}
	for _, tc := range []struct {
		name    string
		server  string // the password the server has; "" out of reach
		changed bool
		pw      string
		next    string
	}{
		{"the server applied the change", "new", true, "new", ""},
		{"the server didn't", "old", true, "old", ""},
		{"the server is out of reach", "", false, "old", "new"},
	} {
		c := pending()
		changed, err := settle(&c, func(pw string) bool { return tc.server != "" && pw == tc.server })
		pw, _ := c.Secret()
		next, _ := c.NextSecret()
		if err != nil || changed != tc.changed || pw != tc.pw || next != tc.next {
			t.Errorf("%s: changed %v %v: %+v", tc.name, changed, err, c)
		}
		if tc.pw == "new" && c.PasswordRotatedAt.IsZero() {
			t.Errorf("%s: no rotation time", tc.name)
		}
	}
	// Nothing pending: nothing asked.
	c := config.Connection{Password: "old"}
	if changed, _ := settle(&c, func(string) bool { t.Fatal("asked"); return false }); changed {
		t.Fatal("changed")
	}
}
