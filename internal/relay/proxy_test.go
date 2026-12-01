package relay

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/mcp"
)

// connectProxy is an HTTPS proxy as offices run them: it only tunnels
// CONNECT, and counts the tunnels it opened.
type connectProxy struct{ tunnels atomic.Int64 }

func (p *connectProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
		return
	}
	up, err := net.Dial("tcp", r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, _ := w.(http.Hijacker)
	conn, _, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	p.tunnels.Add(1)
	_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	go func() { _, _ = io.Copy(up, conn); up.Close() }()
	go func() { _, _ = io.Copy(conn, up); conn.Close() }()
}

// TestThroughAnHTTPSProxy: enrolling and the tunnel both go through an
// office's HTTPS proxy (CONNECT), to an HTTPS relay.
func TestThroughAnHTTPSProxy(t *testing.T) {
	relay := &fakeRelay{t: t, got: make(chan map[string]any, 16)}
	srv := httptest.NewTLSServer(relay)
	defer srv.Close()
	proxy := &connectProxy{}
	psrv := httptest.NewServer(proxy)
	defer psrv.Close()
	pu, _ := url.Parse(psrv.URL)
	roots := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	tlsConf := &tls.Config{RootCAs: roots}

	creds := &memCreds{enrollment: "enr-1", enrolled: make(chan struct{}), rotated: make(chan struct{})}
	c := &Client{
		RelayURL: srv.URL, Version: "test", Credentials: creds,
		Server: mcp.NewServer("test", []db.Source{src{}}),
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		HTTP:   &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: tlsConf}},
		Dialer: &websocket.Dialer{Proxy: http.ProxyURL(pu), TLSClientConfig: tlsConf, HandshakeTimeout: 10 * time.Second},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	select {
	case <-creds.enrolled:
	case <-ctx.Done():
		t.Fatal("did not enroll through the proxy")
	}
	for {
		select {
		case m := <-relay.got:
			if m["method"] == "bridge/heartbeat" {
				if n := proxy.tunnels.Load(); n < 2 {
					t.Fatalf("the proxy opened %d tunnels; enrolling and the tunnel should each use one", n)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("no heartbeat through the proxy")
		}
	}
}
