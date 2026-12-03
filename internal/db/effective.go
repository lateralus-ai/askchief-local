package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/grants"
)

// Effective is what a login can actually do in its database, read as that
// login: every object it can see, and how.
type Effective struct {
	Perms []grants.Perm
	// Roles are its database role memberships; Sysadmin, the server role.
	Roles    []string
	Sysadmin bool
	// DatabaseWide are database-level permissions that reach data
	// (SELECT, CONTROL, …), however they were granted.
	DatabaseWide []string
}

// SQL Server shows a login only the objects it holds some permission on, so
// sys.objects, read as the login, is the list to check. A column's name goes
// to HAS_PERMS_BY_NAME quoted: unquoted, a name holding ] or " reads as NULL.
const effectiveSQL = `
SELECT s.name, o.name, RTRIM(o.type),
       HAS_PERMS_BY_NAME(q.n, 'OBJECT', 'SELECT'),
       HAS_PERMS_BY_NAME(q.n, 'OBJECT', 'INSERT'),
       HAS_PERMS_BY_NAME(q.n, 'OBJECT', 'UPDATE'),
       HAS_PERMS_BY_NAME(q.n, 'OBJECT', 'DELETE'),
       HAS_PERMS_BY_NAME(q.n, 'OBJECT', 'EXECUTE')
FROM sys.objects o
JOIN sys.schemas s ON s.schema_id = o.schema_id
CROSS APPLY (SELECT QUOTENAME(s.name) + '.' + QUOTENAME(o.name) AS n) q
WHERE o.is_ms_shipped = 0 AND o.type IN ('U', 'V', 'FN', 'IF', 'TF')`

const effectiveColumnsSQL = `
SELECT s.name, o.name, c.name
FROM sys.columns c
JOIN sys.objects o ON o.object_id = c.object_id
JOIN sys.schemas s ON s.schema_id = o.schema_id
CROSS APPLY (SELECT QUOTENAME(s.name) + '.' + QUOTENAME(o.name) AS n) q
WHERE o.is_ms_shipped = 0 AND o.type IN ('U', 'V')
  AND HAS_PERMS_BY_NAME(q.n, 'OBJECT', 'SELECT') = 0
  AND HAS_PERMS_BY_NAME(q.n, 'OBJECT', 'SELECT', QUOTENAME(c.name), 'COLUMN') = 1`

const rolesSQL = `
SELECT r.name FROM sys.database_role_members m
JOIN sys.database_principals r ON r.principal_id = m.role_principal_id
WHERE m.member_principal_id = DATABASE_PRINCIPAL_ID()`

// Database permissions that reach data.
var dataReaching = map[string]bool{
	"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true, "EXECUTE": true,
	"CONTROL": true, "ALTER": true, "TAKE OWNERSHIP": true, "IMPERSONATE": true, "UNMASK": true,
	"ALTER ANY USER": true, "ALTER ANY ROLE": true, "ALTER ANY SCHEMA": true,
}

// ReadEffective reads what the login can do (run with the login's own
// connection, so grants to public and to roles are included).
func ReadEffective(ctx context.Context, db *sql.DB) (*Effective, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	eff := &Effective{}
	rows, err := db.QueryContext(ctx, effectiveSQL)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var s, o, typ string
		var sel, ins, upd, del, exe sql.NullInt64
		if err := rows.Scan(&s, &o, &typ, &sel, &ins, &upd, &del, &exe); err != nil {
			rows.Close()
			return nil, err
		}
		add := func(v sql.NullInt64, perm string) {
			if v.Valid && v.Int64 == 1 {
				eff.Perms = append(eff.Perms, grants.Perm{Schema: s, Object: o, Permission: perm})
			}
		}
		add(sel, "SELECT")
		if typ == "U" || typ == "V" {
			add(ins, "INSERT")
			add(upd, "UPDATE")
			add(del, "DELETE")
		}
		if typ == "FN" {
			add(exe, "EXECUTE")
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	crows, err := db.QueryContext(ctx, effectiveColumnsSQL)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var p grants.Perm
		if err := crows.Scan(&p.Schema, &p.Object, &p.Column); err != nil {
			crows.Close()
			return nil, err
		}
		p.Permission = "SELECT"
		eff.Perms = append(eff.Perms, p)
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return nil, err
	}
	if eff.Roles, err = queryStrings(ctx, db, rolesSQL); err != nil {
		return nil, err
	}
	var sa sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT IS_SRVROLEMEMBER('sysadmin')").Scan(&sa); err != nil {
		return nil, err
	}
	eff.Sysadmin = sa.Valid && sa.Int64 == 1
	perms, err := queryStrings(ctx, db, "SELECT permission_name FROM fn_my_permissions(NULL, 'DATABASE')")
	if err != nil {
		return nil, err
	}
	for _, p := range perms {
		if dataReaching[p] {
			eff.DatabaseWide = append(eff.DatabaseWide, p)
		}
	}
	return eff, nil
}

func queryStrings(ctx context.Context, db *sql.DB, q string) ([]string, error) {
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Report compares what a login can do with what was selected for it.
type Report struct {
	CheckedAt time.Time `json:"checked_at"`
	// OK: exactly the selection, and nothing wide.
	OK bool `json:"ok"`
	// Missing are selected permissions the login doesn't have; Extra,
	// permissions it has beyond the selection ("schema.object PERM" or
	// "schema.object(column) SELECT").
	Missing      []string `json:"missing,omitempty"`
	Extra        []string `json:"extra,omitempty"`
	Roles        []string `json:"roles,omitempty"`
	Sysadmin     bool     `json:"sysadmin,omitempty"`
	DatabaseWide []string `json:"database_wide,omitempty"`
	// Removed are objects this check took out of the selection: the login
	// could no longer read them at all (the ERP dropped or rebuilt the
	// table, taking its grant). Re-ticking them in the setup restores them.
	Removed []Removal `json:"removed,omitempty"`
	// Error is set when the check itself failed.
	Error string `json:"error,omitempty"`
}

// Removal is one object the self-check took out of the selection.
type Removal struct {
	Object string    `json:"object"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// ReasonGrantLost is why an object the login can no longer read is removed.
const ReasonGrantLost = "grant lost"

func permText(p grants.Perm) string {
	if p.Column != "" {
		return fmt.Sprintf("%s.%s(%s) %s", p.Schema, p.Object, p.Column, p.Permission)
	}
	return fmt.Sprintf("%s.%s %s", p.Schema, p.Object, p.Permission)
}

func lower(p grants.Perm) string {
	return strings.ToLower(p.Schema + "." + p.Object + "(" + p.Column + ")" + p.Permission)
}

// Compare checks the effective permissions against a selection.
func Compare(sel *config.Selection, eff *Effective) Report {
	r := Report{CheckedAt: time.Now().UTC(), Roles: eff.Roles, Sysadmin: eff.Sysadmin, DatabaseWide: eff.DatabaseWide}
	var objects []config.Grant
	if sel != nil {
		for _, g := range sel.Objects {
			// Objects in other databases are checked there (OtherMissing).
			if g.Database == "" {
				objects = append(objects, g)
			}
		}
	}
	want := grants.Desired(objects)
	have := map[string]bool{}
	whole := map[string]bool{} // objects readable whole
	for _, p := range eff.Perms {
		have[lower(p)] = true
		if p.Column == "" && p.Permission == "SELECT" {
			whole[strings.ToLower(p.Schema+"."+p.Object)] = true
		}
	}
	wanted := map[string]bool{}
	for _, p := range want {
		wanted[lower(p)] = true
		if have[lower(p)] || (p.Column != "" && whole[strings.ToLower(p.Schema+"."+p.Object)]) {
			continue
		}
		r.Missing = append(r.Missing, permText(p))
	}
	for _, p := range eff.Perms {
		if !wanted[lower(p)] {
			r.Extra = append(r.Extra, permText(p))
		}
	}
	sort.Strings(r.Missing)
	sort.Strings(r.Extra)
	r.OK = len(r.Missing) == 0 && len(r.Extra) == 0 && len(r.Roles) == 0 && !r.Sysadmin && len(r.DatabaseWide) == 0
	return r
}

// OtherMissing checks, as the login, the selection's objects in other
// databases on the server: each it can't read is returned as
// "database.schema.object SELECT" (or EXECUTE for a function).
func OtherMissing(ctx context.Context, q *sql.DB, sel *config.Selection) ([]string, error) {
	if sel == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var out []string
	for _, g := range sel.Objects {
		if g.Database == "" || !g.Read {
			continue
		}
		perm := "SELECT"
		if g.Kind == "function" {
			perm = "EXECUTE"
		}
		name := grants.Quote(g.Database) + "." + grants.Quote(g.Schema) + "." + grants.Quote(g.Name)
		var ok sql.NullInt64
		if err := q.QueryRowContext(ctx, "SELECT HAS_PERMS_BY_NAME(@n, 'OBJECT', @p)",
			sql.Named("n", name), sql.Named("p", perm)).Scan(&ok); err != nil {
			return out, err
		}
		if !ok.Valid || ok.Int64 != 1 {
			out = append(out, g.Key()+" "+perm)
		}
	}
	sort.Strings(out)
	return out, nil
}

// SelfCheck compares the login's effective permissions with its selection
// and keeps the result for the heartbeat. Selected objects the login can no
// longer read at all are taken out of the selection (OnLost saves that
// first; see Check).
func (m *MSSQL) SelfCheck(ctx context.Context) Report {
	sel := m.Selection()
	eff, err := ReadEffective(ctx, m.pool())
	var more []string
	if err == nil {
		more, err = OtherMissing(ctx, m.pool(), sel)
	}
	r, kept := Check(sel, eff, more, err, m.onLost)
	if kept != sel {
		m.setSelection(kept)
	}
	m.check.Store(&r)
	return r
}

// OnLost sets how a removal is saved: it gets the selection the check
// started from and the objects to take out, and saves the narrower one.
// Without it, nothing is removed.
func (m *MSSQL) OnLost(save func(from *config.Selection, lost []config.Grant) error) {
	m.selMu.Lock()
	defer m.selMu.Unlock()
	m.onLostFn = save
}

func (m *MSSQL) onLost(from *config.Selection, lost []config.Grant) error {
	m.selMu.RLock()
	save := m.onLostFn
	m.selMu.RUnlock()
	if save == nil {
		return errNoSave
	}
	return save(from, lost)
}

var errNoSave = errors.New("removals aren't saved here")

// Selection is the connection's selection as the bridge holds it now.
func (m *MSSQL) Selection() *config.Selection {
	m.selMu.RLock()
	defer m.selMu.RUnlock()
	return m.selection
}

func (m *MSSQL) setSelection(s *config.Selection) {
	m.selMu.Lock()
	defer m.selMu.Unlock()
	m.selection = s
}

// Check is the self-check on what was read: the effective permissions (eff)
// and the other databases' missing objects (more), or the error reading
// them (readErr). A selected object the login can no longer read at all is
// taken out of the selection, once save has saved that, and the check is
// made again without it; it returns the selection to keep using. Nothing is
// removed when the read failed, nor when every readable object is gone at
// once (that is a broken login or database, not a rebuilt table: it stays a
// failing check), nor when the save fails.
func Check(sel *config.Selection, eff *Effective, more []string, readErr error,
	save func(from *config.Selection, lost []config.Grant) error) (Report, *config.Selection) {
	if readErr != nil {
		return Report{CheckedAt: time.Now().UTC(), Error: readErr.Error()}, sel
	}
	report := func(s *config.Selection, more []string) Report {
		r := Compare(s, eff)
		if len(more) > 0 {
			r.Missing = append(r.Missing, more...)
			sort.Strings(r.Missing)
			r.OK = false
		}
		return r
	}
	r := report(sel, more)
	lost := Lost(sel, eff, more)
	if len(lost) == 0 || save == nil {
		return r, sel
	}
	if err := save(sel, lost); err != nil {
		return r, sel
	}
	kept := Without(sel, lost)
	gone := map[string]bool{}
	for _, g := range lost {
		gone[strings.ToLower(g.Key())] = true
	}
	var rest []string
	for _, m := range more {
		key, _, _ := strings.Cut(m, " ")
		if !gone[strings.ToLower(key)] {
			rest = append(rest, m)
		}
	}
	r = report(kept, rest)
	for _, g := range lost {
		r.Removed = append(r.Removed, Removal{Object: g.Key(), Reason: ReasonGrantLost, At: r.CheckedAt})
	}
	return r, kept
}

// Lost are the selection's readable objects the login can no longer read at
// all: no permission of any kind on them in its database (eff), or, in
// another database, a whole-object read refused (more, from OtherMissing).
// An object still partly readable (some columns, say) is a drift for a
// person, never lost. When every readable object is lost at once, none is:
// that is the login or database broken, not a table rebuilt.
func Lost(sel *config.Selection, eff *Effective, more []string) []config.Grant {
	if sel == nil || eff == nil {
		return nil
	}
	reach := map[string]bool{}
	for _, p := range eff.Perms {
		reach[strings.ToLower(p.Schema+"."+p.Object)] = true
	}
	refused := map[string]bool{}
	for _, m := range more {
		key, _, _ := strings.Cut(m, " ")
		refused[strings.ToLower(key)] = true
	}
	readable := 0
	var lost []config.Grant
	for _, g := range sel.Objects {
		if !g.Read {
			continue
		}
		readable++
		key := strings.ToLower(g.Key())
		if g.Database == "" {
			if !reach[key] {
				lost = append(lost, g)
			}
		} else if refused[key] && len(g.Columns) == 0 {
			lost = append(lost, g)
		}
	}
	if len(lost) == readable {
		return nil
	}
	return lost
}

// Without is sel without the lost objects (and without its file table, if
// that is one of them). It only narrows: sel itself is left as it was.
func Without(sel *config.Selection, lost []config.Grant) *config.Selection {
	if sel == nil {
		return nil
	}
	gone := map[string]bool{}
	for _, g := range lost {
		gone[strings.ToLower(g.Key())] = true
	}
	out := *sel
	out.Objects = nil
	for _, g := range sel.Objects {
		if !gone[strings.ToLower(g.Key())] {
			out.Objects = append(out.Objects, g)
		}
	}
	if f := sel.Files; f != nil {
		key := f.Schema + "." + f.Table
		if f.Database != "" {
			key = f.Database + "." + key
		}
		if gone[strings.ToLower(key)] {
			out.Files = nil
		}
	}
	return &out
}

// Report describes the connection for the heartbeat: the detected product,
// the approved objects and the last self-check.
func (m *MSSQL) Report() map[string]any {
	out := map[string]any{"detected_product": ""}
	if sel := m.Selection(); sel != nil {
		out["detected_product"] = sel.Product
		out["approved"] = sel.Objects
		out["catalog_version"] = sel.CatalogVersion
	}
	if r := m.check.Load(); r != nil {
		out["self_check"] = r
	}
	return out
}

// RotateEvery is how often the bridge changes the password of a login it
// created.
const RotateEvery = 30 * 24 * time.Hour

// RotationDue reports whether the login's password should be rotated now.
func RotationDue(c config.Connection, now time.Time) bool {
	return c.CreatedLogin && c.Auth != "windows" && now.Sub(c.PasswordRotatedAt) >= RotateEvery
}

// Rotate changes the login's own password (ALTER LOGIN … OLD_PASSWORD, which
// a login may do for itself). The new password is saved as "next" before the
// change and promoted after it, so an interruption never loses the working
// one. save writes the connection back to the configuration file.
func (m *MSSQL) Rotate(ctx context.Context, c *config.Connection, save func() error) error {
	old, err := c.Secret()
	if err != nil {
		return err
	}
	next, err := NewPassword()
	if err != nil {
		return err
	}
	if err := c.SetNextPassword(next); err != nil {
		return err
	}
	if err := save(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	stmt := fmt.Sprintf("ALTER LOGIN %s WITH PASSWORD = %s OLD_PASSWORD = %s", grants.Quote(c.User), literal(next), literal(old))
	if _, err := m.pool().ExecContext(ctx, stmt); err != nil {
		// The server may have changed it all the same (a timeout, a
		// dropped connection, a cancel after it was sent): the next
		// password stays saved, and Recover settles which one works.
		return fmt.Errorf("changing the password (the new one is kept until it is known which the server has): %w", err)
	}
	if err := c.SetPassword(next); err != nil {
		return err
	}
	c.SetNextPassword("") //nolint:errcheck
	c.PasswordRotatedAt = time.Now().UTC()
	if err := save(); err != nil {
		return err
	}
	return m.usePassword(next)
}

// Recover settles a rotation left unsettled (a "next" password saved): the
// server's change failed, was interrupted, or its answer was lost. When the
// saved password still signs in, the server kept it and the next one is
// dropped; when only the next one does, it becomes the password. When
// neither does (the server out of reach), nothing changes, to try again.
// It reports whether it changed the connection.
func Recover(ctx context.Context, c *config.Connection) (bool, error) {
	return settle(c, func(pw string) bool { return works(ctx, *c, pw) })
}

func settle(c *config.Connection, works func(pw string) bool) (bool, error) {
	next, err := c.NextSecret()
	if err != nil || next == "" {
		return false, err
	}
	cur, err := c.Secret()
	if err != nil {
		return false, err
	}
	if works(cur) {
		c.SetNextPassword("") //nolint:errcheck
		return true, nil
	}
	if !works(next) {
		return false, nil
	}
	if err := c.SetPassword(next); err != nil {
		return false, err
	}
	c.SetNextPassword("") //nolint:errcheck
	c.PasswordRotatedAt = time.Now().UTC()
	return true, nil
}

func works(ctx context.Context, c config.Connection, pw string) bool {
	db, err := openPool(c, c.User, pw)
	if err != nil {
		return false
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return db.PingContext(ctx) == nil
}
