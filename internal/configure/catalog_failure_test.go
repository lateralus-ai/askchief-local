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
