// Package grants turns a configuration screen's selection into the exact
// GRANT and REVOKE statements for the bridge's database login: SELECT per
// table or per column, INSERT and UPDATE where Write is ticked (never DELETE),
// EXECUTE on ticked scalar functions, and REVOKE for everything else the login
// holds. No roles, no schema- or database-wide grants, no views.
package grants

import (
	"fmt"
	"sort"
	"strings"

	"github.com/lateralus-ai/askchief-local/internal/config"
)

// Perm is one permission on an object (or one column of it).
type Perm struct {
	Schema, Object string
	// Column is set for a column-level permission.
	Column string
	// Permission is SELECT, INSERT, UPDATE, DELETE, EXECUTE, … as SQL Server
	// names it.
	Permission string
	// Deny marks a DENY (current permissions only).
	Deny bool
}

func (p Perm) key() string {
	return strings.ToLower(p.Schema + "\x00" + p.Object + "\x00" + p.Column + "\x00" + p.Permission)
}

// Desired lists the permissions a selection grants.
func Desired(objects []config.Grant) []Perm {
	var out []Perm
	for _, g := range objects {
		if !g.Read {
			continue
		}
		switch g.Kind {
		case "function":
			out = append(out, Perm{Schema: g.Schema, Object: g.Name, Permission: "EXECUTE"})
			continue
		case "table_function":
			out = append(out, Perm{Schema: g.Schema, Object: g.Name, Permission: "SELECT"})
			continue
		}
		if len(g.Columns) == 0 {
			out = append(out, Perm{Schema: g.Schema, Object: g.Name, Permission: "SELECT"})
		} else {
			for _, c := range g.Columns {
				out = append(out, Perm{Schema: g.Schema, Object: g.Name, Column: c, Permission: "SELECT"})
			}
		}
		if g.Write {
			out = append(out,
				Perm{Schema: g.Schema, Object: g.Name, Permission: "INSERT"},
				Perm{Schema: g.Schema, Object: g.Name, Permission: "UPDATE"})
		}
	}
	return out
}

// Quote quotes an identifier as SQL Server's QUOTENAME does.
func Quote(s string) string { return "[" + strings.ReplaceAll(s, "]", "]]") + "]" }

// Script returns the statements that take the login from its current
// permissions to the desired ones: every REVOKE first, then every GRANT.
func Script(principal string, current, desired []Perm) []string {
	want := map[string]Perm{}
	for _, p := range desired {
		want[p.key()] = p
	}
	have := map[string]Perm{}
	for _, p := range current {
		if !p.Deny {
			have[p.key()] = p
		}
	}
	var revokes []Perm
	objectSelectRevoked := map[string]bool{}
	for _, p := range current {
		if _, ok := want[p.key()]; ok && !p.Deny {
			continue
		}
		revokes = append(revokes, p)
		if p.Column == "" && p.Permission == "SELECT" {
			objectSelectRevoked[strings.ToLower(p.Schema+"."+p.Object)] = true
		}
	}
	var grants []Perm
	for _, p := range desired {
		_, held := have[p.key()]
		// A table-level REVOKE SELECT also drops the table's column-level
		// SELECT, so those are granted again after it.
		regrant := p.Column != "" && objectSelectRevoked[strings.ToLower(p.Schema+"."+p.Object)]
		if !held || regrant || deniedNow(current, p) {
			grants = append(grants, p)
		}
	}
	out := statements("REVOKE", "FROM", principal, revokes)
	return append(out, statements("GRANT", "TO", principal, grants)...)
}

func deniedNow(current []Perm, p Perm) bool {
	for _, c := range current {
		if c.Deny && c.key() == p.key() {
			return true
		}
	}
	return false
}

// statements groups permissions into one statement per object and
// permission, with the columns listed for column-level ones.
func statements(verb, prep, principal string, perms []Perm) []string {
	type group struct {
		schema, object, perm string
		columns              []string
		whole                bool
	}
	groups := map[string]*group{}
	var order []string
	for _, p := range perms {
		k := strings.ToLower(p.Schema + "\x00" + p.Object + "\x00" + p.Permission)
		if p.Column == "" {
			k += "\x00*"
		}
		g, ok := groups[k]
		if !ok {
			g = &group{schema: p.Schema, object: p.Object, perm: p.Permission, whole: p.Column == ""}
			groups[k] = g
			order = append(order, k)
		}
		if p.Column != "" {
			g.columns = append(g.columns, p.Column)
		}
	}
	sort.Strings(order)
	out := make([]string, 0, len(order))
	for _, k := range order {
		g := groups[k]
		target := Quote(g.schema) + "." + Quote(g.object)
		perm := g.perm
		if !g.whole {
			sort.Strings(g.columns)
			cols := make([]string, len(g.columns))
			for i, c := range g.columns {
				cols[i] = Quote(c)
			}
			perm += " (" + strings.Join(cols, ", ") + ")"
		}
		out = append(out, fmt.Sprintf("%s %s ON OBJECT::%s %s %s;", verb, perm, target, prep, Quote(principal)))
	}
	return out
}

// Removal returns the statements that take one database's access away from
// the bridge: in each database its selection reaches (its own first, then
// any other database it was granted on, by name), every permission granted
// REVOKEd, and the login's user dropped there when dropUser; the login
// itself last when dropLogin. A user or login already gone is no error.
func Removal(database, user, login string, objects []config.Grant, dropUser, dropLogin bool) []string {
	byDB := map[string][]config.Grant{database: nil}
	for _, g := range objects {
		d := g.Database
		if d == "" {
			d = database
		}
		byDB[d] = append(byDB[d], g)
	}
	var others []string
	for d := range byDB {
		if d != database {
			others = append(others, d)
		}
	}
	sort.Strings(others)
	var out []string
	for _, d := range append([]string{database}, others...) {
		out = append(out, "USE "+Quote(d)+";")
		out = append(out, statements("REVOKE", "FROM", user, Desired(byDB[d]))...)
		if dropUser {
			out = append(out, fmt.Sprintf("IF DATABASE_PRINCIPAL_ID(%s) IS NOT NULL DROP USER %s;", nLiteral(user), Quote(user)))
		}
	}
	if dropLogin {
		out = append(out, fmt.Sprintf("IF SUSER_ID(%s) IS NOT NULL DROP LOGIN %s;", nLiteral(login), Quote(login)))
	}
	return out
}

func nLiteral(s string) string { return "N'" + strings.ReplaceAll(s, "'", "''") + "'" }
