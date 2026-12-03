package configure

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/grants"
)

// A product may keep some of its objects in another database on the same
// server (Benefit's attached files are in BSTORAGE, beside its ERP database).
// Those objects are listed among the connection's, under their module, and
// granted to the login's own user in that database: each database gets only
// its own grants.

// otherDB is what an administrator's inspection found in one other database.
type otherDB struct {
	name       string
	user       string
	userExists bool
	// current are the user's permissions there on the catalog's objects.
	current []grants.Perm
}

// inspectOthers lists, in each other database the product names, the objects
// the catalog proposes there, and (with an administrator) the login's user
// and its permissions on them. A database that can't be opened is left out.
func (s *Session) inspectOthers(ctx context.Context, d Draft, prod *catalog.Product, login string) ([]db.Object, map[string]*otherDB) {
	if prod == nil {
		return nil, nil
	}
	var objs []db.Object
	others := map[string]*otherDB{}
	for _, name := range prod.OtherDatabases() {
		if strings.EqualFold(name, d.Database) {
			continue
		}
		wanted := map[string]bool{}
		for _, o := range prod.Objects {
			if strings.EqualFold(o.Database, name) {
				wanted[strings.ToLower(o.SchemaOrDefault()+"."+o.Name)] = true
			}
		}
		d2 := d
		d2.Database = name
		a, err := s.open(ctx, &d2)
		if err != nil {
			s.logf("configure: database %s left out: %v", name, err)
			continue
		}
		inv, err := a.Inventory(ctx)
		if err != nil {
			a.Close()
			s.logf("configure: database %s left out: %v", name, err)
			continue
		}
		found := false
		for _, o := range inv {
			if wanted[strings.ToLower(o.Key())] {
				o.Database = name
				objs = append(objs, o)
				found = true
			}
		}
		if !found {
			a.Close()
			continue
		}
		od := &otherDB{name: name, user: login}
		if d.hasAdmin() {
			if u, err := a.UserFor(ctx, login); err == nil {
				od.user, od.userExists = u, true
				if cur, err := a.Permissions(ctx, u); err == nil {
					for _, p := range cur {
						if wanted[strings.ToLower(p.Schema+"."+p.Object)] {
							od.current = append(od.current, p)
						}
					}
				}
			}
		}
		a.Close()
		others[strings.ToLower(name)] = od
	}
	return objs, others
}

// splitByDatabase separates a selection's grants into the connection's own
// database's and each other database's (keyed lowercase), each without its
// database name, as grants.Desired takes them.
func splitByDatabase(objs []config.Grant) (own []config.Grant, other map[string][]config.Grant, names map[string]string) {
	other, names = map[string][]config.Grant{}, map[string]string{}
	for _, g := range objs {
		if g.Database == "" {
			own = append(own, g)
			continue
		}
		k := strings.ToLower(g.Database)
		names[k] = g.Database
		g.Database = ""
		other[k] = append(other[k], g)
	}
	return own, other, names
}

// otherScripts are the statements for each other database inspected: the
// grants chosen there, and revokes of what the user holds there and wasn't
// chosen. Sorted by database.
type otherScript struct {
	db         *otherDB
	name       string
	statements []string
	tables     int
}

func (in *inspection) otherScripts(objs []config.Grant) []otherScript {
	_, other, names := splitByDatabase(objs)
	var out []otherScript
	for k, od := range in.others {
		name := od.name
		if n, ok := names[k]; ok {
			name = n
		}
		st := grants.Script(od.user, od.current, grants.Desired(other[k]))
		if len(st) == 0 && len(other[k]) == 0 {
			continue
		}
		out = append(out, otherScript{db: od, name: name, statements: st, tables: len(other[k])})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].name) < strings.ToLower(out[j].name) })
	return out
}

// applyOthers makes the user in each other database where something is
// granted (the login exists by now) and applies its statements; it returns
// them, each database's after a USE line, for the result.
func (s *Session) applyOthers(ctx context.Context, d Draft, in *inspection, objs []config.Grant, password string) ([]string, error) {
	var shown []string
	for _, ot := range in.otherScripts(objs) {
		d2 := d
		d2.Database = ot.name
		a, err := s.open(ctx, &d2)
		if err != nil {
			return shown, err
		}
		if ot.tables > 0 && !ot.db.userExists {
			if _, err := a.EnsureLogin(ctx, d.Login, password, d.Auth == "windows", true); err != nil {
				a.Close()
				return shown, err
			}
			if ot.db.user, err = a.UserFor(ctx, d.Login); err != nil {
				a.Close()
				return shown, err
			}
			ot.db.userExists = true
			// The user is new: nothing to revoke there; grant to its real name.
			_, other, _ := splitByDatabase(objs)
			ot.statements = grants.Script(ot.db.user, nil, grants.Desired(other[strings.ToLower(ot.name)]))
		}
		err = a.Apply(ctx, ot.statements)
		a.Close()
		if err != nil {
			return shown, err
		}
		shown = append(shown, shownFor(ot.name, ot.statements)...)
	}
	return shown, nil
}

// shownFor is a database's applied statements for the result, after a USE
// line. A database whose grants already matched shows nothing: no USE line
// alone, which the result would count as a change the review never listed.
func shownFor(database string, statements []string) []string {
	if len(statements) == 0 {
		return nil
	}
	return append([]string{"USE " + grants.Quote(database) + ";"}, statements...)
}

func (s *Session) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Warn(strings.TrimSpace(fmt.Sprintf(format, args...)))
	}
}
