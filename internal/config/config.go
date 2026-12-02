// Package config reads and writes the bridge's configuration file.
//
// The file holds the relay's address, the bridge's credential (first a
// one-time enrollment token, then the permanent bridge token it is exchanged
// for) and the local connections with their database credentials. It never
// leaves this machine, and it is written readable by its owner only.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/secret"
)

// DefaultRelayURL is Ask Chief's relay.
const DefaultRelayURL = "https://relay.askchief.ai"

// Config is the bridge's configuration file.
type Config struct {
	// RelayURL is the relay's base URL (https://…).
	RelayURL string `json:"relay_url"`
	// EnrollmentToken is the one-time token from the download. It is removed
	// once exchanged for BridgeToken.
	EnrollmentToken string `json:"enrollment_token,omitempty"`
	// BridgeID and BridgeToken identify this bridge to the relay after
	// enrollment. The token can be rotated or revoked from the Connectors page.
	BridgeID    string `json:"bridge_id,omitempty"`
	BridgeToken string `json:"bridge_token,omitempty"`
	// BridgeName and OrgName are how Ask Chief names this bridge and its
	// organization (from enrolling), for the setup screens.
	BridgeName string `json:"bridge_name,omitempty"`
	OrgName    string `json:"org_name,omitempty"`
	// Connections are the local databases this bridge may read.
	Connections []Connection `json:"connections"`
	// Timings change the bridge's waits (unset: the defaults below). Only
	// tests set them, to run in seconds what takes minutes.
	Timings *Timings `json:"timings,omitempty"`
}

// Timings are the bridge's waits, in seconds; 0 is the default.
type Timings struct {
	// HeartbeatSeconds: how often the bridge reports to the relay (30).
	HeartbeatSeconds int `json:"heartbeat_seconds,omitempty"`
	// UpdateProbationSeconds: how long a new version has to connect and
	// stay connected before it is rolled back (300).
	UpdateProbationSeconds int `json:"update_probation_seconds,omitempty"`
	// UpdateStableSeconds: how long it must stay connected to be healthy (60).
	UpdateStableSeconds int `json:"update_stable_seconds,omitempty"`
	// UpdateCheckSeconds: how often a probation and a waiting update are
	// looked at (30).
	UpdateCheckSeconds int `json:"update_check_seconds,omitempty"`
	// ServiceRestartSeconds: how long the service manager waits before
	// starting the bridge again (0: systemd 10 s; Windows 10, 30, 60 s).
	// Read when the service is installed.
	ServiceRestartSeconds int `json:"service_restart_seconds,omitempty"`
}

func seconds(n int, def time.Duration) time.Duration {
	if n <= 0 {
		return def
	}
	return time.Duration(n) * time.Second
}

func (c *Config) timings() Timings {
	if c == nil || c.Timings == nil {
		return Timings{}
	}
	return *c.Timings
}

// Heartbeat is how often the bridge reports to the relay.
func (c *Config) Heartbeat() time.Duration {
	return seconds(c.timings().HeartbeatSeconds, 30*time.Second)
}

// UpdateProbation is how long a new version has to prove itself.
func (c *Config) UpdateProbation() time.Duration {
	return seconds(c.timings().UpdateProbationSeconds, 5*time.Minute)
}

// UpdateStable is how long a new version must stay connected to be healthy.
func (c *Config) UpdateStable() time.Duration {
	return seconds(c.timings().UpdateStableSeconds, time.Minute)
}

// UpdateCheck is how often the updater looks at a probation or a waiting update.
func (c *Config) UpdateCheck() time.Duration {
	return seconds(c.timings().UpdateCheckSeconds, 30*time.Second)
}

// ServiceRestart is the service manager's wait before a restart (0: its defaults).
func (c *Config) ServiceRestart() time.Duration {
	return seconds(c.timings().ServiceRestartSeconds, 0)
}

// Connection is one local database.
type Connection struct {
	// Name identifies the connection to Ask Chief (letters, digits, - and _).
	Name string `json:"name"`
	// Type is the database type; "mssql" (SQL Server) for now.
	Type     string `json:"type"`
	Server   string `json:"server"`
	Port     int    `json:"port,omitempty"`
	Database string `json:"database"`
	// Auth is "sql" (a SQL Server login and password, the default) or
	// "windows" (the account the bridge runs as; Windows only).
	Auth string `json:"auth,omitempty"`
	User string `json:"user,omitempty"`
	// The login's password: in clear in this owner-only file on Linux
	// (Password), protected with Windows DPAPI on Windows (PasswordDPAPI).
	// Use SetPassword and Secret rather than these fields.
	Password      string `json:"password,omitempty"`
	PasswordDPAPI string `json:"password_dpapi,omitempty"`
	// PasswordNext is a new password being rotated in (see the rotation in
	// package db): kept until the server confirms the change.
	PasswordNext      string `json:"password_next,omitempty"`
	PasswordNextDPAPI string `json:"password_next_dpapi,omitempty"`
	// CreatedLogin is true when the configuration screen created the login;
	// the bridge then rotates its password itself.
	CreatedLogin      bool      `json:"created_login,omitempty"`
	PasswordRotatedAt time.Time `json:"password_rotated_at,omitempty"`
	// Selection is what the customer chose on the configuration screen.
	Selection *Selection `json:"selection,omitempty"`
	// Encrypt is the connection's TLS mode: "true", "false" or "disable"
	// (SQL Server's own settings); empty means "true".
	Encrypt string `json:"encrypt,omitempty"`
	// TrustServerCertificate accepts the server's certificate without
	// checking it (a self-signed certificate on a local server).
	TrustServerCertificate bool `json:"trust_server_certificate,omitempty"`
}

// Load reads and checks the configuration file at path.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.RelayURL == "" {
		c.RelayURL = DefaultRelayURL
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

// Validate checks the configuration is complete and consistent.
func (c *Config) Validate() error {
	if !strings.HasPrefix(c.RelayURL, "https://") && !strings.HasPrefix(c.RelayURL, "http://localhost") &&
		!strings.HasPrefix(c.RelayURL, "http://127.0.0.1") {
		return errors.New("relay_url must be https")
	}
	if c.EnrollmentToken == "" && c.BridgeToken == "" {
		return errors.New("no credential: neither enrollment_token nor bridge_token is set")
	}
	seen := map[string]bool{}
	for i, conn := range c.Connections {
		if !validName(conn.Name) {
			return fmt.Errorf("connections[%d]: name must be letters, digits, - or _", i)
		}
		if seen[conn.Name] {
			return fmt.Errorf("connections[%d]: duplicate name %q", i, conn.Name)
		}
		seen[conn.Name] = true
		if conn.Type != "mssql" {
			return fmt.Errorf("connection %q: unsupported type %q", conn.Name, conn.Type)
		}
		if conn.Server == "" || conn.Database == "" {
			return fmt.Errorf("connection %q: server and database are required", conn.Name)
		}
		switch conn.Auth {
		case "", "sql":
			if conn.User == "" {
				return fmt.Errorf("connection %q: user is required", conn.Name)
			}
		case "windows":
		default:
			return fmt.Errorf("connection %q: auth must be \"sql\" or \"windows\"", conn.Name)
		}
	}
	return nil
}

func validName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			return false
		}
	}
	return true
}

// Save writes the configuration to path atomically, readable by its owner
// only (0600 on Linux; on Windows the installer protects the file).
func (c *Config) Save(path string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Selection is the objects a connection's login was granted, as chosen on the
// configuration screen.
type Selection struct {
	// Product is the product the screen detected (e.g. "benefit"), if any.
	Product     string `json:"product,omitempty"`
	ProductName string `json:"product_name,omitempty"`
	// CatalogVersion is the detection catalog the screen used.
	CatalogVersion string `json:"catalog_version,omitempty"`
	// Objects are the granted tables and functions.
	Objects []Grant `json:"objects"`
	// Known are the catalog's objects when the screen last ran, so objects
	// a newer catalog adds are shown as new, never ticked silently.
	Known     []string  `json:"known,omitempty"`
	AppliedAt time.Time `json:"applied_at"`
	// Files is where the product keeps attached files' contents, set when
	// its table was granted: the bridge's fetch_file reads only there.
	Files *Files `json:"files,omitempty"`
}

// Files names the table holding attached files' contents: one file is the
// row whose KeyColumn equals its key, its bytes in DataColumn.
type Files struct {
	Database   string `json:"database,omitempty"` // empty: the connection's own
	Schema     string `json:"schema"`
	Table      string `json:"table"`
	KeyColumn  string `json:"key_column"`
	DataColumn string `json:"data_column"`
}

// Grant is one object of a selection.
type Grant struct {
	// Database, when set, is another database on the same server (the
	// grant is made to the login's user there).
	Database string `json:"database,omitempty"`
	Schema   string `json:"schema"`
	Name     string `json:"name"`
	// Kind is "table", "function" (scalar: EXECUTE) or "table_function"
	// (SELECT).
	Kind  string `json:"kind"`
	Read  bool   `json:"read"`
	Write bool   `json:"write,omitempty"`
	// Columns limits Read to these columns; empty means the whole table.
	Columns []string `json:"columns,omitempty"`
}

// Key names an object as schema.name, or database.schema.name for one in
// another database.
func (g Grant) Key() string {
	if g.Database != "" {
		return g.Database + "." + g.Schema + "." + g.Name
	}
	return g.Schema + "." + g.Name
}

// SetPassword stores the login's password, protected where the platform can.
func (c *Connection) SetPassword(p string) error {
	return setSecret(p, &c.Password, &c.PasswordDPAPI)
}

// Secret returns the login's password.
func (c *Connection) Secret() (string, error) {
	return getSecret(c.Password, c.PasswordDPAPI)
}

// SetNextPassword stores a password being rotated in ("" clears it).
func (c *Connection) SetNextPassword(p string) error {
	return setSecret(p, &c.PasswordNext, &c.PasswordNextDPAPI)
}

// NextSecret returns the password being rotated in, or "".
func (c *Connection) NextSecret() (string, error) {
	return getSecret(c.PasswordNext, c.PasswordNextDPAPI)
}

func setSecret(p string, plain, protected *string) error {
	*plain, *protected = "", ""
	if p == "" {
		return nil
	}
	if secret.Available() {
		b, err := secret.Protect(p)
		if err != nil {
			return err
		}
		*protected = b
		return nil
	}
	*plain = p
	return nil
}

func getSecret(plain, protected string) (string, error) {
	if protected != "" {
		return secret.Unprotect(protected)
	}
	return plain, nil
}

// SharesLogin reports whether two connections use the same SQL login the
// setup created on the same server (several databases on one server share
// the bridge's "askchief" login, each with its own user and grants): its
// password is one, so it is reused and rotated for all of them together.
func (c Connection) SharesLogin(o Connection) bool {
	return !strings.EqualFold(c.Name, o.Name) && c.CreatedLogin && o.CreatedLogin &&
		c.Auth != "windows" && o.Auth != "windows" &&
		strings.EqualFold(c.Server, o.Server) && c.Port == o.Port && strings.EqualFold(c.User, o.User)
}

// ShareRotation gives every connection sharing connection i's login the
// password i was rotated to, and returns their indexes.
func (cfg *Config) ShareRotation(i int) ([]int, error) {
	pw, err := cfg.Connections[i].Secret()
	if err != nil {
		return nil, err
	}
	var out []int
	for j := range cfg.Connections {
		if j == i || !cfg.Connections[i].SharesLogin(cfg.Connections[j]) {
			continue
		}
		if err := cfg.Connections[j].SetPassword(pw); err != nil {
			return out, err
		}
		cfg.Connections[j].SetNextPassword("") //nolint:errcheck
		cfg.Connections[j].PasswordRotatedAt = cfg.Connections[i].PasswordRotatedAt
		out = append(out, j)
	}
	return out, nil
}
