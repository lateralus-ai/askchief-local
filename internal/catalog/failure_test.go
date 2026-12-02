package catalog

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The catalog fetch's failure matrix (docs/failure-matrix.md, "Catalog").

// newer is a catalog from a newer Ask Chief: fields this bridge doesn't know
// at every level (the catalog, a product, an object, a module, an exclude).
const newer = `{"version":"t2","type":"mssql","technical":["HLP_%"],"added_later":{"x":1},"products":[
 {"id":"erp","name":"An ERP","fingerprint":["A","B","C","D"],"min_match":3,"icon":"erp.svg",
  "modules":[{"id":"m","name":"Main","order":3}],
  "exclude":[{"pattern":"USR%","reason":"accounts","severity":"high"}],
  "objects":[{"name":"A","module":"m","pretick":true,"since":"2027"},{"name":"PAY","sensitive":"payroll"}]}]}`

// signedWith signs payload with the test key, bypassing Sign's strict check
// (a newer Ask Chief's signer knows the newer fields).
func signedWith(t *testing.T, payload string) Envelope {
	t.Helper()
	_, seed := testKey(t)
	env, err := Sign("test", seed, []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if payload != sample {
		env = rawSign(t, seed, payload)
	}
	return env
}

func TestACatalogFromANewerAskChiefStillDetects(t *testing.T) {
	trusted, _ := testKey(t)
	c, err := open(signedWith(t, newer), trusted)
	if err != nil {
		t.Fatalf("a catalog with newer fields is refused: %v", err)
	}
	if m := c.Detect([]string{"A", "B", "C"}); m == nil || m.Product.ID != "erp" {
		t.Errorf("not detected: %+v", m)
	}
	if c.Products[0].Exclude[0].Reason != "accounts" {
		t.Errorf("the fields it knows are kept: %+v", c.Products[0].Exclude)
	}
}

// unreachable is a client whose every dial fails as err.
func unreachable(err error) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, err
	}}}
}

func TestCatalogFetchFailures(t *testing.T) {
	trusted, _ := testKey(t)
	good := signedWith(t, sample)
	body := func(v any) func(w http.ResponseWriter) {
		return func(w http.ResponseWriter) { json.NewEncoder(w).Encode(v) } //nolint:errcheck
	}
	status := func(code int) func(w http.ResponseWriter) {
		return func(w http.ResponseWriter) { http.Error(w, `{"error":"x"}`, code) }
	}
	tampered := good
	tampered.Signature = base64.StdEncoding.EncodeToString(make([]byte, 64))
	unknownKey := good
	unknownKey.KeyID = "retired-2025"
	other := signedWith(t, strings.Replace(sample, `"type":"mssql"`, `"type":"oracle"`, 1))
	withNewerEnvelope := map[string]any{"key_id": good.KeyID, "payload": good.Payload, "signature": good.Signature, "expires": "2027-01-01"}

	for _, c := range []struct {
		name   string
		answer func(w http.ResponseWriter)
		client *http.Client
		ctx    func() (context.Context, context.CancelFunc)
		// source: Load's source ("" when it errs); revoked: the error is
		// ErrRevoked; says: in the error (or the source).
		source  string
		revoked bool
		says    string
	}{
		{name: "success", answer: body(good), source: "relay"},
		{name: "newer catalog fields", answer: body(signedWith(t, newer)), source: "relay"},
		{name: "newer envelope fields", answer: body(withNewerEnvelope), source: "relay"},
		{name: "401 revoked token", answer: status(401), revoked: true, says: "revoked"},
		{name: "403 refused token", answer: status(403), revoked: true, says: "revoked"},
		{name: "404 no catalog for the type", answer: status(404), says: "no list of known systems"},
		{name: "409", answer: status(409), says: "409"},
		{name: "410", answer: status(410), says: "410"},
		{name: "500", answer: status(500), says: "try again"},
		{name: "503 no signing key", answer: status(503), says: "503"},
		{name: "malformed body", answer: func(w http.ResponseWriter) { w.Write([]byte("<html>gateway</html>")) }, says: "couldn't be read"}, //nolint:errcheck
		{name: "badly signed", answer: body(tampered), says: "signature"},
		{name: "unknown signing key", answer: body(unknownKey), says: "retired-2025"},
		{name: "unsigned", answer: body(Envelope{Payload: good.Payload}), says: "signature"},
		{name: "another bridge type", answer: body(other), says: "oracle"},
		{name: "DNS", client: unreachable(&net.DNSError{Err: "no such host", Name: "relay.askchief.ai", IsNotFound: true}), source: "built-in (can't reach Ask Chief", says: "no such host"},
		{name: "connection refused", client: unreachable(errors.New("connect: connection refused")), source: "built-in (can't reach Ask Chief", says: "refused"},
		{name: "timeout", answer: body(good), ctx: func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, source: "built-in (can't reach Ask Chief", says: "deadline exceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("type") != "mssql" {
					t.Errorf("asked %s with %q", r.URL, r.Header.Get("Authorization"))
				}
				c.answer(w)
			}))
			defer srv.Close()
			client := srv.Client()
			if c.client != nil {
				client = c.client
			}
			ctx, cancel := context.Background(), func() {}
			if c.ctx != nil {
				ctx, cancel = c.ctx()
			}
			defer cancel()
			cat, src, err := load(ctx, client, srv.URL, "tok", "mssql", trusted)
			if c.source == "" {
				// The relay answered, and not with a catalog: an error,
				// never the built-in example in its place.
				if err == nil || cat != nil {
					t.Fatalf("no error: %q %v", src, cat)
				}
				if errors.Is(err, ErrRevoked) != c.revoked {
					t.Errorf("revoked %v: %v", c.revoked, err)
				}
				if !strings.Contains(err.Error(), c.says) {
					t.Errorf("%q doesn't say %q", err, c.says)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(src, c.source) || !strings.Contains(src, c.says) {
				t.Errorf("source %q, want %q … %q", src, c.source, c.says)
			}
			if FellBack(src) != strings.HasPrefix(c.source, "built-in (") {
				t.Errorf("FellBack(%q)", src)
			}
		})
	}
}

func TestATLSFailureIsUnreachable(t *testing.T) {
	trusted, _ := testKey(t)
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	// A client that doesn't trust the test server's certificate.
	_, src, err := load(context.Background(), &http.Client{}, srv.URL, "tok", "mssql", trusted)
	if err != nil || !FellBack(src) || !strings.Contains(src, "certificate") {
		t.Errorf("%q %v", src, err)
	}
}

func TestNoTokenYetIsTheBuiltInExample(t *testing.T) {
	c, src, err := Load(context.Background(), unreachable(errors.New("never dialled")), "https://relay.invalid", "", "mssql")
	if err != nil || src != "built-in" || c.Version != "builtin-example-1" || FellBack(src) {
		t.Errorf("%q %v", src, err)
	}
}

// rawSign signs payload as is.
func rawSign(t *testing.T, seed []byte, payload string) Envelope {
	t.Helper()
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), []byte(payload))
	return Envelope{KeyID: "test", Payload: base64.StdEncoding.EncodeToString([]byte(payload)), Signature: base64.StdEncoding.EncodeToString(sig)}
}
