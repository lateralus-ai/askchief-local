// Package diag collects the bridge's own logs for Ask Chief's support, when a
// platform admin asks (the relay's `bridge/diagnostics`): never query results
// or parameters (the bridge never logs them), and with credentials removed.
package diag

import (
	"bytes"
	"compress/gzip"
	"os"
	"regexp"
	"sort"
	"strings"
)

// DefaultMax is how much log text is sent at most (the newest), before
// compression.
const DefaultMax = 2 << 20

var patterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|enrollment_token|api[_-]?key)\s*["']?\s*[=:]\s*["']?)[^\s"',;}]+`),
	regexp.MustCompile(`\bACB(-[A-Z0-9]{4}){5}\b`),
	// A URL's user:password@.
	regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s/:@]+:)[^\s/@]+@`),
}

// Redact removes credentials from text: the known secrets (the bridge's token,
// the connections' passwords) wherever they appear, then anything that looks
// like one.
func Redact(text string, secrets []string) string {
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, s := range secrets {
		if len(s) >= 4 {
			text = strings.ReplaceAll(text, s, "[redacted]")
		}
	}
	for _, re := range patterns {
		text = re.ReplaceAllString(text, "${1}[redacted]")
	}
	return text
}

// Collect reads the log files (oldest first: bridge.log.1, bridge.log), keeps
// the newest max bytes, redacts them and gzips them after header. It reports
// the gzip bytes, whether it cut the logs, and the uncompressed size.
func Collect(logs []string, header string, secrets []string, max int) ([]byte, bool, int) {
	if max <= 0 {
		max = DefaultMax
	}
	var all bytes.Buffer
	for _, p := range logs {
		b, err := os.ReadFile(p)
		if err == nil {
			all.Write(b)
		}
	}
	text := all.Bytes()
	truncated := false
	if len(text) > max {
		text = text[len(text)-max:]
		if i := bytes.IndexByte(text, '\n'); i >= 0 && i < len(text)-1 {
			text = text[i+1:] // start on a whole line
		}
		truncated = true
	}
	out := Redact(header+"\n"+string(text), secrets)
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(out)) //nolint:errcheck
	w.Close()            //nolint:errcheck
	return gz.Bytes(), truncated, len(out)
}
