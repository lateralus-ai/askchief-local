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
		source           string
		revoked, unreach bool
		says             string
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
		{name: "DNS", client: unreachable(&net.DNSError{Err: "no such host", Name: "relay.askchief.ai", IsNotFound: true}), unreach: true, says: "no such host"},
		{name: "connection refused", client: unreachable(errors.New("connect: connection refused")), unreach: true, says: "refused"},
		{name: "timeout", answer: body(good), ctx: func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, unreach: true, says: "deadline exceeded"},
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
				// Not a catalog from the relay (or no answer at all): an
				// error.
				if err == nil || cat != nil {
					t.Fatalf("no error: %q %v", src, cat)
				}
				if errors.Is(err, ErrRevoked) != c.revoked || errors.Is(err, ErrUnreachable) != c.unreach {
					t.Errorf("revoked %v unreachable %v: %v", c.revoked, c.unreach, err)
				}
				if !strings.Contains(err.Error(), c.says) {
					t.Errorf("%q doesn't say %q", err, c.says)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if src != c.source {
				t.Errorf("source %q, want %q", src, c.source)
			}
		})
	}
}

func TestATLSFailureIsUnreachable(t *testing.T) {
	trusted, _ := testKey(t)
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	// A client that doesn't trust the test server's certificate.
	c, _, err := load(context.Background(), &http.Client{}, srv.URL, "tok", "mssql", trusted)
	if c != nil || !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("%v %v", c, err)
	}
}

// Without a token there is no catalog: the bridge must be enrolled first,
// and the relay isn't asked.
func TestNoTokenYetIsNoCatalog(t *testing.T) {
	c, src, err := Load(context.Background(), unreachable(errors.New("never dialled")), "https://relay.invalid", "", "mssql")
	if c != nil || src != "" || !errors.Is(err, ErrNotEnrolled) || !strings.Contains(err.Error(), "setup code") {
		t.Errorf("%v %q %v", c, src, err)
	}
}

// rawSign signs payload as is.
func rawSign(t *testing.T, seed []byte, payload string) Envelope {
	t.Helper()
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), []byte(payload))
	return Envelope{KeyID: "test", Payload: base64.StdEncoding.EncodeToString([]byte(payload)), Signature: base64.StdEncoding.EncodeToString(sig)}
}
