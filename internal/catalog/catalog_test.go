package catalog

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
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
	}
	for _, b := range bad {
		if _, err := Parse([]byte(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
	// Signing is strict: a mistyped (unknown) field never ships, though a
	// bridge reading one ignores it (TestACatalogFromANewerAskChiefStillDetects).
	_, seed := testKey(t)
	if _, err := Sign("test", seed, []byte(`{"version":"1","type":"mssql","surprise":true,"products":[]}`)); err == nil {
		t.Error("signed a catalog with an unknown field")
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

func TestBuiltinKeyIsWellFormed(t *testing.T) {
	for _, k := range strings.Split(TrustedKeys, ",") {
		_, b64, ok := strings.Cut(k, ":")
		b, err := base64.StdEncoding.DecodeString(b64)
		if !ok || err != nil || len(b) != ed25519.PublicKeySize {
			t.Errorf("trusted key %q is malformed", k)
		}
	}
}

func TestLikeBacktracks(t *testing.T) {
	cases := []struct {
		s, p string
		want bool
	}{
		{"", "%", true}, {"", "", true}, {"A", "", false}, {"ABCABD", "%AB_", true}, {"ABCABD", "%ABC", false},
		{"AXBXC", "A%B%C", true}, {"AXBX", "A%B%C", false}, {"A_LOG_LOG", "%_LOG", true}, {"WEB_PWD", "%%pwd", true},
		{strings.Repeat("a", 200) + "b", "%a%a%a%a%a%c", false},
	}
	for _, c := range cases {
		if got := Like(c.s, c.p); got != c.want {
			t.Errorf("Like(%q, %q) = %v", c.s, c.p, got)
		}
	}
}

func TestExclude(t *testing.T) {
	c, err := Parse([]byte(`{"version":"1","type":"mssql","technical":["TMP%"],"products":[{"id":"p","name":"P","fingerprint":["A"],"min_match":1,
		"pretick_rest":true,"technical":["%_LOG"],"exclude":[{"pattern":"usr%","reason":"user accounts"},{"pattern":"%PWD%","reason":"passwords"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := c.Product("p")
	if !p.PretickRest {
		t.Error("pretick_rest is read")
	}
	cl := c.Classifier(p)
	if got := cl.Excluded("USRDATA"); got != "user accounts" {
		t.Errorf("USRDATA: %q", got)
	}
	if got := cl.Excluded("web_pwds"); got != "passwords" {
		t.Errorf("web_pwds: %q", got)
	}
	if cl.Excluded("STOCK") != "" || !cl.Technical("tmpx") || !cl.Technical("a_log") || cl.Technical("STOCK") {
		t.Error("classifier")
	}
	if c.Classifier(nil).Excluded("USRDATA") != "" || !c.IsTechnical(nil, "TMP1") || c.IsTechnical(nil, "A_LOG") {
		t.Error("without a product: the catalog's patterns only")
	}
	for _, bad := range []string{`[{"pattern":"","reason":"x"}]`, `[{"pattern":"x%","reason":""}]`} {
		if _, err := Parse([]byte(`{"version":"1","type":"mssql","products":[{"id":"p","name":"P","fingerprint":["A"],"min_match":1,"exclude":` + bad + `}]}`)); err == nil {
			t.Errorf("accepted exclude %s", bad)
		}
	}
}

func BenchmarkClassifier(b *testing.B) {
	c := &Catalog{}
	p := &Product{}
	for i := 0; i < 30; i++ {
		c.Technical = append(c.Technical, fmt.Sprintf("T%d_%%", i))
		p.Exclude = append(p.Exclude, Pattern{Pattern: fmt.Sprintf("%%X%d%%", i), Reason: "r"})
	}
	names := make([]string, 4561)
	for i := range names {
		names[i] = fmt.Sprintf("TABLE_NAME_%d_SOMETHING", i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cl := c.Classifier(p)
		for _, n := range names {
			cl.Technical(n)
			cl.Excluded(n)
		}
	}
}

func TestLikeBracketClasses(t *testing.T) {
	cases := []struct {
		s, p string
		want bool
	}{
		// [_] and [%] are the characters themselves, as SQL Server reads them.
		{"HLP_WORK_001", "HLP[_]%", true}, {"HLPXWORK", "HLP[_]%", false}, {"hlp_x", "HLP[_]%", true},
		{"RATE%", "RATE[%]", true}, {"RATE1", "RATE[%]", false},
		// sets, ranges and negation
		{"T1", "T[0-9]", true}, {"TX", "T[0-9]", false}, {"TB", "T[abc]", true}, {"TD", "T[abc]", false},
		{"TD", "T[^abc]", true}, {"TA", "T[^abc]", false}, {"T5", "T[9-0]", true},
		{"ab", "[a-c][a-c]", true}, {"X_LOG", "%[_]LOG", true}, {"XLOG", "%[_]LOG", false},
		// a [ with no closing ] is just [
		{"A[B", "A[B", true}, {"AB", "A[B", false}, {"A[", "A[", true},
		// [] then ]: the first ] is in the set
		{"A]", "A[]]", true}, {"AB", "A[]]", false},
		// a lone ^ is the character ^
		{"A^", "A[^]", true},
	}
	for _, c := range cases {
		if got := Like(c.s, c.p); got != c.want {
			t.Errorf("Like(%q, %q) = %v, want %v", c.s, c.p, got, c.want)
		}
	}
}
