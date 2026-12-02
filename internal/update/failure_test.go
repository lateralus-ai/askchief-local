package update

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The update download's failure matrix (docs/failure-matrix.md, "Updates"):
// every answer but the file itself is an error, which the updater records
// as a failed update (TestReleasesThatDoNotVerifyAreRefused) and never
// installs.
func TestDownloadFailures(t *testing.T) {
	mux := http.NewServeMux()
	for _, code := range []int{401, 403, 404, 409, 410, 500, 502, 503} {
		mux.HandleFunc(fmt.Sprintf("/%d", code), func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
	}
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("binary")) })                 //nolint:errcheck
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(strings.Repeat("x", 65))) }) //nolint:errcheck
	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := HTTPFetcher{Client: srv.Client()}
	if b, err := f.Fetch(context.Background(), srv.URL+"/ok", 64); err != nil || string(b) != "binary" {
		t.Fatalf("ok: %q %v", b, err)
	}
	for _, code := range []int{401, 403, 404, 409, 410, 500, 502, 503} {
		if _, err := f.Fetch(context.Background(), fmt.Sprintf("%s/%d", srv.URL, code), 64); err == nil || !strings.Contains(err.Error(), http.StatusText(code)) {
			t.Errorf("%d: %v", code, err)
		}
	}
	if _, err := f.Fetch(context.Background(), srv.URL+"/big", 64); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("too large: %v", err)
	}
	// Unreachable (loopback, nothing listening).
	if _, err := f.Fetch(context.Background(), "http://127.0.0.1:1/", 64); err == nil {
		t.Error("unreachable: no error")
	}
}
