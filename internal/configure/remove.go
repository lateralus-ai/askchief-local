package configure

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/grants"
	"github.com/lateralus-ai/askchief-local/internal/sqladdr"
)

// Removal is what removing one database from the bridge does on its SQL
// Server: the permissions the setup granted revoked; the login's user
// dropped when the setup made it (or it is the Windows sign-in's); the
// login itself dropped too, unless another database on the same server
// still signs in with it (Shared).
type Removal struct {
	Name, Server, Database string
	// Login is the bridge's login there, User its database user.
	Login, User string
	// Granted is how many tables and functions were granted.
	Granted             int
	DropUser, DropLogin bool
	Shared              bool
	// Statements are the SQL, for an administrator or a DBA to run.
	Statements []string
}

// loginOf is the login a connection signs in with.
func loginOf(c config.Connection) string {
	if c.Auth == "windows" {
		return WindowsServiceAccount
	}
	return c.User
}

// Removal plans removing the database named name, from the saved settings
// alone (no server needed: the same SQL goes to a DBA).
func (s *Session) Removal(name string) (*Removal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c *config.Connection
	for i := range s.Cfg.Connections {
		if strings.EqualFold(s.Cfg.Connections[i].Name, name) {
			c = &s.Cfg.Connections[i]
		}
	}
	if c == nil {
		return nil, fmt.Errorf("no database %q", name)
	}
	login := loginOf(*c)
	r := &Removal{Name: c.Name, Server: c.Server, Database: c.Database, Login: login, User: login,
		DropUser: c.CreatedLogin || c.Auth == "windows"}
	for _, o := range s.Cfg.Connections {
		if o.Name != c.Name && sqladdr.SameServer(o.Server, o.Port, c.Server, c.Port, config.ThisMachine()) && strings.EqualFold(loginOf(o), login) {
			r.Shared = true
		}
	}
	r.DropLogin = r.DropUser && !r.Shared
	var objects []config.Grant
	if c.Selection != nil {
		objects = c.Selection.Objects
	}
	r.Granted = len(objects)
	r.Statements = grants.Removal(c.Database, r.User, login, objects, r.DropUser, r.DropLogin)
	return r, nil
}

// RemoveDatabase makes the removal on the SQL Server, signed in as an
// administrator (adminUser empty: the Windows account running this), then
// forgets the database.
func (s *Session) RemoveDatabase(ctx context.Context, name, adminUser, adminPass string) (*Removal, error) {
	r, err := s.Removal(name)
	if err != nil {
		return nil, err
	}
	var c config.Connection
	s.mu.Lock()
	for _, o := range s.Cfg.Connections {
		if o.Name == r.Name {
			c = o
		}
	}
	s.mu.Unlock()
	admin := c
	admin.Auth = "sql"
	if strings.TrimSpace(adminUser) == "" {
		admin.Auth = "windows"
	}
	run := s.RunRemoval
	if run == nil {
		run = runRemoval
	}
	if err := run(ctx, admin, adminUser, adminPass, r.Login, r.Statements); err != nil {
		return nil, fmt.Errorf("removing the bridge's access to %s on %s (the settings are unchanged): %w", c.Database, c.Server, err)
	}
	return r, s.Forget(name)
}

func runRemoval(ctx context.Context, admin config.Connection, adminUser, adminPass, login string, statements []string) error {
	a, err := db.OpenAdmin(ctx, admin, adminUser, adminPass)
	if err != nil {
		return fmt.Errorf("signing in to %s as an administrator: %w", admin.Server, err)
	}
	defer a.Close()
	return a.Remove(ctx, login, statements)
}

// OwnLogin reports whether the connection's login is the bridge's own: one
// the setup created, or the Windows sign-in's (the service's account,
// WindowsServiceAccount). Removing the bridge removes those; any other
// login is its owner's, and is left alone.
func OwnLogin(c config.Connection) bool { return c.CreatedLogin || c.Auth == "windows" }

// LoginRemoval is one database's part of removing the bridge's logins:
// what was (or would have been) removed, and why it failed if it did.
type LoginRemoval struct {
	Removal *Removal
	Err     error
}

// RemoveLogins removes the bridge's own logins (OwnLogin) from its SQL
// Servers, database by database, each as "Remove this database" does
// (RemoveDatabase): its grants revoked, its user dropped, and its login
// dropped once no database left in the settings signs in with it, so a
// login shared by several databases goes with the last of them. admin is
// the administrator's sign-in for a server (user empty: this Windows
// account). Each database removed is forgotten; one that fails stays (its
// login, if shared, then stays too) and the others go on. Databases with
// another login are left as they are.
//
// It is the one way the bridge's logins are removed: "Remove the bridge"
// and `uninstall --database`.
func (s *Session) RemoveLogins(ctx context.Context, admin func(server string) (user, pass string)) []LoginRemoval {
	var names []string
	s.mu.Lock()
	for _, c := range s.Cfg.Connections {
		if OwnLogin(c) {
			names = append(names, c.Name)
		}
	}
	s.mu.Unlock()
	var out []LoginRemoval
	for _, name := range names {
		r, err := s.Removal(name)
		if err != nil {
			out = append(out, LoginRemoval{Removal: &Removal{Name: name}, Err: err})
			continue
		}
		user, pass := admin(r.Server)
		if done, err := s.RemoveDatabase(ctx, name, user, pass); err != nil {
			out = append(out, LoginRemoval{Removal: r, Err: err})
		} else {
			out = append(out, LoginRemoval{Removal: done})
		}
	}
	return out
}

// Forget removes the database from the bridge's settings: Ask Chief stops
// reading it once the bridge starts again.
func (s *Session) Forget(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.Cfg.Connections[:0:0]
	found := false
	for _, c := range s.Cfg.Connections {
		if strings.EqualFold(c.Name, name) {
			found = true
			continue
		}
		kept = append(kept, c)
	}
	if !found {
		return fmt.Errorf("no database %q", name)
	}
	s.Cfg.Connections = kept
	return s.Cfg.Save(s.Path)
}

// RotateSoon makes the login's password due for its rotation, so the
// running bridge rotates it (the same rotation as every 30 days) as soon as
// it starts again; only a login the setup created has one.
func (s *Session) RotateSoon(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// From the file as it is now: the password state is one unit, and the
	// running bridge may have rotated it since this screen read it.
	return s.Cfg.Update(s.Path, func(cfg *config.Config) error {
		k := cfg.Index(name)
		if k < 0 {
			return fmt.Errorf("no database %q", name)
		}
		c := &cfg.Connections[k]
		if !c.CreatedLogin || c.Auth == "windows" {
			return fmt.Errorf("%s's login isn't one the setup created: its password is its owner's", c.Name)
		}
		c.PasswordRotatedAt = time.Time{}
		return nil
	})
}
