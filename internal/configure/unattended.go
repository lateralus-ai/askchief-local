package configure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// SelectionFile is the unattended form of the screen (--selection file.json):
// the same connections and choices, for scripted installs and re-runs.
// Administrator passwords are never in the file: each names an environment
// variable holding it.
type SelectionFile struct {
	Connections []FileConnection `json:"connections"`
}

// FileConnection is one connection of a selection file.
type FileConnection struct {
	Draft
	// AdminPasswordEnv and LoginPasswordEnv name environment variables.
	AdminPasswordEnv string `json:"admin_password_env,omitempty"`
	LoginPasswordEnv string `json:"login_password_env,omitempty"`
	// Objects is "detected" (the screen's proposal: the detected product's
	// tables the first time, the saved choices afterwards) or a list.
	Objects json.RawMessage `json:"objects"`
}

// RunUnattended applies a selection file and reports what it did to out.
func RunUnattended(ctx context.Context, s *Session, path string, out io.Writer) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var f SelectionFile
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if f.Draft().AdminPassword != "" || f.Draft().LoginPassword != "" {
		return errors.New("passwords may not be written in the selection file; name an environment variable (admin_password_env, login_password_env)")
	}
	for _, fc := range f.Connections {
		d := fc.Draft
		if fc.AdminPasswordEnv != "" {
			d.AdminPassword = os.Getenv(fc.AdminPasswordEnv)
		}
		if fc.LoginPasswordEnv != "" {
			d.LoginPassword = os.Getenv(fc.LoginPasswordEnv)
		}
		in, err := s.Inspect(ctx, d)
		if err != nil {
			return fmt.Errorf("connection %q: %w", d.Name, err)
		}
		if in.Product != nil {
			fmt.Fprintf(out, "%s: this looks like %s (%d of %d characteristic tables)\n", d.Name, in.Product.Name, in.Product.Found, in.Product.Of)
		} else {
			fmt.Fprintf(out, "%s: no known product recognised\n", d.Name)
		}
		var choices []Choice
		var word string
		if err := json.Unmarshal(fc.Objects, &word); err == nil {
			if word != "detected" {
				return fmt.Errorf("connection %q: objects must be \"detected\" or a list", d.Name)
			}
			choices = Preticked(in.Rows)
		} else if err := json.Unmarshal(fc.Objects, &choices); err != nil {
			return fmt.Errorf("connection %q: objects: %w", d.Name, err)
		}
		res, err := s.Apply(ctx, d, choices)
		if err != nil {
			return fmt.Errorf("connection %q: %w", d.Name, err)
		}
		for _, st := range res.Statements {
			fmt.Fprintln(out, "  "+st)
		}
		fmt.Fprintf(out, "%s: %d statements applied, %d objects granted\n", d.Name, len(res.Statements), len(choices))
		if res.Check != nil {
			if res.Check.OK {
				fmt.Fprintf(out, "%s: checked as the login: exactly the selection\n", d.Name)
			} else {
				fmt.Fprintf(out, "%s: CHECK FAILED: missing %v, extra %v, roles %v, sysadmin %v, database-wide %v\n",
					d.Name, res.Check.Missing, res.Check.Extra, res.Check.Roles, res.Check.Sysadmin, res.Check.DatabaseWide)
			}
		}
		if res.Note != "" {
			fmt.Fprintf(out, "%s: %s\n", d.Name, res.Note)
		}
	}
	return nil
}

// Draft returns the first connection's draft passwords, to refuse files that
// carry passwords.
func (f SelectionFile) Draft() Draft {
	for _, c := range f.Connections {
		if c.AdminPassword != "" || c.LoginPassword != "" {
			return c.Draft
		}
	}
	return Draft{}
}
