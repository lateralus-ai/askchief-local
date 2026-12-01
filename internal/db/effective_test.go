package db

import (
	"reflect"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/grants"
)

func TestCompare(t *testing.T) {
	sel := &config.Selection{Objects: []config.Grant{
		{Schema: "dbo", Name: "WO", Kind: "table", Read: true},
		{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"ID", "NAME"}},
		{Schema: "dbo", Name: "fnDUE", Kind: "function", Read: true},
	}}
	exact := &Effective{Perms: []grants.Perm{
		{Schema: "dbo", Object: "WO", Permission: "SELECT"},
		{Schema: "dbo", Object: "CREW", Column: "ID", Permission: "SELECT"},
		{Schema: "dbo", Object: "CREW", Column: "NAME", Permission: "SELECT"},
		{Schema: "dbo", Object: "fnDUE", Permission: "EXECUTE"},
	}}
	if r := Compare(sel, exact); !r.OK || len(r.Missing)+len(r.Extra) != 0 {
		t.Fatalf("exact: %+v", r)
	}
	drift := &Effective{
		Perms: []grants.Perm{
			{Schema: "dbo", Object: "WO", Permission: "SELECT"},
			{Schema: "dbo", Object: "CREW", Permission: "SELECT"}, // the whole table: covers the columns, but more
			{Schema: "dbo", Object: "MGSERV", Permission: "SELECT"},
			{Schema: "dbo", Object: "WO", Permission: "DELETE"},
		},
		Roles:        []string{"db_datareader"},
		DatabaseWide: []string{"SELECT"},
	}
	r := Compare(sel, drift)
	if r.OK {
		t.Fatal("drift must not be OK")
	}
	if !reflect.DeepEqual(r.Missing, []string{"dbo.fnDUE EXECUTE"}) {
		t.Errorf("missing: %v", r.Missing)
	}
	if !reflect.DeepEqual(r.Extra, []string{"dbo.CREW SELECT", "dbo.MGSERV SELECT", "dbo.WO DELETE"}) {
		t.Errorf("extra: %v", r.Extra)
	}
	if r := Compare(nil, &Effective{Sysadmin: true}); r.OK {
		t.Error("a sysadmin login is never OK")
	}
}

func TestRotationDue(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	c := config.Connection{CreatedLogin: true, PasswordRotatedAt: now.Add(-31 * 24 * time.Hour)}
	if !RotationDue(c, now) {
		t.Error("31 days: due")
	}
	c.PasswordRotatedAt = now.Add(-time.Hour)
	if RotationDue(c, now) {
		t.Error("an hour: not due")
	}
	if RotationDue(config.Connection{CreatedLogin: false}, now) {
		t.Error("a login the DBA made is never rotated by the bridge")
	}
	if RotationDue(config.Connection{CreatedLogin: true, Auth: "windows"}, now) {
		t.Error("Windows logins have no password")
	}
}

func TestNewPassword(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		p, err := NewPassword()
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != 40 || seen[p] {
			t.Fatalf("bad password %q", p)
		}
		for _, bad := range []string{"'", "]", "[", `"`, ";"} {
			if contains(p, bad) {
				t.Fatalf("password %q has %q", p, bad)
			}
		}
		seen[p] = true
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestLiteral(t *testing.T) {
	if got := literal("it's"); got != "N'it''s'" {
		t.Errorf("literal: %s", got)
	}
}
