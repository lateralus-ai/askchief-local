package diag

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestCredentialsAreRedacted(t *testing.T) {
	text := strings.Join([]string{
		`level=INFO msg=connected token=abc123secretXYZ`,
		`level=WARN msg="login failed" password="hunter2!"`,
		`Authorization: Bearer eyJhbGciOiJSUzI1NiJ9.payload.sig`,
		`setup code ACB-ABCD-EFGH-JKLM-NPQR-STUV`,
		`dsn: sqlserver://user:Pa55word@host the-bridge-token-value`,
		`api_key: sk-live-1234567890`,
		`proxy https://bob:Unknown-Secret-9@proxy.local:3128`,
	}, "\n")
	got := Redact(text, []string{"the-bridge-token-value", "Pa55word", ""})
	for _, leak := range []string{"abc123secretXYZ", "hunter2", "eyJhbGciOiJSUzI1NiJ9", "ACB-ABCD", "Pa55word", "the-bridge-token-value", "sk-live", "Unknown-Secret-9"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q left in:\n%s", leak, got)
		}
	}
	if !strings.Contains(got, "msg=connected") || !strings.Contains(got, `msg="login failed"`) {
		t.Errorf("redacted too much:\n%s", got)
	}
}

func TestCollectKeepsTheNewestLinesUnderTheCap(t *testing.T) {
	dir := t.TempDir()
	old, cur := filepath.Join(dir, "bridge.log.1"), filepath.Join(dir, "bridge.log")
	os.WriteFile(old, []byte(strings.Repeat("old line\n", 1000)), 0o600)
	os.WriteFile(cur, []byte("new line password=secret1\nlast line\n"), 0o600)
	gz, truncated, size := Collect([]string{old, cur, filepath.Join(dir, "missing")}, "header", []string{"secret1"}, 100)
	text := gunzip(t, gz)
	if !truncated || size != len(text) {
		t.Fatalf("truncated %v size %d len %d", truncated, size, len(text))
	}
	if !strings.HasPrefix(text, "header\n") || !strings.HasSuffix(text, "last line\n") {
		t.Fatalf("text:\n%s", text)
	}
	if strings.Contains(text, "secret1") {
		t.Fatal("a password was sent")
	}
	// The cap is on the log text read; a redaction can lengthen it a little.
	if len(text) > 100+len("header\n")+len("[redacted]") {
		t.Fatalf("over the cap: %d", len(text))
	}
}

func TestCollectWithoutLogs(t *testing.T) {
	gz, truncated, _ := Collect(nil, "header", nil, 0)
	if truncated || gunzip(t, gz) != "header\n" {
		t.Fatal("no logs: the header alone")
	}
}
