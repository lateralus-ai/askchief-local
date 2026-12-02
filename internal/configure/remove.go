package configure

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/grants"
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
		if o.Name != c.Name && strings.EqualFold(o.Server, c.Server) && strings.EqualFold(loginOf(o), login) {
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
	for _, o := range s.Cfg.Connections {
		if o.Name == r.Name {
			c = o
		}
	}
	admin := c
	admin.Auth = "sql"
	if strings.TrimSpace(adminUser) == "" {
		admin.Auth = "windows"
	}
	a, err := db.OpenAdmin(ctx, admin, adminUser, adminPass)
	if err != nil {
		return nil, fmt.Errorf("signing in to %s as an administrator: %w", c.Server, err)
	}
	defer a.Close()
	if err := a.Remove(ctx, r.Login, r.Statements); err != nil {
		return nil, fmt.Errorf("removing the bridge's access to %s (the settings are unchanged): %w", c.Database, err)
	}
	return r, s.Forget(name)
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
