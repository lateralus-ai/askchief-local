package configure

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
)

// flaky fails its first n round trips as unreachable, then asks next.
type flaky struct {
	n    int
	next http.RoundTripper
}

func (f *flaky) RoundTrip(r *http.Request) (*http.Response, error) {
	if f.n > 0 {
		f.n--
		return nil, errors.New("dial tcp: lookup relay.askchief.ai: no such host")
	}
	return f.next.RoundTrip(r)
}

// An enrolled bridge that can't reach Ask Chief gets an error, never the
// built-in example, and the error isn't kept: the next look asks the relay
// again, which here says the bridge was revoked (the failure matrix's
// "catalog, unreachable then revoked").
func TestTheSessionAsksAgainAfterAskChiefWasOutOfReach(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	s := &Session{Cfg: &config.Config{RelayURL: srv.URL, BridgeToken: "tok"},
		HTTP: &http.Client{Transport: &flaky{n: 1, next: srv.Client().Transport}}}
	if c, _, err := s.Catalog(context.Background()); c != nil || !errors.Is(err, catalog.ErrUnreachable) {
		t.Fatalf("unreachable: %v %v", c, err)
	}
	if _, _, err := s.Catalog(context.Background()); !errors.Is(err, catalog.ErrRevoked) {
		t.Fatalf("asked again: %v", err)
	}
	if _, _, err := s.Catalog(context.Background()); !errors.Is(err, catalog.ErrRevoked) {
		t.Fatalf("an error is never kept as the catalog: %v", err)
	}
}

// held blocks each round trip until release is closed.
type held struct {
	started chan struct{}
	release chan struct{}
}

func (h *held) RoundTrip(r *http.Request) (*http.Response, error) {
	close(h.started)
	<-h.release
	return nil, errors.New("dial tcp: i/o timeout")
}

// The catalog's fetch (up to its timeout) never holds the session's lock:
// the screen reading the databases meanwhile doesn't wait on it.
func TestTheScreenNeverWaitsOnTheCatalogsFetch(t *testing.T) {
	h := &held{started: make(chan struct{}), release: make(chan struct{})}
	s := &Session{Cfg: &config.Config{RelayURL: "https://relay.example", BridgeToken: "tok", Connections: []config.Connection{{Name: "A", Type: "mssql", Server: "s", Database: "A", Auth: "windows"}}},
		HTTP: &http.Client{Transport: h}}
	done := make(chan error)
	go func() {
		_, _, err := s.Catalog(context.Background())
		done <- err
	}()
	<-h.started
	if got := s.Connections(); len(got) != 1 { // would block until release
		t.Fatalf("%+v", got)
	}
	close(h.release)
	if err := <-done; !errors.Is(err, catalog.ErrUnreachable) {
		t.Fatalf("%v", err)
	}
}
