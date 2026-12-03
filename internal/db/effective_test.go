package db

import (
	"errors"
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

func lostSel() *config.Selection {
	return &config.Selection{
		AppliedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Objects: []config.Grant{
			{Schema: "dbo", Name: "WO", Kind: "table", Read: true},
			{Schema: "dbo", Name: "HLP_WORK_001", Kind: "table", Read: true},
			{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"ID"}},
			{Database: "DOCS", Schema: "dbo", Name: "FILES", Kind: "table", Read: true},
		},
		Files: &config.Files{Database: "DOCS", Schema: "dbo", Table: "FILES", KeyColumn: "K", DataColumn: "D"},
	}
}

func TestCheckRemovesAnObjectTheLoginCanNoLongerRead(t *testing.T) {
	sel := lostSel()
	eff := &Effective{Perms: []grants.Perm{
		{Schema: "dbo", Object: "WO", Permission: "SELECT"},
		{Schema: "dbo", Object: "CREW", Column: "ID", Permission: "SELECT"},
	}}
	var saved []config.Grant
	var from *config.Selection
	r, kept := Check(sel, eff, nil, nil, func(f *config.Selection, lost []config.Grant) error {
		from, saved = f, lost
		return nil
	})
	if !r.OK || len(r.Missing) != 0 {
		t.Fatalf("after the removal the check passes: %+v", r)
	}
	if from != sel || len(saved) != 1 || saved[0].Name != "HLP_WORK_001" {
		t.Fatalf("saved %v from %p", saved, from)
	}
	if len(r.Removed) != 1 || r.Removed[0].Object != "dbo.HLP_WORK_001" || r.Removed[0].Reason != ReasonGrantLost || r.Removed[0].At.IsZero() {
		t.Fatalf("removed: %+v", r.Removed)
	}
	if len(kept.Objects) != 3 || kept.Files == nil || !kept.AppliedAt.Equal(sel.AppliedAt) {
		t.Fatalf("kept: %+v", kept)
	}
	if len(sel.Objects) != 4 {
		t.Fatal("the selection read from is left as it was")
	}
}

func TestCheckRemovesNothingWhenTheReadFailed(t *testing.T) {
	called := false
	r, kept := Check(lostSel(), nil, nil, errors.New("login failed"), func(*config.Selection, []config.Grant) error {
		called = true
		return nil
	})
	if called || r.Error == "" || r.OK || len(r.Removed) != 0 || len(kept.Objects) != 4 {
		t.Fatalf("a failed read removes nothing: %+v", r)
	}
}

func TestCheckRemovesNothingWhenEverythingIsGone(t *testing.T) {
	called := false
	save := func(*config.Selection, []config.Grant) error { called = true; return nil }
	more := []string{"DOCS.dbo.FILES SELECT"}
	r, kept := Check(lostSel(), &Effective{}, more, nil, save)
	if called || r.OK || len(r.Removed) != 0 || len(kept.Objects) != 4 {
		t.Fatalf("an empty read fails the check, removing nothing: %+v", r)
	}
	if len(r.Missing) == 0 {
		t.Fatal("it says what is missing")
	}
}

func TestCheckKeepsTheObjectWhenTheSaveFails(t *testing.T) {
	eff := &Effective{Perms: []grants.Perm{{Schema: "dbo", Object: "WO", Permission: "SELECT"},
		{Schema: "dbo", Object: "CREW", Column: "ID", Permission: "SELECT"}}}
	r, kept := Check(lostSel(), eff, nil, nil, func(*config.Selection, []config.Grant) error { return errors.New("locked") })
	if r.OK || len(r.Removed) != 0 || len(kept.Objects) != 4 {
		t.Fatalf("unsaved, nothing is removed: %+v", r)
	}
	if !reflect.DeepEqual(r.Missing, []string{"dbo.HLP_WORK_001 SELECT"}) {
		t.Fatalf("missing: %v", r.Missing)
	}
}

func TestLostLeavesPartlyReadableAndColumnObjects(t *testing.T) {
	sel := lostSel()
	// CREW readable by one column of two: a drift, not lost. The other
	// database's file table refused: lost, and the file table goes with it.
	sel.Objects[2].Columns = []string{"ID", "NAME"}
	eff := &Effective{Perms: []grants.Perm{
		{Schema: "dbo", Object: "WO", Permission: "SELECT"},
		{Schema: "dbo", Object: "HLP_WORK_001", Permission: "SELECT"},
		{Schema: "dbo", Object: "CREW", Column: "ID", Permission: "SELECT"},
	}}
	lost := Lost(sel, eff, []string{"DOCS.dbo.FILES SELECT"})
	if len(lost) != 1 || lost[0].Key() != "DOCS.dbo.FILES" {
		t.Fatalf("lost: %v", lost)
	}
	kept := Without(sel, lost)
	if kept.Files != nil || len(kept.Objects) != 3 {
		t.Fatalf("kept: %+v", kept)
	}
	r, _ := Check(sel, eff, []string{"DOCS.dbo.FILES SELECT"}, nil, func(*config.Selection, []config.Grant) error { return nil })
	if !reflect.DeepEqual(r.Missing, []string{"dbo.CREW(NAME) SELECT"}) || r.OK {
		t.Fatalf("the column drift still fails the check: %+v", r)
	}
}

func TestCheckWithoutASaveRemovesNothing(t *testing.T) {
	eff := &Effective{Perms: []grants.Perm{{Schema: "dbo", Object: "WO", Permission: "SELECT"}}}
	r, kept := Check(lostSel(), eff, nil, nil, nil)
	if len(r.Removed) != 0 || len(kept.Objects) != 4 || r.OK {
		t.Fatalf("%+v", r)
	}
}
