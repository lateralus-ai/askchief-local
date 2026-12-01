package configure

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/grants"
)

// Changes is what applying a connection's choices does to the SQL Server,
// as the review screen lists it before asking for confirmation.
type Changes struct {
	Server, Database, Login, User string
	// CreateLogin, CreateUser: the login and its user in the database are
	// created (they don't exist yet).
	CreateLogin, CreateUser bool
	// ResetPassword: the existing SQL login gets a new random password.
	ResetPassword bool
	// Windows: the login is a Windows account (no password).
	Windows bool
	// Tables read (Partial of them limited to some columns), Functions
	// executed, Writable tables (INSERT/UPDATE).
	Tables, Partial, Functions, Writable int
	// Grants and Revokes count the statements.
	Grants, Revokes int
	// Statements is the exact SQL (without the login's password).
	Statements []string
	// FirstTime: the login holds no permissions in the database yet.
	FirstTime bool
}

// None reports that applying changes nothing.
func (c *Changes) None() bool {
	return !c.CreateLogin && !c.CreateUser && !c.ResetPassword && len(c.Statements) == 0
}

// Changes describes what Apply would do for these choices.
func (s *Session) Changes(d Draft, choices []Choice) (*Changes, error) {
	if err := d.normalize(); err != nil {
		return nil, err
	}
	in, err := s.inspection(d.Name)
	if err != nil {
		return nil, err
	}
	objs, err := ToGrants(in.inv, choices)
	if err != nil {
		return nil, err
	}
	c := &Changes{Server: d.Server, Database: d.Database, Login: d.Login, User: in.user, Windows: d.Auth == "windows"}
	for _, o := range objs {
		switch o.Kind {
		case "function":
			c.Functions++
		default:
			c.Tables++
			if len(o.Columns) > 0 {
				c.Partial++
			}
			if o.Write {
				c.Writable++
			}
		}
	}
	if !in.adminRan {
		return c, nil
	}
	c.CreateLogin = d.Mode == "create" && !in.loginExists
	c.ResetPassword = d.Mode == "create" && d.Auth == "sql" && in.loginExists && s.sharedLogin(d) == nil
	c.CreateUser = !in.userExists
	c.FirstTime = len(in.current) == 0
	c.Statements = grants.Script(in.user, in.current, grants.Desired(objs))
	for _, st := range c.Statements {
		if strings.HasPrefix(st, "REVOKE") {
			c.Revokes++
		} else {
			c.Grants++
		}
	}
	return c, nil
}

// DBAScript is the commented SQL the DBA path saves: create the bridge's
// login (with a password the DBA chooses) and its user in the database, and
// grant exactly the chosen objects. It changes nothing by itself.
func (s *Session) DBAScript(d Draft, choices []Choice, now time.Time) (string, error) {
	if err := d.normalize(); err != nil {
		return "", err
	}
	if d.Mode != "dba" {
		return "", errors.New("the script is for the DBA path")
	}
	in, err := s.inspection(d.Name)
	if err != nil {
		return "", err
	}
	objs, err := ToGrants(in.inv, choices)
	if err != nil {
		return "", err
	}
	login := grants.Quote(d.Login)
	var b strings.Builder
	fmt.Fprintf(&b, "-- Ask Chief bridge: access for database %s on %s\n", d.Database, d.Server)
	fmt.Fprintf(&b, "-- Written by askchief-bridge configure on %s. Review it, then run it as an administrator.\n", now.UTC().Format("2006-01-02 15:04 UTC"))
	b.WriteString("-- It creates one login and its user, and grants read access to the tables chosen\n")
	b.WriteString("-- on the setup screen. Nothing else: no roles, no other databases, no data changed.\n\n")
	if d.Auth == "windows" {
		b.WriteString("-- 1. The login: the Windows account the bridge runs as.\n")
		fmt.Fprintf(&b, "CREATE LOGIN %s FROM WINDOWS WITH DEFAULT_DATABASE = %s;\nGO\n\n", login, grants.Quote(d.Database))
	} else {
		b.WriteString("-- 1. The login. Choose a strong password; you'll type it on the setup screen next.\n")
		fmt.Fprintf(&b, "CREATE LOGIN %s WITH PASSWORD = N'<choose a password>', CHECK_POLICY = ON, CHECK_EXPIRATION = OFF, DEFAULT_DATABASE = %s;\nGO\n\n", login, grants.Quote(d.Database))
	}
	fmt.Fprintf(&b, "-- 2. Its user in %s.\nUSE %s;\nGO\nCREATE USER %s FOR LOGIN %s;\nGO\n\n", d.Database, grants.Quote(d.Database), login, login)
	b.WriteString("-- 3. What it may read (and, where ticked, write). Nothing else is granted.\n")
	for _, st := range grants.Script(d.Login, nil, grants.Desired(objs)) {
		b.WriteString(st + "\n")
	}
	b.WriteString("GO\n\n-- To undo: DROP USER " + login + "; then DROP LOGIN " + login + ";\n")
	return b.String(), nil
}
