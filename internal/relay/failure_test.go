package relay

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/lateralus-ai/askchief-local/internal/mcp"
)

// The relay's failure matrix (docs/failure-matrix.md, "Relay"): what each
// endpoint answers (askchief-agents relay/app.py), and what the bridge makes
// of it.

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// past is a context whose deadline has passed: a request on it times out
// at once, without waiting.
func past(t *testing.T) context.Context {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	t.Cleanup(cancel)
	return ctx
}

func TestEnrollFailures(t *testing.T) {
	type answer struct {
		code int
		body string
	}
	for _, c := range []struct {
		name string
		answer
		// rejected: ErrRejected (the code is refused: say so, make a new
		// one); unreachable: ErrUnreachable; says: in the error.
		ok, rejected, unreachable bool
		says                      string
		down                      bool
		timeout                   bool
	}{
		{name: "success", answer: answer{200, `{"bridge_id":"br_1","token":"tok","name":"N","org_name":"O"}`}, ok: true},
		{name: "newer fields", answer: answer{200, `{"bridge_id":"br_1","token":"tok","name":"N","org_name":"O","region":"eu","features":{"x":1}}`}, ok: true},
		{name: "no token in the answer", answer: answer{200, `{"bridge_id":"br_1"}`}, says: "no bridge token"},
		{name: "malformed", answer: answer{200, `<html>`}, says: "no bridge token"},
		{name: "400 empty code", answer: answer{400, `{"error":"enrollment_token is required"}`}, says: "400"},
		{name: "401 mistyped, used, expired or cancelled", answer: answer{401, `{"error":"this setup code is not valid"}`}, rejected: true, says: "generate a new one"},
		{name: "403", answer: answer{403, ``}, rejected: true},
		{name: "404", answer: answer{404, ``}, rejected: true},
		{name: "410", answer: answer{410, ``}, rejected: true},
		{name: "409", answer: answer{409, ``}, says: "409"},
		{name: "500", answer: answer{500, ``}, says: "try again in a minute"},
		{name: "503", answer: answer{503, ``}, says: "503"},
		{name: "unreachable", down: true, unreachable: true},
		{name: "timeout", answer: answer{200, `{}`}, timeout: true, unreachable: true, says: "deadline exceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/bridges/enroll" || r.Header.Get("X-Bridge-Version") == "" {
					t.Errorf("asked %s", r.URL)
				}
				w.WriteHeader(c.code)
				w.Write([]byte(c.body)) //nolint:errcheck
			}))
			if c.down {
				srv.Close()
			}
			defer srv.Close()
			ctx := context.Background()
			if c.timeout {
				ctx = past(t)
			}
			e, err := Enroll(ctx, srv.URL, "t", "ACB-1")
			if c.ok {
				if err != nil || e.Token != "tok" {
					t.Fatalf("%+v %v", e, err)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			if errors.Is(err, ErrRejected) != c.rejected || errors.Is(err, ErrUnreachable) != c.unreachable {
				t.Errorf("rejected %v unreachable %v: %v", c.rejected, c.unreachable, err)
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("%q doesn't say %q", err, c.says)
			}
		})
	}
}

// connectOnce runs one connection to a relay that answers the websocket
// handshake with refuse (an HTTP status), or accepts it and closes it with
// closeCode (0: drops the TCP connection without a close frame).
func connectOnce(t *testing.T, refuse, closeCode int, down bool) error {
	t.Helper()
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		if refuse != 0 {
			w.WriteHeader(refuse)
			return
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if closeCode != 0 {
			conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(closeCode, "bye"), time.Now().Add(time.Second)) //nolint:errcheck
			// Until the bridge has read it (and closed its side): closing
			// at once can reset the connection before the frame is read
			// (seen on Windows).
			conn.ReadMessage() //nolint:errcheck
		}
	}))
	if down {
		srv.Close()
	}
	defer srv.Close()
	c := &Client{RelayURL: srv.URL, Version: "t", Server: mcp.NewServer("t", nil), Credentials: &memCreds{token: "tok"}, Log: quiet()}
	c.defaults()
	return c.serve(context.Background(), "tok")
}

func TestConnectFailures(t *testing.T) {
	for _, c := range []struct {
		name              string
		refuse, closeCode int
		down              bool
		rejected, unreach bool
		says              string
	}{
		// Refused before the websocket opens (the relay closes an
		// unaccepted websocket: HTTP 403).
		{name: "401 at the handshake", refuse: 401, rejected: true, says: "revoked"},
		{name: "403 at the handshake (revoked token)", refuse: 403, rejected: true, says: "revoked"},
		{name: "404 at the handshake", refuse: 404, says: "404"},
		{name: "502 at the handshake", refuse: 502, says: "502"},
		{name: "503 at the handshake", refuse: 503, says: "503"},
		{name: "unreachable", down: true, unreach: true},
		// Closed once open, with each close code the relay uses.
		{name: "4000 replaced by another copy", closeCode: CloseReplaced, says: "another copy of this bridge"},
		{name: "4001 revoked", closeCode: CloseRevoked, rejected: true, says: "revoked in Ask Chief"},
		{name: "4002 set up again with a new code", closeCode: CloseReenrolled, rejected: true, says: "set up again with a new code"},
		{name: "4401 token no longer valid", closeCode: CloseUnauthorized, rejected: true, says: "no longer accepts"},
		{name: "1000 normal close", closeCode: websocket.CloseNormalClosure, says: "1000"},
		{name: "1001 relay going away (a deploy)", closeCode: websocket.CloseGoingAway, says: "1001"},
		{name: "1011 relay error", closeCode: websocket.CloseInternalServerErr, says: "1011"},
		{name: "dropped without a close frame", says: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := connectOnce(t, c.refuse, c.closeCode, c.down)
			if err == nil {
				t.Fatal("no error")
			}
			if errors.Is(err, ErrRejected) != c.rejected || errors.Is(err, ErrUnreachable) != c.unreach {
				t.Errorf("rejected %v unreachable %v: %v", c.rejected, c.unreach, err)
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("%q doesn't say %q", err, c.says)
			}
		})
	}
}

// A revoked bridge (closed 4001, then refused) waits the longest backoff:
// it never hammers the relay; any other close is retried within seconds.
func TestARevokedBridgeBacksOffAndTellsTheStatus(t *testing.T) {
	c := &Client{MaxBackoff: 5 * time.Minute}
	rejected := connectOnce(t, 0, CloseRevoked, false)
	if d := c.backoff(1, waitsLongest(rejected)); d < 2*time.Minute {
		t.Errorf("revoked: waits %v", d)
	}
	dropped := connectOnce(t, 0, websocket.CloseGoingAway, false)
	if d := c.backoff(1, waitsLongest(dropped)); d > 5*time.Second {
		t.Errorf("a relay deploy: waits %v", d)
	}
}

func TestSelfRevokeFailures(t *testing.T) {
	for _, c := range []struct {
		code int
		done bool
	}{
		{200, true}, {204, true},
		{401, true}, // already revoked: done
		{403, false}, {404, false}, {409, false}, {410, false}, {500, false}, {503, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(c.code) }))
		err := SelfRevoke(context.Background(), srv.URL, "t", "tok")
		srv.Close()
		if (err == nil) != c.done {
			t.Errorf("%d: %v", c.code, err)
		}
		if err != nil && !strings.Contains(err.Error(), "the relay answered") {
			t.Errorf("%d: %v", c.code, err)
		}
	}
	if err := SelfRevoke(past(t), "http://127.0.0.1:9", "t", "tok"); !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "telling Ask Chief") {
		t.Errorf("timeout: %v", err)
	}
}

// Two copies of one bridge (the same token: a copied configuration, a
// container and a service): the newest wins. The replaced copy (closed 4000)
// says "another copy of this bridge is connected" to its status (Home, the
// status command) and its log, is not taken for revoked, and waits the
// longest backoff before trying again, so the two never flap.
func TestTwoCopiesOfOneBridgeDoNotFlap(t *testing.T) {
	replaced := connectOnce(t, 0, CloseReplaced, false)
	if !errors.Is(replaced, ErrReplaced) || errors.Is(replaced, ErrRejected) {
		t.Fatalf("%v", replaced)
	}
	c := &Client{MaxBackoff: 5 * time.Minute}
	if d := c.backoff(1, waitsLongest(replaced)); d < 2*time.Minute {
		t.Errorf("replaced: retries in %v", d)
	}

	// The whole loop: what the status file is told, and the wait logged.
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(CloseReplaced, "replaced"), time.Now().Add(time.Second)) //nolint:errcheck
		conn.ReadMessage()                                                                                                              //nolint:errcheck
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var said []string
	var waits []time.Duration
	log := slog.New(&watchLog{fn: func(r slog.Record) {
		if r.Message != "disconnected from the relay; reconnecting" {
			return
		}
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "in" {
				waits = append(waits, a.Value.Duration())
			}
			return true
		})
		cancel()
	}})
	cl := &Client{RelayURL: srv.URL, Version: "t", Server: mcp.NewServer("t", nil), Credentials: &memCreds{token: "tok"}, Log: log,
		HeartbeatEvery: time.Hour, PingEvery: time.Hour,
		State: func(connected bool, err error) {
			if !connected {
				said = append(said, err.Error())
			}
		}}
	if err := cl.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(said) != 1 || !strings.HasPrefix(said[0], "another copy of this bridge is connected") {
		t.Errorf("status: %q", said)
	}
	if len(waits) != 1 || waits[0] < 2*time.Minute {
		t.Errorf("waits %v", waits)
	}
}

// watchLog hands each log record to fn.
type watchLog struct{ fn func(slog.Record) }

func (w *watchLog) Enabled(context.Context, slog.Level) bool      { return true }
func (w *watchLog) Handle(_ context.Context, r slog.Record) error { w.fn(r); return nil }
func (w *watchLog) WithAttrs([]slog.Attr) slog.Handler            { return w }
func (w *watchLog) WithGroup(string) slog.Handler                 { return w }
