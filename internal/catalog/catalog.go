// Package catalog is the detection catalog: for each product a bridge type
// can recognise (e.g. an ERP on SQL Server), its fingerprint tables and what
// the configuration screen proposes — the tables to pre-tick, the columns of
// tables that mix needed data with personal data, and the sensitive objects
// shown unticked with the reason.
//
// The catalog comes from Ask Chief's relay, signed with an ed25519 key whose
// public half is built into the bridge; a copy built into the binary (a
// generic example only) is used only before the bridge is enrolled. The catalog
// only ever proposes: what is granted is what the customer ticks.
package catalog

import (
	"crypto/ed25519"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
)

// Catalog is the detection catalog for one bridge type.
type Catalog struct {
	// Version identifies the catalog (e.g. "2026-12-01.1").
	Version string `json:"version"`
	// Type is the bridge type it is for ("mssql").
	Type     string    `json:"type"`
	Products []Product `json:"products"`
	// Technical are name patterns (SQL LIKE syntax: % and _) of tables the
	// screen hides behind "Show technical tables", for every product.
	Technical []string `json:"technical,omitempty"`
}

// Product is one recognisable product.
type Product struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Fingerprint: the product is detected when at least MinMatch of these
	// tables exist in the database.
	Fingerprint []string `json:"fingerprint"`
	MinMatch    int      `json:"min_match"`
	Modules     []Module `json:"modules"`
	Objects     []Object `json:"objects"`
	// Technical adds name patterns hidden behind "Show technical tables".
	Technical []string `json:"technical,omitempty"`
	// Files, when set, is where the product keeps the contents of files
	// attached to its records: the bridge's fetch_file reads one by its key.
	Files *Files `json:"files,omitempty"`
	// PretickRest: the first time, every table the catalog doesn't name that
	// holds rows, isn't technical and isn't excluded is pre-ticked too.
	PretickRest bool `json:"pretick_rest,omitempty"`
	// Exclude: tables the catalog doesn't name that match one of these are
	// shown unticked with its reason, as a sensitive object is, and never
	// pre-ticked.
	Exclude []Pattern `json:"exclude,omitempty"`
}

// Pattern is a table name pattern (SQL LIKE syntax: % and _, compared
// case-insensitively) with the reason tables matching it are left out.
type Pattern struct {
	Pattern string `json:"pattern"`
	Reason  string `json:"reason"`
}

// Files names the table holding attached files' contents, by its key and
// data columns; it may be in another database on the same server.
type Files struct {
	Database   string `json:"database,omitempty"`
	Schema     string `json:"schema,omitempty"` // default "dbo"
	Table      string `json:"table"`
	KeyColumn  string `json:"key_column"`
	DataColumn string `json:"data_column"`
}

// Module groups objects on the screen.
type Module struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Description is a plain line shown beside the module when nothing else
	// needs saying about it (what the module holds).
	Description string `json:"description,omitempty"`
}

// Object is the catalog's proposal for one table or function.
type Object struct {
	// Database, when set, is another database on the same server that holds
	// this object (e.g. a product's file store); its grants are made there.
	Database string `json:"database,omitempty"`
	Schema   string `json:"schema,omitempty"` // default "dbo"
	Name     string `json:"name"`
	Module   string `json:"module,omitempty"`
	// Purpose is a short line on what the object holds.
	Purpose string `json:"purpose,omitempty"`
	// Pretick: Read is ticked the first time the screen runs.
	Pretick bool `json:"pretick,omitempty"`
	// Columns: when set, only these columns are pre-ticked (a partial
	// grant).
	Columns []string `json:"columns,omitempty"`
	// ExcludeColumns: every column but these is pre-ticked (a partial
	// grant), each shown with its reason.
	ExcludeColumns []Reasoned `json:"exclude_columns,omitempty"`
	// Sensitive, when set, is why the object is shown unticked.
	Sensitive string `json:"sensitive,omitempty"`
}

// Reasoned is a name with the reason it is left out.
type Reasoned struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// SchemaOrDefault is the object's schema, "dbo" by default.
func (o Object) SchemaOrDefault() string {
	if o.Schema == "" {
		return "dbo"
	}
	return o.Schema
}

// Key names the object as schema.name, or database.schema.name for an
// object in another database.
func (o Object) Key() string {
	if o.Database != "" {
		return o.Database + "." + o.SchemaOrDefault() + "." + o.Name
	}
	return o.SchemaOrDefault() + "." + o.Name
}

// OtherDatabases lists the other databases the product's objects are in.
func (p *Product) OtherDatabases() []string {
	seen := map[string]bool{}
	var out []string
	for _, o := range p.Objects {
		if o.Database != "" && !seen[strings.ToLower(o.Database)] {
			seen[strings.ToLower(o.Database)] = true
			out = append(out, o.Database)
		}
	}
	sort.Strings(out)
	return out
}

// Envelope is the signed form the relay serves.
type Envelope struct {
	KeyID string `json:"key_id"`
	// Payload is the catalog's JSON, base64 encoded; Signature is the
	// ed25519 signature of those exact (decoded) bytes, base64 encoded.
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// TrustedKeys are the public keys catalogs may be signed with, as
// "key_id:base64" separated by commas. It can be replaced at build time
// (-ldflags "-X github.com/lateralus-ai/askchief-local/internal/catalog.TrustedKeys=…").
var TrustedKeys = "pilot-2026-12:rMBJDUKl7ME85cwWTn1GzrXRDz2hUrgYFo9A3XvHftg="

// ErrSignature means a catalog's signature didn't verify.
var ErrSignature = errors.New("the catalog's signature does not verify")

// Open verifies a signed catalog against the trusted keys and parses it.
func Open(env Envelope) (*Catalog, error) {
	return open(env, TrustedKeys)
}

func open(env Envelope, trusted string) (*Catalog, error) {
	var key ed25519.PublicKey
	for _, k := range strings.Split(trusted, ",") {
		id, b64, ok := strings.Cut(strings.TrimSpace(k), ":")
		if !ok || id != env.KeyID {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("trusted key %q is malformed", id)
		}
		key = b
	}
	if key == nil {
		return nil, fmt.Errorf("%w: unknown key %q", ErrSignature, env.KeyID)
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, fmt.Errorf("%w: payload is not base64", ErrSignature)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil || !ed25519.Verify(key, payload, sig) {
		return nil, ErrSignature
	}
	return Parse(payload)
}

// Sign makes the signed envelope for a catalog's JSON (used by Ask Chief's
// tooling; the bridge only verifies).
func Sign(keyID string, seed []byte, payload []byte) (Envelope, error) {
	if len(seed) != ed25519.SeedSize {
		return Envelope{}, errors.New("the signing key must be a 32-byte ed25519 seed")
	}
	if _, err := parse(payload, true); err != nil {
		return Envelope{}, err
	}
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), payload)
	return Envelope{
		KeyID:     keyID,
		Payload:   base64.StdEncoding.EncodeToString(payload),
		Signature: base64.StdEncoding.EncodeToString(sig),
	}, nil
}

// Parse reads a catalog's JSON and checks it. Fields this bridge doesn't
// know are ignored: a catalog written for newer bridges (a field added since
// this one was built) still detects what this bridge understands of it.
// Signing (Sign) is strict instead, so a mistyped field never ships.
func Parse(b []byte) (*Catalog, error) { return parse(b, false) }

func parse(b []byte, strict bool) (*Catalog, error) {
	var c Catalog
	dec := json.NewDecoder(strings.NewReader(string(b)))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	if c.Version == "" || c.Type == "" {
		return nil, errors.New("catalog: version and type are required")
	}
	for _, p := range c.Products {
		if p.ID == "" || p.Name == "" || len(p.Fingerprint) == 0 {
			return nil, fmt.Errorf("catalog: product %q needs an id, a name and a fingerprint", p.ID)
		}
		if p.MinMatch <= 0 || p.MinMatch > len(p.Fingerprint) {
			return nil, fmt.Errorf("catalog: product %q: min_match must be between 1 and the fingerprint's size", p.ID)
		}
		for _, o := range p.Objects {
			if o.Name == "" {
				return nil, fmt.Errorf("catalog: product %q has an object without a name", p.ID)
			}
			if len(o.Columns) > 0 && len(o.ExcludeColumns) > 0 {
				return nil, fmt.Errorf("catalog: %s: columns and exclude_columns are exclusive", o.Key())
			}
		}
		for _, e := range p.Exclude {
			if e.Pattern == "" || e.Reason == "" {
				return nil, fmt.Errorf("catalog: product %q: each exclude needs a pattern and a reason", p.ID)
			}
		}
		if f := p.Files; f != nil && (f.Table == "" || f.KeyColumn == "" || f.DataColumn == "") {
			return nil, fmt.Errorf("catalog: product %q: files needs a table, a key_column and a data_column", p.ID)
		}
	}
	return &c, nil
}

//go:embed bundled/*.json
var bundled embed.FS

// Bundled is the catalog built into the binary for a bridge type: a generic
// example, used only before the bridge is enrolled (no token to ask the
// relay with).
func Bundled(bridgeType string) (*Catalog, error) {
	b, err := bundled.ReadFile(path.Join("bundled", bridgeType+".json"))
	if err != nil {
		return nil, fmt.Errorf("no built-in catalog for %q", bridgeType)
	}
	return Parse(b)
}

// Match is a detected product.
type Match struct {
	Product *Product
	// Found and Of: how many fingerprint tables exist, of how many.
	Found, Of int
}

// Detect finds the product whose fingerprint best matches the tables present
// (names compared case-insensitively, any schema), or nil.
func (c *Catalog) Detect(tables []string) *Match {
	present := map[string]bool{}
	for _, t := range tables {
		present[strings.ToLower(t)] = true
	}
	var best *Match
	for i := range c.Products {
		p := &c.Products[i]
		n := 0
		for _, f := range p.Fingerprint {
			if present[strings.ToLower(f)] {
				n++
			}
		}
		if n < p.MinMatch {
			continue
		}
		m := &Match{Product: p, Found: n, Of: len(p.Fingerprint)}
		if best == nil || float64(n)/float64(m.Of) > float64(best.Found)/float64(best.Of) {
			best = m
		}
	}
	return best
}

// Product returns the product with this id, or nil.
func (c *Catalog) Product(id string) *Product {
	for i := range c.Products {
		if c.Products[i].ID == id {
			return &c.Products[i]
		}
	}
	return nil
}

// Keys lists the product's object keys, sorted.
func (p *Product) Keys() []string {
	out := make([]string, 0, len(p.Objects))
	for _, o := range p.Objects {
		out = append(out, o.Key())
	}
	sort.Strings(out)
	return out
}

// IsTechnical reports whether a table name is a technical one (the
// catalog's patterns and the product's).
func (c *Catalog) IsTechnical(p *Product, name string) bool {
	return c.Classifier(p).Technical(name)
}

// Classifier sorts table names by the catalog's patterns: technical ones,
// and those the product excludes. Its patterns are lowered once, so matching
// thousands of tables against them stays cheap.
type Classifier struct {
	technical []string
	exclude   []Pattern
}

// Classifier compiles the catalog's and the product's patterns (p may be
// nil).
func (c *Catalog) Classifier(p *Product) *Classifier {
	cl := &Classifier{}
	if c != nil {
		for _, pat := range c.Technical {
			cl.technical = append(cl.technical, strings.ToLower(pat))
		}
	}
	if p != nil {
		for _, pat := range p.Technical {
			cl.technical = append(cl.technical, strings.ToLower(pat))
		}
		for _, e := range p.Exclude {
			cl.exclude = append(cl.exclude, Pattern{Pattern: strings.ToLower(e.Pattern), Reason: e.Reason})
		}
	}
	return cl
}

// Technical reports whether a table name matches a technical pattern.
func (cl *Classifier) Technical(name string) bool {
	if cl == nil {
		return false
	}
	name = strings.ToLower(name)
	for _, pat := range cl.technical {
		if like(name, pat) {
			return true
		}
	}
	return false
}

// Excluded is the reason of the first exclude pattern a table name matches,
// or "".
func (cl *Classifier) Excluded(name string) string {
	if cl == nil {
		return ""
	}
	name = strings.ToLower(name)
	for _, e := range cl.exclude {
		if like(name, e.Pattern) {
			return e.Reason
		}
	}
	return ""
}

// Like matches s against a SQL LIKE pattern (% any run, _ one character),
// case-insensitively.
func Like(s, pattern string) bool {
	return like(strings.ToLower(s), strings.ToLower(pattern))
}

// like matches lowered s against a lowered pattern, in O(len(s)·len(pattern))
// at worst: on a mismatch it only retries from the last %.
func like(s, pattern string) bool {
	si, pi := 0, 0
	star, mark := -1, 0
	for si < len(s) {
		switch {
		case pi < len(pattern) && pattern[pi] == '%':
			star, mark = pi, si
			pi++
		case pi < len(pattern) && (pattern[pi] == '_' || pattern[pi] == s[si]):
			si++
			pi++
		case star >= 0:
			mark++
			si, pi = mark, star+1
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '%' {
		pi++
	}
	return pi == len(pattern)
}
