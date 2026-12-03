package catalog

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// FuzzParse: any catalog bytes parse or fail cleanly, never panic.
func FuzzParse(f *testing.F) {
	f.Add([]byte(sample))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"products":[{"fingerprint":[],"min_match":-1}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := Parse(b)
		if err == nil && c == nil {
			t.Fatal("nil catalog without an error")
		}
		if err == nil {
			// Detection over a parsed catalog must not panic either.
			_ = c.Detect([]string{"A", "B", "C", "PAY", "HLP_X"})
		}
	})
}

// FuzzOpenTampered: a signed catalog opens only with exactly the bytes that
// were signed; any other payload, signature or envelope is refused.
func FuzzOpenTampered(f *testing.F) {
	trusted, seed := fuzzKey()
	env, err := Sign("test", seed, []byte(sample))
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte(sample), env.Signature, "test")
	f.Add([]byte(sample+" "), env.Signature, "test")
	f.Add([]byte(`{}`), "", "")
	f.Fuzz(func(t *testing.T, payload []byte, sig, keyID string) {
		e := Envelope{KeyID: keyID, Payload: base64.StdEncoding.EncodeToString(payload), Signature: sig}
		_, err := open(e, trusted)
		genuine := keyID == "test" && sig == env.Signature && bytes.Equal(payload, []byte(sample))
		if err == nil && !genuine {
			t.Fatalf("opened a catalog that was not signed: key %q, sig %q, payload %q", keyID, sig, payload)
		}
	})
}

// FuzzEnvelopeJSON: an envelope file of any shape is refused cleanly.
func FuzzEnvelopeJSON(f *testing.F) {
	trusted, seed := fuzzKey()
	env, _ := Sign("test", seed, []byte(sample))
	good, _ := json.Marshal(env)
	f.Add(good)
	f.Add([]byte(`{"key_id":"test","payload":"!!","signature":"??"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		var e Envelope
		if json.Unmarshal(b, &e) != nil {
			return
		}
		if _, err := open(e, trusted); err == nil && !(e.KeyID == env.KeyID && e.Payload == env.Payload && e.Signature == env.Signature) {
			// base64 has more than one encoding of the same bytes only when
			// padding differs; decoded payload and signature must match.
			p, _ := base64.StdEncoding.DecodeString(e.Payload)
			if !bytes.Equal(p, []byte(sample)) {
				t.Fatalf("opened an envelope that was not signed: %q", b)
			}
		}
	})
}

// fuzzKey is testKey without a *testing.T, for fuzz setup.
func fuzzKey() (string, []byte) {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return "test:" + base64.StdEncoding.EncodeToString(pub), seed
}

// FuzzLike: any name and pattern match or not, never panic; a pattern with
// no special characters matches only itself.
func FuzzLike(f *testing.F) {
	for _, p := range []string{"HLP[_]%", "[", "[]", "[]]", "[^]", "a[b", "%[a-", "[z-a]", "_%[^x]%"} {
		f.Add("HLP_WORK_001", p)
	}
	f.Fuzz(func(t *testing.T, s, p string) {
		_ = Like(s, p)
		if !strings.ContainsAny(p, "%_[") && Like(s, p) != strings.EqualFold(s, p) && len(s) == len(p) {
			t.Fatalf("plain pattern %q vs %q", p, s)
		}
	})
}
