package sqllocal

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type fake struct {
	instances, services []string
	err                 error
	listening           bool
}

func (f fake) Instances() ([]string, error)   { return f.instances, f.err }
func (f fake) Services() ([]string, error)    { return f.services, f.err }
func (f fake) Listening(context.Context) bool { return f.listening }

func TestFind(t *testing.T) {
	cases := []struct {
		name string
		src  fake
		want []string
	}{
		{"named instance from the registry", fake{instances: []string{"SQLEXPRESS"}}, []string{`localhost\SQLEXPRESS`}},
		{"default instance", fake{instances: []string{"MSSQLSERVER"}}, []string{"localhost"}},
		{"default first, then named by name", fake{instances: []string{"ZETA", "MSSQLSERVER"}, services: []string{"MSSQL$ALPHA"}},
			[]string{"localhost", `localhost\ALPHA`, `localhost\ZETA`}},
		{"registry and service agree once", fake{instances: []string{"SQLEXPRESS"}, services: []string{"MSSQL$SQLEXPRESS"}}, []string{`localhost\SQLEXPRESS`}},
		{"other services ignored", fake{services: []string{"MSSQLFDLauncher", "SQLWriter", "SQLBrowser"}}, nil},
		{"Windows' internal databases left out", fake{instances: []string{"MICROSOFT##WID", "MSSQLSERVER"}, services: []string{"MSSQL$MICROSOFT##SSEE"}}, []string{"localhost"}},
		{"nothing installed but port 1433 answers (Linux)", fake{listening: true}, []string{"localhost"}},
		{"lookups failing", fake{err: errors.New("denied")}, nil},
		{"nothing", fake{}, nil},
	}
	for _, c := range cases {
		if got := Find(context.Background(), c.src); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestIsLocal(t *testing.T) {
	for _, s := range []string{"localhost", `localhost\SQLEXPRESS`, "LOCALHOST,1433", "127.0.0.1", ".", `.\SQLEXPRESS`, "(local)", "tcp:localhost,1433", `BRIDGE-01\SQLEXPRESS`, "bridge-01", "bridge-01.corp.local",
		"localhost:60002", "[::1]:60002", "::1", `localhost\MSSQLSERVER,60002`, `localhost:60002\MSSQLSERVER`, "SQL-01:60002", `sql-01\MSSQLSERVER`} {
		host := "BRIDGE-01"
		if strings.Contains(strings.ToLower(s), "sql-01") {
			host = "sql-01"
		}
		if !IsLocal(s, host) {
			t.Errorf("%q should be local", s)
		}
	}
	for _, s := range []string{"DELIA-PROD-01", `DELIA-PROD-01\SQLEXPRESS`, "10.0.0.5", "db.example.com", ""} {
		if IsLocal(s, "BRIDGE-01") {
			t.Errorf("%q should not be local", s)
		}
	}
}
