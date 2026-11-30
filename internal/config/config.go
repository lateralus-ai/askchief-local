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
	// Connections are the local databases this bridge may read.
	Connections []Connection `json:"connections"`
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
	User     string `json:"user"`
	Password string `json:"password"`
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
		if conn.Server == "" || conn.Database == "" || conn.User == "" {
			return fmt.Errorf("connection %q: server, database and user are required", conn.Name)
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
