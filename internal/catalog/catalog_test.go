package catalog

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const sample = `{"version":"t1","type":"mssql","technical":["HLP_%"],"products":[
 {"id":"erp","name":"An ERP","fingerprint":["A","B","C","D"],"min_match":3,
  "modules":[{"id":"m","name":"Main"}],
  "objects":[{"name":"A","module":"m","pretick":true},{"name":"PAY","sensitive":"payroll"}]}]}`

func testKey(t *testing.T) (string, []byte) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return "test:" + base64.StdEncoding.EncodeToString(pub), seed
}

func TestSignAndOpen(t *testing.T) {
	trusted, seed := testKey(t)
	env, err := Sign("test", seed, []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	c, err := open(env, trusted)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != "t1" || len(c.Products) != 1 {
		t.Fatalf("got %+v", c)
	}
}

func TestOpenRefuses(t *testing.T) {
	trusted, seed := testKey(t)
	env, _ := Sign("test", seed, []byte(sample))

	tampered := env
	p, _ := base64.StdEncoding.DecodeString(env.Payload)
	tampered.Payload = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(p), `"pretick":true`, `"pretick":false`, 1)))
	if _, err := open(tampered, trusted); !errors.Is(err, ErrSignature) {
		t.Errorf("tampered payload: %v", err)
	}
	unknown := env
	unknown.KeyID = "other"
	if _, err := open(unknown, trusted); !errors.Is(err, ErrSignature) {
		t.Errorf("unknown key: %v", err)
	}
	_, otherSeed := testKey(t)
	otherSeed[0] ^= 1
	forged, _ := Sign("test", otherSeed, []byte(sample))
	if _, err := open(forged, trusted); !errors.Is(err, ErrSignature) {
		t.Errorf("signed by another key: %v", err)
	}
}

func TestParseChecks(t *testing.T) {
	bad := []string{
		`{"type":"mssql","products":[]}`,
		`{"version":"1","type":"mssql","products":[{"id":"x","name":"X","fingerprint":["A"],"min_match":2}]}`,
		`{"version":"1","type":"mssql","products":[{"id":"x","name":"X","fingerprint":["A"],"min_match":1,"objects":[{"name":"A","columns":["a"],"exclude_columns":[{"name":"b","reason":"r"}]}]}]}`,
		`{"version":"1","type":"mssql","surprise":true,"products":[]}`,
	}
	for _, b := range bad {
		if _, err := Parse([]byte(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
}

func TestDetect(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if m := c.Detect([]string{"a", "B", "c", "X"}); m == nil || m.Product.ID != "erp" || m.Found != 3 || m.Of != 4 {
		t.Errorf("detect: %+v", m)
	}
	if m := c.Detect([]string{"A", "B"}); m != nil {
		t.Errorf("two of four is not enough: %+v", m)
	}
}

func TestLike(t *testing.T) {
	cases := []struct {
		s, p string
		want bool
	}{
		{"HLP_ITEMS", "HLP_%", true}, {"hlp_x", "HLP_%", true}, {"HELP", "HLP_%", false},
		{"USRACTV_LOG", "%_LOG", true}, {"LOGS", "%_LOG", false}, {"AB", "A_", true}, {"A", "A_", false},
	}
	for _, c := range cases {
		if got := Like(c.s, c.p); got != c.want {
			t.Errorf("Like(%q, %q) = %v", c.s, c.p, got)
		}
	}
}

func TestBundled(t *testing.T) {
	c, err := Bundled("mssql")
	if err != nil {
		t.Fatal(err)
	}
	if c.Type != "mssql" || len(c.Products) == 0 {
		t.Fatalf("got %+v", c)
	}
	if _, err := Bundled("oracle"); err == nil {
		t.Error("no built-in catalog for oracle")
	}
}

func TestBuiltinKeyIsWellFormed(t *testing.T) {
	for _, k := range strings.Split(TrustedKeys, ",") {
		_, b64, ok := strings.Cut(k, ":")
		b, err := base64.StdEncoding.DecodeString(b64)
		if !ok || err != nil || len(b) != ed25519.PublicKeySize {
			t.Errorf("trusted key %q is malformed", k)
		}
	}
}

func TestLoadFallsBackToBuiltIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("type") != "mssql" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(Envelope{KeyID: "nope", Payload: "", Signature: ""})
	}))
	defer srv.Close()
	c, src, err := Load(context.Background(), srv.Client(), srv.URL, "tok", "mssql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(src, "built-in (relay:") || c.Version != "builtin-example-1" {
		t.Errorf("an unverifiable catalog falls back to the built-in one: %s %s", src, c.Version)
	}
	if _, src, _ := Load(context.Background(), srv.Client(), srv.URL, "", "mssql"); src != "built-in" {
		t.Errorf("no token yet: %s", src)
	}
}
