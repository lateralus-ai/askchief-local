package configure

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/grants"
	"github.com/lateralus-ai/askchief-local/internal/sqladdr"
)

// Draft is a connection being added or changed on the screen. The
// administrator's credentials in it are used for one request and never kept.
type Draft struct {
	Name                   string `json:"name"`
	Server                 string `json:"server"`
	Port                   int    `json:"port,omitempty"`
	Database               string `json:"database"`
	Encrypt                string `json:"encrypt,omitempty"`
	TrustServerCertificate bool   `json:"trust_server_certificate,omitempty"`
	// Auth is "sql" or "windows".
	Auth string `json:"auth,omitempty"`
	// Mode is "create" (make the bridge's own login; needs an administrator)
	// or "existing" (a login a DBA made).
	Mode          string `json:"mode"`
	AdminUser     string `json:"admin_user,omitempty"`
	AdminPassword string `json:"admin_password,omitempty"`
	// Login is the bridge's login name ("askchief" by default when created).
	Login string `json:"login,omitempty"`
	// LoginPassword is an existing login's password.
	LoginPassword string `json:"login_password,omitempty"`
	// Stage splits Apply in two: "config" saves the connection and changes
	// nothing on the SQL Server; "database" makes the SQL Server's changes
	// and saves nothing. Windows sign-in on a first setup needs both: its
	// login is the service's account, which exists only once the service is
	// installed, and installing moves the configuration in. Empty: both.
	Stage string `json:"-"`
}

func (d *Draft) normalize() error {
	d.Name = strings.TrimSpace(d.Name)
	d.Server, d.Port = sqladdr.Split(d.Server, d.Port)
	d.Database = strings.TrimSpace(d.Database)
	if d.Auth == "" {
		d.Auth = "sql"
	}
	if d.Mode == "" {
		d.Mode = "create"
	}
	if d.Mode == "create" && d.Login == "" {
		d.Login = "askchief"
		if d.Auth == "windows" {
			// The account the bridge's Windows service runs as.
			d.Login = WindowsServiceAccount
		}
	}
	if d.Name == "" || d.Server == "" || d.Database == "" {
		return errors.New("a name, a server and a database are needed")
	}
	if d.Auth != "sql" && d.Auth != "windows" {
		return errors.New("authentication must be sql or windows")
	}
	switch d.Mode {
	case "create":
		if d.Auth == "sql" && d.AdminUser == "" {
			return errors.New("creating the bridge's login needs an administrator's login")
		}
	case "existing":
		if d.Login == "" {
			return errors.New("the existing login's name is needed")
		}
		if d.Auth == "sql" && d.LoginPassword == "" {
			return errors.New("the existing login's password is needed")
		}
	case "dba":
		// The DBA makes the changes from a script: an account that can see
		// the database lists it, and nothing is changed.
		if d.Login == "" {
			d.Login = "askchief"
		}
		if d.Auth == "sql" && d.AdminUser == "" {
			return errors.New("a login that can see the database is needed to list its tables")
		}
	default:
		return errors.New("mode must be create, existing or dba")
	}
	return nil
}

func (d *Draft) connection() config.Connection {
	// The server as people write it ("localhost,60002", "host:port",
	// `host\MSSQLSERVER`), kept apart from its port.
	server, port := sqladdr.Split(d.Server, d.Port)
	return config.Connection{
		Name: d.Name, Type: "mssql", Server: server, Port: port, Database: d.Database,
		Encrypt: d.Encrypt, TrustServerCertificate: d.TrustServerCertificate, Auth: d.Auth, User: d.Login,
	}
}

// hasAdmin reports whether the draft carries an administrator's login (with
// Windows authentication, the account running the screen is the
// administrator when creating).
func (d *Draft) hasAdmin() bool {
	if d.Mode == "dba" {
		return false
	}
	return d.AdminUser != "" || (d.Auth == "windows" && d.Mode == "create")
}

// lists reports whether the draft lists the database as another account
// (an administrator, or the reading account of the DBA path) rather than as
// the bridge's own login.
func (d *Draft) lists() bool { return d.hasAdmin() || d.Mode == "dba" }

// WindowsServiceAccount is the account the bridge's Windows service runs as
// (package winsvc): the login a Windows-authentication connection is
// granted to by default.
const WindowsServiceAccount = `NT SERVICE\askchief-bridge`

// Session is one run of the configuration screen (or the unattended mode).
type Session struct {
	Path string
	Cfg  *config.Config
	HTTP *http.Client
	Log  *slog.Logger
	// Now is the clock (tests replace it).
	Now func() time.Time
	// RunRemoval makes a removal's statements on its SQL Server, signed in
	// as an administrator (admin, as adminUser; adminUser empty: Windows
	// authentication). nil: db.OpenAdmin, then Admin.Remove (tests give a
	// fake).
	RunRemoval func(ctx context.Context, admin config.Connection, adminUser, adminPass, login string, statements []string) error

	mu            sync.Mutex
	cat           *catalog.Catalog
	catalogSource string
	inspected     map[string]*inspection
}

type inspection struct {
	// loginExists, userExists: the bridge's login and its user in the
	// database exist already (an administrator's inspection only).
	loginExists, userExists bool
	draftHash               string
	inv                     []db.Object
	product                 *catalog.Product
	user                    string
	current                 []grants.Perm
	adminRan                bool
	// others: the other databases the product's objects are in (lowercase).
	others map[string]*otherDB
}

// With runs fn on the session's configuration under its lock: the lock its
// own saves take, so fn never sees one half way (a save reads what it wrote
// back into the configuration).
func (s *Session) With(fn func(cfg *config.Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn(s.Cfg)
}

// Catalog loads the detection catalog once per session. An error (the relay
// out of reach, ErrRevoked, ...) is never kept: the next call asks the relay
// again.
func (s *Session) Catalog(ctx context.Context) (*catalog.Catalog, string, error) {
	s.mu.Lock()
	if s.cat != nil {
		defer s.mu.Unlock()
		return s.cat, s.catalogSource, nil
	}
	client := s.HTTP
	relayURL, token := s.Cfg.RelayURL, s.Cfg.BridgeToken
	s.mu.Unlock()
	// Fetched without the lock (it can take up to its timeout): the screen
	// reading the settings meanwhile never waits on it.
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	}
	c, src, err := catalog.Load(ctx, client, relayURL, token, "mssql")
	if err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Cfg.BridgeToken == token {
		s.cat, s.catalogSource = c, src
	}
	return c, src, nil
}

// Inspection is what the screen shows for a connection.
type Inspection struct {
	Product        *ProductInfo `json:"product,omitempty"`
	CatalogVersion string       `json:"catalog_version"`
	CatalogSource  string       `json:"catalog_source"`
	Rows           []Row        `json:"rows"`
	Modules        []Module     `json:"modules"`
	// User is the database user the grants go to.
	User string `json:"user"`
	// CanGrant is false when no administrator's login was given: the screen
	// then shows what the existing login can read, and changes nothing.
	CanGrant bool `json:"can_grant"`
	// Wide are the user's database- or schema-wide grants and roles;
	// PublicReadable, objects anyone can read through the public role.
	Wide           []string `json:"wide,omitempty"`
	PublicReadable []string `json:"public_readable,omitempty"`
	FirstTime      bool     `json:"first_time"`
}

// ProductInfo is a detected product.
type ProductInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Found int    `json:"found"`
	Of    int    `json:"of"`
}

func (s *Session) saved(name, database string) (*config.Connection, *config.Selection) {
	for i := range s.Cfg.Connections {
		c := &s.Cfg.Connections[i]
		if strings.EqualFold(c.Name, name) {
			if strings.EqualFold(c.Database, database) {
				return c, c.Selection
			}
			return c, nil
		}
	}
	return nil, nil
}

func (s *Session) open(ctx context.Context, d *Draft) (*db.Admin, error) {
	c := d.connection()
	if d.lists() {
		return db.OpenAdmin(ctx, c, d.AdminUser, d.AdminPassword)
	}
	return db.OpenAdmin(ctx, c, d.Login, d.LoginPassword)
}

// Inspect connects, lists the database's objects, detects the product and
// builds the screen's rows.
func (s *Session) Inspect(ctx context.Context, d Draft) (*Inspection, error) {
	if err := d.normalize(); err != nil {
		return nil, err
	}
	cat, src, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.open(ctx, &d)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s/%s: %w", d.Server, d.Database, err)
	}
	defer a.Close()
	inv, err := a.Inventory(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the database's tables: %w", err)
	}
	names := make([]string, 0, len(inv))
	for _, o := range inv {
		names = append(names, o.Name)
	}
	out := &Inspection{CatalogVersion: cat.Version, CatalogSource: src, CanGrant: d.hasAdmin()}
	var prod *catalog.Product
	if m := cat.Detect(names); m != nil {
		prod = m.Product
		out.Product = &ProductInfo{ID: prod.ID, Name: prod.Name, Found: m.Found, Of: m.Of}
	}
	if prod != nil && d.lists() {
		more, others := s.inspectOthers(ctx, d, prod, d.Login)
		inv = append(inv, more...)
		defer func() {
			s.mu.Lock()
			if in := s.inspected[strings.ToLower(d.Name)]; in != nil {
				in.others = others
			}
			s.mu.Unlock()
		}()
	}
	_, saved := s.saved(d.Name, d.Database)
	user := d.Login
	var current []grants.Perm
	var loginExists, userExists bool
	if d.hasAdmin() {
		if loginExists, err = a.LoginExists(ctx, d.Login); err != nil {
			return nil, err
		}
		if u, err := a.UserFor(ctx, d.Login); err == nil {
			user, userExists = u, true
			if current, err = a.Permissions(ctx, user); err != nil {
				return nil, err
			}
			if out.Wide, err = a.WideGrants(ctx, user); err != nil {
				return nil, err
			}
		}
		if out.PublicReadable, err = a.PublicReadable(ctx); err != nil {
			return nil, err
		}
	} else if d.Mode == "dba" {
		// The DBA path: the catalog's proposal (or the saved choices), for a
		// login that may not exist yet; nothing is read about it.
		user = d.Login
	} else {
		// Without an administrator, the login itself: what it can read now
		// is what is shown, and nothing is changed.
		eff, err := db.ReadEffective(ctx, a.DB())
		if err != nil {
			return nil, err
		}
		saved = selectionFrom(eff)
	}
	out.FirstTime = saved == nil
	out.Rows, out.Modules = BuildRows(inv, cat, prod, saved)
	out.User = user
	s.mu.Lock()
	if s.inspected == nil {
		s.inspected = map[string]*inspection{}
	}
	s.inspected[strings.ToLower(d.Name)] = &inspection{draftHash: d.hash(), inv: inv, product: prod, user: user, current: current, adminRan: d.hasAdmin(),
		loginExists: loginExists, userExists: userExists}
	s.mu.Unlock()
	return out, nil
}

// sharedLogin is another saved connection on the draft's server that uses
// the login the setup creates for it, or nil.
func (s *Session) sharedLogin(d Draft) *config.Connection {
	if d.Mode != "create" || d.Auth != "sql" {
		return nil
	}
	me := d.connection()
	me.CreatedLogin = true
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Cfg.Connections {
		if c := s.Cfg.Connections[i]; me.SharesLogin(c) {
			if pw, err := c.Secret(); err == nil && pw != "" {
				return &c
			}
		}
	}
	return nil
}

func (d *Draft) hash() string {
	return strings.ToLower(fmt.Sprintf("%s|%s|%d|%s|%s|%s", d.Name, d.Server, d.Port, d.Database, d.Auth, d.Login))
}

// selectionFrom turns a login's effective permissions into a selection (for
// an existing login shown without an administrator).
func selectionFrom(eff *db.Effective) *config.Selection {
	byKey := map[string]*config.Grant{}
	var order []string
	for _, p := range eff.Perms {
		k := strings.ToLower(p.Schema + "." + p.Object)
		g, ok := byKey[k]
		if !ok {
			g = &config.Grant{Schema: p.Schema, Name: p.Object, Kind: "table"}
			byKey[k] = g
			order = append(order, k)
		}
		switch {
		case p.Permission == "EXECUTE":
			g.Kind, g.Read = "function", true
		case p.Permission == "SELECT" && p.Column != "":
			g.Read = true
			g.Columns = append(g.Columns, p.Column)
		case p.Permission == "SELECT":
			g.Read = true
		case p.Permission == "INSERT" || p.Permission == "UPDATE":
			g.Write = true
		}
	}
	sel := &config.Selection{}
	for _, k := range order {
		sel.Objects = append(sel.Objects, *byKey[k])
	}
	return sel
}

func (s *Session) inspection(name string) (*inspection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.inspected[strings.ToLower(name)]
	if !ok {
		return nil, errors.New("inspect the connection first")
	}
	return in, nil
}

// Preview returns the statements Apply would run for these choices.
func (s *Session) Preview(name string, choices []Choice) ([]string, error) {
	in, err := s.inspection(name)
	if err != nil {
		return nil, err
	}
	if !in.adminRan {
		return nil, nil
	}
	objs, err := ToGrants(in.inv, choices)
	if err != nil {
		return nil, err
	}
	own, _, _ := splitByDatabase(objs)
	out := grants.Script(in.user, in.current, grants.Desired(own))
	for _, ot := range in.otherScripts(objs) {
		out = append(out, "USE "+grants.Quote(ot.name)+";")
		out = append(out, ot.statements...)
	}
	return out, nil
}

// Result is what Apply did.
type Result struct {
	Statements []string   `json:"statements"`
	Created    bool       `json:"created"`
	Check      *db.Report `json:"check,omitempty"`
	// PublicReadable are objects anyone can read through the public role:
	// they show as extra in the check, and only revoking them from public
	// removes them.
	PublicReadable []string `json:"public_readable,omitempty"`
	// Note explains a check that couldn't run from the screen.
	Note string `json:"note,omitempty"`
}

// Apply creates the login if asked, applies exactly the chosen grants,
// checks the login's effective permissions, and saves the connection.
func (s *Session) Apply(ctx context.Context, d Draft, choices []Choice) (*Result, error) {
	if err := d.normalize(); err != nil {
		return nil, err
	}
	in, err := s.inspection(d.Name)
	if err != nil {
		return nil, err
	}
	if in.draftHash != d.hash() {
		return nil, errors.New("the connection changed since it was inspected; inspect it again")
	}
	cat, _, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	objs, err := ToGrants(in.inv, choices)
	if err != nil {
		return nil, err
	}
	res := &Result{}
	conn := d.connection()
	password := d.LoginPassword
	// Another database on this server already uses the login the setup
	// created: its password is reused (never reset, which would lock that
	// connection out), and it rotates with it.
	shared := s.sharedLogin(d)
	if d.hasAdmin() && d.Stage != "config" {
		a, err := s.open(ctx, &d)
		if err != nil {
			return nil, err
		}
		defer a.Close()
		user := d.Login
		if d.Mode == "create" {
			switch {
			case shared != nil:
				if password, err = shared.Secret(); err != nil {
					return nil, err
				}
			case d.Auth == "sql":
				if password, err = db.NewPassword(); err != nil {
					return nil, err
				}
			}
			if res.Created, err = a.EnsureLogin(ctx, d.Login, password, d.Auth == "windows", shared != nil); err != nil {
				return nil, fmt.Errorf("creating the login: %w", err)
			}
		}
		if user, err = a.UserFor(ctx, d.Login); err != nil {
			return nil, err
		}
		current, err := a.Permissions(ctx, user)
		if err != nil {
			return nil, err
		}
		own, _, _ := splitByDatabase(objs)
		res.Statements = grants.Script(user, current, grants.Desired(own))
		if err := a.Apply(ctx, res.Statements); err != nil {
			return nil, fmt.Errorf("applying the grants (nothing was changed): %w", err)
		}
		more, err := s.applyOthers(ctx, d, in, objs, password)
		res.Statements = append(res.Statements, more...)
		if err != nil {
			return nil, fmt.Errorf("applying the grants in another database: %w", err)
		}
		if res.PublicReadable, err = a.PublicReadable(ctx); err != nil {
			return nil, err
		}
	}
	sel := &config.Selection{Objects: objs, CatalogVersion: cat.Version, AppliedAt: s.now()}
	if in.product != nil {
		sel.Product, sel.ProductName, sel.Known = in.product.ID, in.product.Name, in.product.Keys()
		sel.Files = filesGranted(in.product, objs, d.Database)
	}
	conn.Selection = sel
	conn.CreatedLogin = d.Mode == "create" && d.Auth == "sql"
	if conn.CreatedLogin {
		conn.PasswordRotatedAt = s.now()
		if shared != nil {
			conn.PasswordRotatedAt = shared.PasswordRotatedAt
		}
	}
	if err := conn.SetPassword(password); err != nil {
		return nil, err
	}
	// The check, as the login itself.
	if d.Stage == "config" {
		res.Note = "Saved. Nothing is changed on the SQL Server yet: the Windows login (" + d.Login + ") is the service's account, so it is created, with its permissions, right after the bridge is installed as a service."
	} else if d.Auth == "windows" {
		res.Note = "With Windows authentication the login is the account the bridge runs as; the bridge checks its permissions when it starts."
	} else {
		pool, err := db.OpenAdmin(ctx, conn, conn.User, password)
		if err != nil {
			return nil, fmt.Errorf("signing in as %s to check its permissions: %w", conn.User, err)
		}
		eff, err := db.ReadEffective(ctx, pool.DB())
		if err != nil {
			pool.Close()
			return nil, err
		}
		r := db.Compare(sel, eff)
		if more, err := db.OtherMissing(ctx, pool.DB(), sel); err == nil && len(more) > 0 {
			r.Missing = append(r.Missing, more...)
			r.OK = false
		}
		pool.Close()
		res.Check = &r
	}
	if d.Stage != "database" {
		if err := s.save(conn); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func (s *Session) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Session) save(conn config.Connection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.Cfg.Connections {
		if strings.EqualFold(s.Cfg.Connections[i].Name, conn.Name) {
			s.Cfg.Connections[i] = conn
			replaced = true
		}
	}
	if !replaced {
		s.Cfg.Connections = append(s.Cfg.Connections, conn)
	}
	if err := s.Cfg.Validate(); err != nil {
		return err
	}
	return s.Cfg.Save(s.Path)
}

// Summary describes the saved connections (no credentials).
type Summary struct {
	Name                   string    `json:"name"`
	Server                 string    `json:"server"`
	Port                   int       `json:"port,omitempty"`
	Encrypt                string    `json:"encrypt,omitempty"`
	TrustServerCertificate bool      `json:"trust_server_certificate,omitempty"`
	CreatedLogin           bool      `json:"created_login,omitempty"`
	Database               string    `json:"database"`
	Auth                   string    `json:"auth"`
	Login                  string    `json:"login"`
	Product                string    `json:"product,omitempty"`
	Objects                int       `json:"objects"`
	AppliedAt              time.Time `json:"applied_at,omitempty"`
}

// Connections lists the saved connections.
func (s *Session) Connections() []Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Summary{}
	for _, c := range s.Cfg.Connections {
		sum := Summary{Name: c.Name, Server: c.Server, Port: c.Port, Encrypt: c.Encrypt, TrustServerCertificate: c.TrustServerCertificate,
			CreatedLogin: c.CreatedLogin, Database: c.Database, Auth: c.Auth, Login: c.User}
		if sum.Auth == "" {
			sum.Auth = "sql"
		}
		if c.Selection != nil {
			sum.Product, sum.Objects, sum.AppliedAt = c.Selection.ProductName, len(c.Selection.Objects), c.Selection.AppliedAt
		}
		out = append(out, sum)
	}
	return out
}

// UseCatalog sets the session's catalog (e.g. a signed file given on the
// command line for an offline install) instead of fetching it.
func (s *Session) UseCatalog(c *catalog.Catalog, source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cat, s.catalogSource = c, source
}

// DatabaseChoice is a database offered on the screen's pick-list.
type DatabaseChoice struct {
	Name   string
	System bool
	// Product names the product its tables look like ("Benefit ERP"), or "".
	Product string
	// Unread: the login can see it but not read inside, so it couldn't be
	// recognised.
	Unread bool
}

// ListError: the sign-in worked, but the databases couldn't be listed (a
// login without VIEW ANY DATABASE, ...). Any other error from Databases
// means the sign-in itself failed.
type ListError struct {
	Server string
	Err    error
}

func (e *ListError) Error() string {
	return "listing the databases on " + e.Server + ": " + e.Err.Error()
}

func (e *ListError) Unwrap() error { return e.Err }

// Databases lists the server's databases for the pick-list, signing in as
// the draft would to list (an administrator, the DBA path's reading login,
// or, with Windows authentication and no login, the account running the
// screen), and recognises products from the catalog. User databases come
// first, system ones last. The draft's database may be empty.
func (s *Session) Databases(ctx context.Context, d Draft) ([]DatabaseChoice, error) {
	if d.Auth == "" {
		d.Auth = "sql"
	}
	if d.Mode == "" {
		d.Mode = "create"
	}
	if strings.TrimSpace(d.Server) == "" {
		return nil, errors.New("a server is needed")
	}
	c := d.connection()
	c.Database = "master"
	user, pass := d.Login, d.LoginPassword
	if d.lists() {
		user, pass = d.AdminUser, d.AdminPassword
	}
	if d.Auth == "sql" && user == "" {
		return nil, errors.New("a login is needed to list the databases")
	}
	a, err := db.OpenAdmin(ctx, c, user, pass)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", d.Server, err)
	}
	defer a.Close()
	dbs, err := a.Databases(ctx)
	if err != nil {
		return nil, &ListError{Server: d.Server, Err: err}
	}
	cat, _, cerr := s.Catalog(ctx) // without a catalog, nothing is recognised here (Inspect says why)
	if errors.Is(cerr, catalog.ErrRevoked) {
		// A revoked bridge sets nothing up: said at once, not as a list
		// where nothing is recognised.
		return nil, cerr
	}
	var out []DatabaseChoice
	for _, x := range dbs {
		ch := DatabaseChoice{Name: x.Name, System: x.System, Unread: x.Unread}
		if cerr == nil && cat != nil && len(x.Tables) > 0 {
			if m := cat.Detect(x.Tables); m != nil {
				ch.Product = m.Product.Name
			}
		}
		out = append(out, ch)
	}
	sort.SliceStable(out, func(i, j int) bool { return !out[i].System && out[j].System })
	return out, nil
}

// filesGranted is where the product keeps attached files' contents, when its
// table is among the granted objects (in the connection's database or another
// on the server); nil otherwise.
func filesGranted(prod *catalog.Product, objs []config.Grant, database string) *config.Files {
	f := prod.Files
	if f == nil {
		return nil
	}
	schema := f.Schema
	if schema == "" {
		schema = "dbo"
	}
	other := f.Database
	if strings.EqualFold(other, database) {
		other = ""
	}
	for _, g := range objs {
		if g.Read && strings.EqualFold(g.Database, other) && strings.EqualFold(g.Schema, schema) && strings.EqualFold(g.Name, f.Table) &&
			hasColumns(g.Columns, f.KeyColumn, f.DataColumn) {
			return &config.Files{Database: other, Schema: g.Schema, Table: g.Name, KeyColumn: f.KeyColumn, DataColumn: f.DataColumn}
		}
	}
	return nil
}

// hasColumns: a grant of the whole table (no columns), or one naming each.
func hasColumns(granted []string, want ...string) bool {
	if len(granted) == 0 {
		return true
	}
	for _, w := range want {
		found := false
		for _, g := range granted {
			found = found || strings.EqualFold(g, w)
		}
		if !found {
			return false
		}
	}
	return true
}
