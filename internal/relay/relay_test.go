package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/mcp"
	"github.com/lateralus-ai/askchief-local/internal/sqlguard"
)

type memCreds struct {
	mu      sync.Mutex
	token   string
	rotated chan struct{}
}

func (m *memCreds) Token() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.token
}
func (m *memCreds) Rotated(tok string) error {
	m.mu.Lock()
	m.token = tok
	m.mu.Unlock()
	close(m.rotated)
	return nil
}

type src struct{}

func (src) Name() string                                                  { return "erp" }
func (src) Type() string                                                  { return "mssql" }
func (src) Database() string                                              { return "ERP" }
func (src) Close() error                                                  { return nil }
func (src) ListTables(context.Context) ([]db.Table, error)                { return nil, nil }
func (src) Describe(context.Context, string, string) ([]db.Column, error) { return nil, nil }
func (src) GrantsDigest(context.Context) (string, error)                  { return "digest1", nil }
func (src) Query(_ context.Context, q string, _ map[string]any) (*db.Result, error) {
	if err := sqlguard.Check(q); err != nil {
		return nil, err
	}
	return &db.Result{Columns: []db.Column{{Name: "ID"}}, Rows: [][]any{{7}}, RowCount: 1}, nil
}

// fakeRelay plays the relay's side of the protocol.
type fakeRelay struct {
	t        *testing.T
	used     bool
	machine  string // the machine name sent at enrollment
	mu       sync.Mutex
	got      chan map[string]any // every message the bridge sends
	upgrader websocket.Upgrader
}

func (f *fakeRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/bridges/enroll":
		var body struct {
			EnrollmentToken string `json:"enrollment_token"`
			Machine         string `json:"machine"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.machine = body.Machine
		if body.EnrollmentToken != "enr-1" || f.used {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.used = true
		_ = json.NewEncoder(w).Encode(map[string]string{"bridge_id": "br_1", "token": "tok-1", "name": "Office server", "org_name": "Tavia Shipping"})
	case "/bridges/connect":
		if r.Header.Get("Authorization") != "Bearer tok-1" || r.Header.Get("X-Bridge-Version") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		conn, err := f.upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		send := func(v any) { b, _ := json.Marshal(v); _ = conn.WriteMessage(websocket.TextMessage, b) }
		go func() {
			send(map[string]any{"jsonrpc": "2.0", "id": "1", "method": "server/discover", "params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"}}})
			send(map[string]any{"jsonrpc": "2.0", "id": "2", "method": "tools/call",
				"params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"}, "name": "query", "arguments": map[string]any{"connection": "erp", "sql": "SELECT TOP 5 ID FROM work_orders"}}})
			send(map[string]any{"jsonrpc": "2.0", "id": "3", "method": "tools/call",
				"params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"}, "name": "query", "arguments": map[string]any{"connection": "erp", "sql": "DELETE FROM work_orders"}}})
			send(map[string]any{"jsonrpc": "2.0", "method": "bridge/rotate_token", "params": map[string]any{"token": "tok-2"}})
		}()
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var m map[string]any
			_ = json.Unmarshal(msg, &m)
			f.got <- m
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestConnectServe(t *testing.T) {
	relay := &fakeRelay{t: t, got: make(chan map[string]any, 16)}
	srv := httptest.NewServer(relay)
	defer srv.Close()
	creds := &memCreds{token: "tok-1", rotated: make(chan struct{})}
	c := &Client{
		RelayURL: srv.URL, Version: "test", Credentials: creds,
		Server:  mcp.NewServer("test", []db.Source{src{}}),
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Machine: "OFFICE-SRV",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()

	seen := map[string]map[string]any{}
	for len(seen) < 4 {
		select {
		case m := <-relay.got:
			if m["method"] == "bridge/heartbeat" {
				seen["heartbeat"] = m
			} else if id, ok := m["id"].(string); ok {
				seen[id] = m
			}
		case <-ctx.Done():
			t.Fatalf("timed out; got %v", seen)
		}
	}
	hb := seen["heartbeat"]["params"].(map[string]any)
	if hb["machine"] != "OFFICE-SRV" {
		t.Fatalf("heartbeat machine %v", hb["machine"])
	}
	conn := hb["connections"].([]any)[0].(map[string]any)
	if conn["name"] != "erp" || conn["grants_digest"] != "digest1" {
		t.Fatalf("heartbeat %v", hb)
	}
	if v := seen["1"]["result"].(map[string]any)["supportedVersions"].([]any); len(v) != 1 || v[0] != "2026-07-28" {
		t.Fatalf("discover %v", seen["1"])
	}
	q := seen["2"]["result"].(map[string]any)
	if q["isError"] == true || q["structuredContent"].(map[string]any)["row_count"].(float64) != 1 {
		t.Fatalf("query %v", q)
	}
	if seen["3"]["result"].(map[string]any)["isError"] != true {
		t.Fatalf("DELETE was not refused: %v", seen["3"])
	}
	select {
	case <-creds.rotated:
	case <-ctx.Done():
		t.Fatal("token not rotated")
	}
	if tok := creds.Token(); tok != "tok-2" {
		t.Fatalf("rotated token %q", tok)
	}
	cancel()
	<-done
}

func TestRejectedEnrollment(t *testing.T) {
	relay := &fakeRelay{t: t, got: make(chan map[string]any, 1)}
	srv := httptest.NewServer(relay)
	defer srv.Close()
	if _, err := Enroll(context.Background(), srv.URL, "t", "wrong"); err == nil || !isRejected(err) {
		t.Fatalf("err %v, want rejected", err)
	}
}

// A bridge with no token never asks the relay anything: it enrolls only
// through the setup, with a typed setup code.
func TestNoTokenNeverReachesTheRelay(t *testing.T) {
	var asked sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Lock()
		n++
		asked.Unlock()
	}))
	defer srv.Close()
	c := &Client{RelayURL: srv.URL, Version: "t", Server: mcp.NewServer("t", nil),
		Credentials: &memCreds{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	c.defaults()
	if err := c.once(context.Background()); !isRejected(err) || !strings.Contains(err.Error(), "setup code") {
		t.Fatalf("err %v, want rejected", err)
	}
	asked.Lock()
	defer asked.Unlock()
	if n != 0 {
		t.Fatalf("the relay was asked %d times", n)
	}
}

func isRejected(err error) bool { return errors.Is(err, ErrRejected) }

func TestWSURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://relay.askchief.ai":  "wss://relay.askchief.ai/bridges/connect",
		"https://relay.askchief.ai/": "wss://relay.askchief.ai/bridges/connect",
		"http://localhost:8080":      "ws://localhost:8080/bridges/connect",
	} {
		if got, _ := wsURL(in); got != want {
			t.Errorf("wsURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBackoff(t *testing.T) {
	c := &Client{MaxBackoff: time.Minute}
	for a := 1; a < 20; a++ {
		if d := c.backoff(a, false); d <= 0 || d > time.Minute {
			t.Fatalf("attempt %d: %v", a, d)
		}
	}
	if d := c.backoff(1, true); d < 30*time.Second {
		t.Fatalf("rejected backoff %v, want near the max", d)
	}
}

// The configuration screen enrolls on its own on a fresh install; the token
// is single-use, so the service then connects with the saved bridge token.
func TestEnrollStandalone(t *testing.T) {
	relay := &fakeRelay{t: t, got: make(chan map[string]any, 16)}
	srv := httptest.NewServer(relay)
	defer srv.Close()
	e, err := Enroll(context.Background(), srv.URL, "test", " enr-1 ")
	if err != nil || e.BridgeID != "br_1" || e.Token != "tok-1" || e.Name != "Office server" || e.OrgName != "Tavia Shipping" {
		t.Fatalf("Enroll = %+v %v", e, err)
	}
	host, _ := os.Hostname()
	relay.mu.Lock()
	enrolledOn := relay.machine
	relay.mu.Unlock()
	if enrolledOn != host {
		t.Fatalf("enrollment machine %q, want %q", enrolledOn, host)
	}
	if _, err := Enroll(context.Background(), srv.URL, "test", "enr-1"); !errors.Is(err, ErrRejected) {
		t.Fatalf("a used enrollment token: %v", err)
	}
}

func TestSelfRevoke(t *testing.T) {
	status := http.StatusOK
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/bridges/self/revoke" {
			http.NotFound(w, r)
			return
		}
		got = r.Header.Get("Authorization")
		w.WriteHeader(status)
	}))
	defer srv.Close()
	ctx := context.Background()
	if err := SelfRevoke(ctx, srv.URL, "test", "tok"); err != nil || got != "Bearer tok" {
		t.Fatalf("err %v auth %q", err, got)
	}
	status = http.StatusUnauthorized // already revoked: done
	if err := SelfRevoke(ctx, srv.URL, "test", "tok"); err != nil {
		t.Fatal(err)
	}
	status = http.StatusInternalServerError
	if err := SelfRevoke(ctx, srv.URL, "test", "tok"); err == nil {
		t.Fatal("a failing relay should be reported")
	}
	srv.Close()
	if err := SelfRevoke(ctx, srv.URL, "test", "tok"); err == nil {
		t.Fatal("an unreachable relay should be reported")
	}
}

// A connection the relay accepted resets the backoff however short it was: a
// relay restart right after a reconnect must not leave the bridge waiting
// the minutes a run of failures had built up (the chaos harness's "relay
// drops the tunnel" waited 1m55s).
func TestBackoffResetsOnceConnected(t *testing.T) {
	c := &Client{MaxBackoff: 5 * time.Minute}
	attempt := 0
	for range 8 {
		attempt = nextAttempt(attempt, false)
	}
	if d := c.backoff(attempt, false); d < time.Minute {
		t.Fatalf("after 8 failures the wait is %v; want it to have grown", d)
	}
	attempt = nextAttempt(attempt, true)
	if d := c.backoff(attempt, false); d > 5*time.Second {
		t.Fatalf("after an accepted connection the wait is %v", d)
	}
}

func TestHeartbeatCarriesExtraAndNotifyReachesTheRelay(t *testing.T) {
	relay := &fakeRelay{t: t, got: make(chan map[string]any, 64)}
	srv := httptest.NewServer(relay)
	defer srv.Close()
	creds := &memCreds{token: "tok-1", rotated: make(chan struct{})}
	c := &Client{
		RelayURL: srv.URL, Version: "v1", Credentials: creds,
		Server: mcp.NewServer("v1", []db.Source{src{}}),
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Extra: func() map[string]any {
			return map[string]any{"runtime": "systemd", "version": "spoofed", "crash_loop": true}
		},
	}
	if err := c.Notify("bridge/diagnostics_report", map[string]any{}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("notify before connecting: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	var hb map[string]any
	for hb == nil {
		select {
		case m := <-relay.got:
			if m["method"] == "bridge/heartbeat" {
				hb = m["params"].(map[string]any)
			}
		case <-ctx.Done():
			t.Fatal("no heartbeat")
		}
	}
	if hb["runtime"] != "systemd" || hb["crash_loop"] != true || hb["version"] != "v1" {
		t.Fatalf("heartbeat %v", hb)
	}
	if err := c.Notify("bridge/diagnostics_report", map[string]any{"request_id": "d1"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case m := <-relay.got:
			if m["method"] == "bridge/diagnostics_report" {
				if _, hasID := m["id"]; hasID || m["params"].(map[string]any)["request_id"] != "d1" {
					t.Fatalf("notification %v", m)
				}
				cancel()
				<-done
				return
			}
		case <-ctx.Done():
			t.Fatal("the notification did not arrive")
		}
	}
}
