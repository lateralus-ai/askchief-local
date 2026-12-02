package grants

import (
	"reflect"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

func TestQuote(t *testing.T) {
	cases := map[string]string{"PLWO": "[PLWO]", "a]b": "[a]]b]", "x y": "[x y]", "]": "[]]]", "": "[]"}
	for in, want := range cases {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDesired(t *testing.T) {
	got := Desired([]config.Grant{
		{Schema: "dbo", Name: "T", Kind: "table", Read: true},
		{Schema: "dbo", Name: "P", Kind: "table", Read: true, Columns: []string{"a", "b"}},
		{Schema: "dbo", Name: "W", Kind: "table", Read: true, Write: true},
		{Schema: "dbo", Name: "Off", Kind: "table", Read: false, Write: true},
		{Schema: "dbo", Name: "fn", Kind: "function", Read: true},
		{Schema: "dbo", Name: "tvf", Kind: "table_function", Read: true},
	})
	want := []Perm{
		{Schema: "dbo", Object: "T", Permission: "SELECT"},
		{Schema: "dbo", Object: "P", Column: "a", Permission: "SELECT"},
		{Schema: "dbo", Object: "P", Column: "b", Permission: "SELECT"},
		{Schema: "dbo", Object: "W", Permission: "SELECT"},
		{Schema: "dbo", Object: "W", Permission: "INSERT"},
		{Schema: "dbo", Object: "W", Permission: "UPDATE"},
		{Schema: "dbo", Object: "fn", Permission: "EXECUTE"},
		{Schema: "dbo", Object: "tvf", Permission: "SELECT"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Desired:\n got %v\nwant %v", got, want)
	}
	for _, p := range got {
		if p.Permission == "DELETE" {
			t.Fatal("DELETE is never granted")
		}
	}
}

func TestScript(t *testing.T) {
	sel := func(g ...config.Grant) []Perm { return Desired(g) }
	tbl := func(name string) config.Grant {
		return config.Grant{Schema: "dbo", Name: name, Kind: "table", Read: true}
	}
	cases := []struct {
		name             string
		current, desired []Perm
		want             []string
	}{
		{
			name:    "fresh login: grants only",
			desired: sel(tbl("A"), tbl("B")),
			want: []string{
				"GRANT SELECT ON OBJECT::[dbo].[A] TO [askchief];",
				"GRANT SELECT ON OBJECT::[dbo].[B] TO [askchief];",
			},
		},
		{
			name:    "already granted: nothing",
			current: []Perm{{Schema: "dbo", Object: "A", Permission: "SELECT"}},
			desired: sel(tbl("A")),
			want:    []string{},
		},
		{
			name:    "unticked: revoked",
			current: []Perm{{Schema: "dbo", Object: "A", Permission: "SELECT"}, {Schema: "dbo", Object: "MGSERV", Permission: "SELECT"}},
			desired: sel(tbl("A")),
			want:    []string{"REVOKE SELECT ON OBJECT::[dbo].[MGSERV] FROM [askchief];"},
		},
		{
			name:    "columns, grouped and sorted",
			desired: sel(config.Grant{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"RANK", "ID", "NAME"}}),
			want:    []string{"GRANT SELECT ([ID], [NAME], [RANK]) ON OBJECT::[dbo].[CREW] TO [askchief];"},
		},
		{
			name:    "whole table narrowed to columns: revoke, then the columns",
			current: []Perm{{Schema: "dbo", Object: "CREW", Permission: "SELECT"}},
			desired: sel(config.Grant{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"ID"}}),
			want: []string{
				"REVOKE SELECT ON OBJECT::[dbo].[CREW] FROM [askchief];",
				"GRANT SELECT ([ID]) ON OBJECT::[dbo].[CREW] TO [askchief];",
			},
		},
		{
			name: "a kept column is granted again after a table-level revoke",
			current: []Perm{
				{Schema: "dbo", Object: "CREW", Permission: "SELECT"},
				{Schema: "dbo", Object: "CREW", Column: "ID", Permission: "SELECT"},
			},
			desired: sel(config.Grant{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"ID"}}),
			want: []string{
				"REVOKE SELECT ON OBJECT::[dbo].[CREW] FROM [askchief];",
				"GRANT SELECT ([ID]) ON OBJECT::[dbo].[CREW] TO [askchief];",
			},
		},
		{
			name: "a column unticked: column revoke",
			current: []Perm{
				{Schema: "dbo", Object: "CREW", Column: "ID", Permission: "SELECT"},
				{Schema: "dbo", Object: "CREW", Column: "PASSPORT", Permission: "SELECT"},
			},
			desired: sel(config.Grant{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"ID"}}),
			want:    []string{"REVOKE SELECT ([PASSPORT]) ON OBJECT::[dbo].[CREW] FROM [askchief];"},
		},
		{
			name:    "write: insert and update, never delete; a held delete is revoked",
			current: []Perm{{Schema: "dbo", Object: "W", Permission: "DELETE"}},
			desired: sel(config.Grant{Schema: "dbo", Name: "W", Kind: "table", Read: true, Write: true}),
			want: []string{
				"REVOKE DELETE ON OBJECT::[dbo].[W] FROM [askchief];",
				"GRANT INSERT ON OBJECT::[dbo].[W] TO [askchief];",
				"GRANT SELECT ON OBJECT::[dbo].[W] TO [askchief];",
				"GRANT UPDATE ON OBJECT::[dbo].[W] TO [askchief];",
			},
		},
		{
			name:    "a deny on a ticked object is revoked, then granted",
			current: []Perm{{Schema: "dbo", Object: "A", Permission: "SELECT", Deny: true}},
			desired: sel(tbl("A")),
			want: []string{
				"REVOKE SELECT ON OBJECT::[dbo].[A] FROM [askchief];",
				"GRANT SELECT ON OBJECT::[dbo].[A] TO [askchief];",
			},
		},
		{
			name:    "functions: EXECUTE for scalar, SELECT for table-valued",
			desired: sel(config.Grant{Schema: "dbo", Name: "fnDUE", Kind: "function", Read: true}, config.Grant{Schema: "dbo", Name: "tvf", Kind: "table_function", Read: true}),
			want: []string{
				"GRANT EXECUTE ON OBJECT::[dbo].[fnDUE] TO [askchief];",
				"GRANT SELECT ON OBJECT::[dbo].[tvf] TO [askchief];",
			},
		},
		{
			name:    "names with brackets and spaces are quoted",
			desired: sel(config.Grant{Schema: "my schema", Name: "odd]name", Kind: "table", Read: true, Columns: []string{"a]b"}}),
			want:    []string{"GRANT SELECT ([a]]b]) ON OBJECT::[my schema].[odd]]name] TO [askchief];"},
		},
		{
			name:    "matching is case-insensitive, as SQL Server's default collation",
			current: []Perm{{Schema: "DBO", Object: "plwo", Permission: "SELECT"}},
			desired: sel(tbl("PLWO")),
			want:    []string{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Script("askchief", c.current, c.desired)
			if got == nil {
				got = []string{}
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("Script:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(c.want, "\n     "))
			}
		})
	}
}

func TestScriptRevokesComeFirst(t *testing.T) {
	got := Script("u",
		[]Perm{{Schema: "dbo", Object: "Z", Permission: "SELECT"}},
		Desired([]config.Grant{{Schema: "dbo", Name: "A", Kind: "table", Read: true}}))
	if len(got) != 2 || !strings.HasPrefix(got[0], "REVOKE") || !strings.HasPrefix(got[1], "GRANT") {
		t.Fatalf("got %v", got)
	}
}

// Removing one database: what was granted is revoked in each database it
// reaches, the login's user dropped there, and the login last; with the
// login shared by another database on the server, only this database's
// user and grants.
func TestRemovalRevokesThenDrops(t *testing.T) {
	objects := []config.Grant{
		{Schema: "dbo", Name: "PLWO", Kind: "table", Read: true},
		{Schema: "dbo", Name: "CWCREW", Kind: "table", Read: true, Columns: []string{"ID", "LAST_NAME"}},
		{Schema: "dbo", Name: "fnDue", Kind: "function", Read: true},
		{Database: "BDEMO_FILES", Schema: "dbo", Name: "FILES", Kind: "table", Read: true},
	}
	got := Removal("BDEMO", "askchief", "askchief", objects, true, true)
	want := []string{
		"USE [BDEMO];",
		"REVOKE SELECT ([ID], [LAST_NAME]) ON OBJECT::[dbo].[CWCREW] FROM [askchief];",
		"REVOKE EXECUTE ON OBJECT::[dbo].[fnDue] FROM [askchief];",
		"REVOKE SELECT ON OBJECT::[dbo].[PLWO] FROM [askchief];",
		"IF DATABASE_PRINCIPAL_ID(N'askchief') IS NOT NULL DROP USER [askchief];",
		"USE [BDEMO_FILES];",
		"REVOKE SELECT ON OBJECT::[dbo].[FILES] FROM [askchief];",
		"IF DATABASE_PRINCIPAL_ID(N'askchief') IS NOT NULL DROP USER [askchief];",
		"IF SUSER_ID(N'askchief') IS NOT NULL DROP LOGIN [askchief];",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
	shared := Removal("BDEMO", "askchief", "askchief", objects[:1], true, false)
	if strings.Contains(strings.Join(shared, "\n"), "DROP LOGIN") || !strings.Contains(strings.Join(shared, "\n"), "DROP USER") {
		t.Fatalf("shared login:\n%s", strings.Join(shared, "\n"))
	}
	notOurs := Removal("BDEMO", "reader", "reader", objects[:1], false, false)
	if strings.Contains(strings.Join(notOurs, "\n"), "DROP") {
		t.Fatalf("dropped a login the setup didn't make:\n%s", strings.Join(notOurs, "\n"))
	}
	win := Removal("BDEMO", `NT SERVICE\askchief-bridge`, `NT SERVICE\askchief-bridge`, objects[:1], true, true)
	if !strings.Contains(strings.Join(win, "\n"), `DROP LOGIN [NT SERVICE\askchief-bridge];`) {
		t.Fatalf("Windows sign-in:\n%s", strings.Join(win, "\n"))
	}
	quoted := Removal("B]D", "o'brien", "o'brien", nil, true, true)
	if !strings.Contains(strings.Join(quoted, "\n"), "N'o''brien'") || !strings.Contains(quoted[0], "[B]]D]") {
		t.Fatalf("quoting:\n%s", strings.Join(quoted, "\n"))
	}
}
