// Package relay keeps the bridge's one outbound connection to Ask Chief's
// relay: enrollment, the websocket, heartbeats, and reconnecting.
//
// The bridge only ever connects out (HTTPS/WSS on port 443, through a proxy if
// HTTPS_PROXY is set). It never listens for connections from the internet.
package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/lateralus-ai/askchief-local/internal/mcp"
)

// Limits and timings of the connection.
const (
	MaxFrameBytes     = 16 << 20
	HeartbeatEvery    = 30 * time.Second
	PingEvery         = 20 * time.Second
	ReadDeadline      = 60 * time.Second
	DigestEvery       = 5 * time.Minute
	MaxConcurrentCall = 4
)

// Credentials is where the bridge keeps its credential (the config file).
type Credentials interface {
	// Current returns the enrollment token (before enrollment) and the bridge
	// token (after).
	Current() (enrollment, token string)
	// Enrolled saves the bridge's id and token and forgets the enrollment token.
	Enrolled(bridgeID, token string) error
	// Rotated saves a new bridge token sent by the relay.
	Rotated(token string) error
}

// Client is the bridge's side of the relay connection.
type Client struct {
	RelayURL    string
	Version     string
	Server      *mcp.Server
	Credentials Credentials
	Log         *slog.Logger
	// HTTP and Dialer default to ones honouring HTTPS_PROXY.
	HTTP   *http.Client
	Dialer *websocket.Dialer
	// Timings; zero means the package defaults (tests shorten them).
	HeartbeatEvery time.Duration
	PingEvery      time.Duration
	MaxBackoff     time.Duration
	// State, if set, is told when the bridge connects, sends a heartbeat,
	// and disconnects (err is why), for `askchief-bridge status`.
	State func(connected bool, err error)
	// Machine is this server's name, sent at enrollment and in every
	// heartbeat so Ask Chief can show where the bridge runs. Empty: the
	// host name.
	Machine string

	established atomic.Bool // the current attempt reached the relay

	// Extra, if set, adds to each heartbeat's params (how the bridge runs,
	// its update state, a crash loop).
	Extra func() map[string]any

	sendMu sync.Mutex
	send   func([]byte) error
}

// ErrNotConnected is Notify's error while there is no connection.
var ErrNotConnected = errors.New("not connected to the relay")

// Notify sends the relay a notification (a JSON-RPC message without an id)
// on the current connection.
func (c *Client) Notify(method string, params any) error {
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	if len(b) > MaxFrameBytes {
		return fmt.Errorf("%s is larger than a frame", method)
	}
	c.sendMu.Lock()
	send := c.send
	c.sendMu.Unlock()
	if send == nil {
		return ErrNotConnected
	}
	return send(b)
}

func (c *Client) state(connected bool, err error) {
	if c.State != nil {
		c.State(connected, err)
	}
}

// ErrRejected means the relay refused the bridge's credential: revoked, or an
// enrollment token already used.
var ErrRejected = errors.New("the relay rejected this bridge's credential")

// ErrReplaced means another copy of this bridge (the same credential: a
// copied configuration, a container beside the service) connected and the
// relay closed this one: the newest copy wins, and this one waits the
// longest backoff before trying again, so the two never flap.
var ErrReplaced = errors.New("another copy of this bridge is connected")

// ErrUnreachable means the relay never answered (no network, DNS, TLS, a
// proxy, a timeout).
var ErrUnreachable = errors.New("can't reach Ask Chief")

// The close codes the relay ends a tunnel with (askchief-agents relay/).
const (
	// CloseReplaced: another connection of this bridge (the same token)
	// took its place.
	CloseReplaced = 4000
	// CloseRevoked: the bridge was revoked in Ask Chief (or revoked itself).
	CloseRevoked = 4001
	// CloseReenrolled: the bridge was set up again with a new code, which
	// replaced this copy's token.
	CloseReenrolled = 4002
	// CloseUnauthorized: the token stopped being valid while connecting.
	CloseUnauthorized = 4401
)

// closed says in plain words why the relay closed the tunnel; a revoked or
// replaced token is ErrRejected (the status file then says revoked, and the
// bridge stops hammering the relay); another copy connected is ErrReplaced.
func closed(err error) error {
	var ce *websocket.CloseError
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Code {
	case CloseReplaced:
		return fmt.Errorf("%w to Ask Chief with the same credential and replaced this one (close %d): this copy tries again in a few minutes; stop the copy that shouldn't run", ErrReplaced, ce.Code)
	case CloseRevoked:
		return fmt.Errorf("%w: the bridge was revoked in Ask Chief (close %d)", ErrRejected, ce.Code)
	case CloseReenrolled:
		return fmt.Errorf("%w: the bridge was set up again with a new code, which replaced this copy's credential (close %d)", ErrRejected, ce.Code)
	case CloseUnauthorized:
		return fmt.Errorf("%w: the relay no longer accepts this bridge's token (close %d)", ErrRejected, ce.Code)
	}
	return err
}

func (c *Client) defaults() {
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	}
	if c.Dialer == nil {
		c.Dialer = &websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 30 * time.Second}
	}
	if c.HeartbeatEvery == 0 {
		c.HeartbeatEvery = HeartbeatEvery
	}
	if c.PingEvery == 0 {
		c.PingEvery = PingEvery
	}
	if c.MaxBackoff == 0 {
		c.MaxBackoff = 5 * time.Minute
	}
	if c.Machine == "" {
		if h, err := os.Hostname(); err == nil {
			c.Machine = h
		}
	}
	c.Server.OnRotateToken = func(tok string) error {
		if err := c.Credentials.Rotated(tok); err != nil {
			c.Log.Error("saving the rotated token failed", "err", err)
			return err
		}
		c.Log.Info("bridge token rotated; used from the next connection")
		return nil
	}
}

// Run connects and stays connected until ctx ends, reconnecting with backoff.
func (c *Client) Run(ctx context.Context) error {
	c.defaults()
	attempt := 0
	for ctx.Err() == nil {
		c.established.Store(false)
		err := c.once(ctx)
		if ctx.Err() != nil {
			return nil
		}
		attempt = nextAttempt(attempt, c.established.Load())
		c.state(false, err)
		wait := c.backoff(attempt, waitsLongest(err))
		c.Log.Warn("disconnected from the relay; reconnecting", "err", err, "in", wait.Round(time.Second))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
	return nil
}

// nextAttempt counts failed attempts in a row: a connection the relay
// accepted starts the count again, so a tunnel dropped after any successful
// connection (a relay restart, a network blip) is retried within seconds, not
// after the minutes a long run of failures had grown the wait to.
func nextAttempt(attempt int, established bool) int {
	if established {
		return 1
	}
	return attempt + 1
}

// waitsLongest: after err the bridge waits the longest backoff: revoked (it
// should not hammer the relay), or replaced by another copy of itself (which
// would otherwise replace the other in turn within seconds, forever).
func waitsLongest(err error) bool {
	return errors.Is(err, ErrRejected) || errors.Is(err, ErrReplaced)
}

func (c *Client) backoff(attempt int, longest bool) time.Duration {
	d := time.Second << min(attempt, 9)
	if longest {
		d = c.MaxBackoff
	}
	if d > c.MaxBackoff {
		d = c.MaxBackoff
	}
	return d/2 + rand.N(d/2+1)
}

// once enrolls if needed, connects, and serves until the connection drops.
func (c *Client) once(ctx context.Context) error {
	enrollment, token := c.Credentials.Current()
	if token == "" {
		if enrollment == "" {
			return fmt.Errorf("%w: no credential configured", ErrRejected)
		}
		id, tok, err := c.enroll(ctx, enrollment)
		if err != nil {
			return err
		}
		if err := c.Credentials.Enrolled(id, tok); err != nil {
			return fmt.Errorf("saving the bridge token: %w", err)
		}
		c.Log.Info("enrolled with the relay", "bridge_id", id)
		token = tok
	}
	return c.serve(ctx, token)
}

// Enrollment is what the relay answers a setup code with: the bridge's id
// and permanent token, and the bridge's name and organization as Ask Chief
// shows them.
type Enrollment struct {
	BridgeID string `json:"bridge_id"`
	Token    string `json:"token"`
	Name     string `json:"name"`
	OrgName  string `json:"org_name"`
}

func (c *Client) enroll(ctx context.Context, enrollment string) (string, string, error) {
	e, err := c.enrollFull(ctx, enrollment)
	if err != nil {
		return "", "", err
	}
	return e.BridgeID, e.Token, nil
}

func (c *Client) enrollFull(ctx context.Context, enrollment string) (*Enrollment, error) {
	body, _ := json.Marshal(map[string]string{"enrollment_token": enrollment, "machine": c.Machine})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.RelayURL, "/")+"/bridges/enroll", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Bridge-Version", c.Version)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("enrolling: %w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: the setup code was refused (%d): it may be mistyped, already used or expired; generate a new one on Ask Chief's Connectors page", ErrRejected, resp.StatusCode)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("Ask Chief couldn't take the setup code just now (the relay answered %d): try again in a minute", resp.StatusCode)
	}
	var out Enrollment
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" || out.BridgeID == "" {
		return nil, errors.New("enrolling: the relay's answer had no bridge token")
	}
	return &out, nil
}

// SelfRevoke tells Ask Chief this bridge is removed from its server: the
// relay revokes it and closes its tunnel. A token the relay no longer takes
// (already revoked) counts as done.
func SelfRevoke(ctx context.Context, relayURL, version, token string) error {
	c := &Client{RelayURL: relayURL, Version: version, Server: mcp.NewServer(version, nil)}
	c.defaults()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(relayURL, "/")+"/bridges/self/revoke", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Bridge-Version", version)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("telling Ask Chief: %w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16)) //nolint:errcheck
	if resp.StatusCode/100 == 2 || resp.StatusCode == http.StatusUnauthorized {
		return nil
	}
	return fmt.Errorf("telling Ask Chief: the relay answered %d", resp.StatusCode)
}

func wsURL(relay string) (string, error) {
	u, err := url.Parse(strings.TrimRight(relay, "/") + "/bridges/connect")
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("relay_url scheme %q", u.Scheme)
	}
	return u.String(), nil
}

func (c *Client) serve(ctx context.Context, token string) error {
	target, err := wsURL(c.RelayURL)
	if err != nil {
		return err
	}
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	h.Set("X-Bridge-Version", c.Version)
	conn, resp, err := c.Dialer.DialContext(ctx, target, h)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return fmt.Errorf("%w (%d): revoked, or rotated without this bridge saving the new token", ErrRejected, resp.StatusCode)
		}
		if resp != nil {
			return fmt.Errorf("connecting: the relay answered %s", resp.Status)
		}
		return fmt.Errorf("connecting: %w: %w", ErrUnreachable, err)
	}
	defer conn.Close()
	c.Log.Info("connected to the relay")
	c.established.Store(true)
	c.state(true, nil)
	conn.SetReadLimit(MaxFrameBytes)
	_ = conn.SetReadDeadline(time.Now().Add(ReadDeadline))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(ReadDeadline)) })

	var calls sync.WaitGroup
	defer calls.Wait() // after cancel below has stopped the calls in flight
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wmu sync.Mutex
	send := func(b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, b)
	}

	c.sendMu.Lock()
	c.send = send
	c.sendMu.Unlock()
	defer func() {
		c.sendMu.Lock()
		c.send = nil
		c.sendMu.Unlock()
	}()

	go c.keepAlive(ctx, conn, send)

	sem := make(chan struct{}, MaxConcurrentCall)
	for {
		typ, msg, err := conn.ReadMessage()
		if err != nil {
			return closed(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(ReadDeadline))
		if typ != websocket.TextMessage {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		calls.Add(1)
		go func() {
			defer calls.Done()
			defer func() { <-sem }()
			out := c.Server.Handle(ctx, msg)
			if out == nil {
				return
			}
			if len(out) > MaxFrameBytes {
				out = tooLarge(msg)
			}
			if err := send(out); err != nil {
				c.Log.Warn("sending a response failed", "err", err)
			}
		}()
	}
}

func tooLarge(req []byte) []byte {
	var m struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(req, &m)
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": m.ID,
		"result": map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "the result is too large; select fewer columns or rows"}}},
	})
	return b
}

// keepAlive sends pings and heartbeats until ctx ends.
func (c *Client) keepAlive(ctx context.Context, conn *websocket.Conn, send func([]byte) error) {
	ping := time.NewTicker(c.PingEvery)
	defer ping.Stop()
	beat := time.NewTicker(c.HeartbeatEvery)
	defer beat.Stop()
	digests := &digestCache{}
	c.heartbeat(ctx, send, digests) // one at once, so the page shows the bridge immediately
	for {
		select {
		case <-ctx.Done():
			conn.Close() // unblocks the read loop at once on shutdown
			return
		case <-ping.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
				conn.Close()
				return
			}
		case <-beat.C:
			c.heartbeat(ctx, send, digests)
		}
	}
}

// reporter is a connection that describes itself in the heartbeat: its
// detected product, approved objects and last self-check.
type reporter interface {
	Report() map[string]any
}

type digestCache struct {
	at     time.Time
	values map[string]string
}

func (c *Client) heartbeat(ctx context.Context, send func([]byte) error, cache *digestCache) {
	refresh := time.Since(cache.at) > DigestEvery
	if refresh {
		cache.values = map[string]string{}
		cache.at = time.Now()
	}
	conns := []map[string]any{}
	for _, s := range c.Server.Sources() {
		if refresh {
			dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			d, err := s.GrantsDigest(dctx)
			cancel()
			if err != nil {
				c.Log.Warn("reading a connection's grants failed", "connection", s.Name(), "err", err)
				d = ""
			}
			cache.values[s.Name()] = d
		}
		entry := map[string]any{
			"name": s.Name(), "type": s.Type(), "database": s.Database(),
			"detected_product": "", "grants_digest": cache.values[s.Name()],
		}
		if r, ok := s.(reporter); ok {
			for k, v := range r.Report() {
				// The approved list is sent when the digests are refreshed
				// (every few minutes), not on every beat.
				if k == "approved" && !refresh {
					continue
				}
				entry[k] = v
			}
		}
		conns = append(conns, entry)
	}
	params := map[string]any{"version": c.Version, "machine": c.Machine, "connections": conns}
	if c.Extra != nil {
		for k, v := range c.Extra() {
			if k != "version" && k != "machine" && k != "connections" {
				params[k] = v
			}
		}
	}
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "bridge/heartbeat", "params": params,
	})
	if err := send(b); err != nil {
		c.Log.Warn("sending a heartbeat failed", "err", err)
		return
	}
	c.state(true, nil)
}

// Enroll exchanges a one-time enrollment token for the bridge's id and
// permanent token, as the service does on its first connection. The
// configuration screen uses it so that, on a fresh install, it can fetch the
// signed detection catalog (which needs the bridge token) before the service
// has ever run.
func Enroll(ctx context.Context, relayURL, version, enrollment string) (*Enrollment, error) {
	c := &Client{RelayURL: relayURL, Version: version, Server: mcp.NewServer(version, nil)}
	c.defaults()
	return c.enrollFull(ctx, strings.TrimSpace(enrollment))
}
