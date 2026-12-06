// Command fakerelay is a stand-in for Ask Chief's relay, for the chaos and
// soak harness (test/chaos): it enrolls a bridge, holds its tunnel, forwards
// tool calls and rotates its token, like the real relay, and exposes a small
// control API the harness drives. Tokens are kept in a file, so a restart of
// this process behaves like a restart of the real relay (whose tokens are in
// its database).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type state struct {
	Valid   map[string]bool `json:"valid"`   // tokens the relay accepts
	Pending string          `json:"pending"` // a rotated token not yet used
	Next    int             `json:"next"`
}

type relay struct {
	path string

	mu       sync.Mutex
	st       state
	conn     *websocket.Conn
	writeMu  sync.Mutex
	pending  map[string]chan json.RawMessage
	connects atomic.Int64
	beats    atomic.Int64
	lastBeat atomic.Int64
	ids      atomic.Int64
}

func (r *relay) load() {
	r.st = state{Valid: map[string]bool{}}
	if b, err := os.ReadFile(r.path); err == nil {
		_ = json.Unmarshal(b, &r.st)
	}
	if r.st.Valid == nil {
		r.st.Valid = map[string]bool{}
	}
	if r.st.Next == 0 && len(r.st.Valid) == 0 {
		// The bridge's first token, as config.json has it (a bridge gets
		// its token by enrolling with a setup code, which the harness skips).
		r.st.Valid[seedToken] = true
	}
}

const seedToken = "chaos-seed"

func (r *relay) save() {
	b, _ := json.Marshal(r.st)
	tmp := r.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, r.path)
	}
}

func (r *relay) newToken() string {
	r.st.Next++
	return fmt.Sprintf("chaos-token-%d-%d", r.st.Next, time.Now().UnixNano())
}

func (r *relay) enroll(w http.ResponseWriter, req *http.Request) {
	var body struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	if json.NewDecoder(req.Body).Decode(&body) != nil || body.EnrollmentToken != "enroll-chaos" {
		http.Error(w, "bad code", http.StatusUnauthorized)
		return
	}
	r.mu.Lock()
	tok := r.newToken()
	r.st.Valid[tok] = true
	r.save()
	r.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]string{"bridge_id": "chaos", "token": tok, "name": "Chaos bridge", "org_name": "Chaos org"})
}

var upgrader = websocket.Upgrader{ReadBufferSize: 1 << 16, WriteBufferSize: 1 << 16}

func (r *relay) connect(w http.ResponseWriter, req *http.Request) {
	tok := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	r.mu.Lock()
	ok := r.st.Valid[tok]
	if ok && tok == r.st.Pending {
		// The bridge reconnected with the rotated token: the old ones stop.
		r.st.Valid = map[string]bool{tok: true}
		r.st.Pending = ""
		r.save()
	}
	r.mu.Unlock()
	if !ok {
		http.Error(w, "unknown token", http.StatusUnauthorized)
		return
	}
	c, err := upgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(16 << 20)
	r.mu.Lock()
	if r.conn != nil {
		_ = r.conn.Close() // a new connection replaces the old one
	}
	r.conn = c
	r.mu.Unlock()
	r.connects.Add(1)
	go r.read(c)
}

func (r *relay) read(c *websocket.Conn) {
	defer func() {
		r.mu.Lock()
		if r.conn == c {
			r.conn = nil
		}
		r.mu.Unlock()
		_ = c.Close()
	}()
	for {
		_, raw, err := c.ReadMessage()
		if err != nil {
			return
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if m.Method == "bridge/heartbeat" {
			r.beats.Add(1)
			r.lastBeat.Store(time.Now().Unix())
			continue
		}
		if len(m.ID) > 0 && m.Method == "" {
			var id string
			_ = json.Unmarshal(m.ID, &id)
			r.mu.Lock()
			ch := r.pending[id]
			delete(r.pending, id)
			r.mu.Unlock()
			if ch != nil {
				ch <- raw
			}
		}
	}
}

func (r *relay) send(msg any) error {
	r.mu.Lock()
	c := r.conn
	r.mu.Unlock()
	if c == nil {
		return errors.New("bridge not connected")
	}
	b, _ := json.Marshal(msg)
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.WriteMessage(websocket.TextMessage, b)
}

// call forwards one tools/call (or any request) and waits for the answer.
func (r *relay) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := fmt.Sprintf("c%d", r.ids.Add(1))
	ch := make(chan json.RawMessage, 1)
	r.mu.Lock()
	r.pending[id] = ch
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
	}()
	// Every request names the one MCP version the bridge speaks.
	stamped := map[string]any{}
	if b, err := json.Marshal(params); err == nil {
		_ = json.Unmarshal(b, &stamped)
	}
	if stamped == nil {
		stamped = map[string]any{}
	}
	stamped["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"}
	if err := r.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": stamped}); err != nil {
		return nil, err
	}
	select {
	case raw := <-ch:
		// The answer must carry the id it was asked with: never another
		// call's answer, even across reconnects.
		var m struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &m) != nil || m.ID != id {
			return nil, fmt.Errorf("answer for %q carried id %q", id, m.ID)
		}
		return raw, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *relay) control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /control/call", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Method string `json:"method"`
			Params any    `json:"params"`
		}
		if json.NewDecoder(req.Body).Decode(&body) != nil {
			http.Error(w, "bad body", 400)
			return
		}
		if body.Method == "" {
			body.Method = "tools/call"
		}
		ctx, cancel := context.WithTimeout(req.Context(), 60*time.Second)
		defer cancel()
		raw, err := r.call(ctx, body.Method, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("POST /control/rotate", func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		tok := r.newToken()
		r.st.Valid[tok] = true
		r.st.Pending = tok
		r.save()
		r.mu.Unlock()
		if err := r.send(map[string]any{"jsonrpc": "2.0", "method": "bridge/rotate_token", "params": map[string]string{"token": tok}}); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("POST /control/drop", func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		if r.conn != nil {
			_ = r.conn.Close()
		}
		r.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("GET /control/status", func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		connected := r.conn != nil
		pending := r.st.Pending != ""
		r.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"connected": connected, "connects": r.connects.Load(), "heartbeats": r.beats.Load(),
			"last_heartbeat": r.lastBeat.Load(), "rotation_pending": pending,
		})
	})
	return mux
}

func main() {
	addr := flag.String("addr", ":8080", "the relay's address (enroll, connect)")
	ctl := flag.String("control", ":9090", "the harness's control API")
	data := flag.String("state", "/data/relay.json", "where tokens are kept")
	flag.Parse()
	r := &relay{path: *data, pending: map[string]chan json.RawMessage{}}
	r.load()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /bridges/enroll", r.enroll)
	mux.HandleFunc("GET /bridges/connect", r.connect)
	mux.HandleFunc("POST /bridges/self/revoke", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	go func() { log.Fatal(http.ListenAndServe(*ctl, r.control())) }()
	log.Printf("fakerelay on %s, control on %s", *addr, *ctl)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
