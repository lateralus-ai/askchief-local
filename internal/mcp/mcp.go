// Package mcp is the bridge's MCP server: the JSON-RPC 2.0 messages the relay
// sends over the tunnel (server/discover, tools/list, tools/call: stateless
// MCP 2026-07-28 alone, each request naming it in params._meta) and the bridge's
// own notifications (bridge/rotate_token, bridge/set_writes, and the care
// ones: bridge/desired_version, bridge/restart, bridge/diagnostics).
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/sqlguard"
	"github.com/lateralus-ai/askchief-local/internal/upload"
)

// File transfer limits (fetch_file).
const (
	DefaultChunkBytes = 8 << 20
	MaxChunkBytes     = 32 << 20
	DefaultMaxFile    = 200 << 20
)

// UploadPrefixes are where fetch_file may send a file: Google Cloud
// Storage's resumable upload sessions, which Ask Chief creates.
var UploadPrefixes = []string{"https://storage.googleapis.com/upload/storage/"}

// ProtocolVersion is the one MCP version the bridge speaks: stateless, no
// initialize. Every request names it in params._meta (VersionMeta); one that
// names another, or none, is refused with UnsupportedVersion.
const (
	ProtocolVersion    = "2026-07-28"
	VersionMeta        = "io.modelcontextprotocol/protocolVersion"
	UnsupportedVersion = -32022
)

// Server answers MCP requests for a set of local connections.
type Server struct {
	Version string
	sources map[string]db.Source
	order   []string
	writes  atomic.Bool
	// OnRotateToken is called with a new bridge token the relay sent.
	OnRotateToken func(token string) error
	// OnIdentity is called with the bridge's name and its organization's as
	// Ask Chief has them now (bridge/identity: on connecting, and after a
	// rename on the Connectors page).
	OnIdentity func(name, organization string)
	// Uploader sends fetch_file's chunks (nil: a default one); UploadTo
	// overrides UploadPrefixes (tests); MaxFileBytes caps a file (0: the
	// default).
	Uploader     *upload.Uploader
	UploadTo     []string
	MaxFileBytes int64
	// OnDesiredVersion, OnRestart and OnDiagnostics are the relay's care
	// notifications (each with its raw params); unset, they are ignored.
	OnDesiredVersion func(params json.RawMessage)
	OnRestart        func()
	OnDiagnostics    func(params json.RawMessage)

	callMu   sync.Mutex
	draining bool
	calls    int           // tool calls in flight
	idle     chan struct{} // closed when the last call in flight ends, while draining
}

// ErrDraining is a tool call's answer while the bridge restarts.
var ErrDraining = errors.New("the bridge is restarting (an update or a restart); try again in a minute")

// Drain stops new tool calls (they are answered ErrDraining) and waits for
// those in flight, at most until ctx ends.
func (s *Server) Drain(ctx context.Context) {
	s.callMu.Lock()
	s.draining = true
	if s.calls == 0 {
		s.callMu.Unlock()
		return
	}
	if s.idle == nil {
		s.idle = make(chan struct{})
	}
	idle := s.idle
	s.callMu.Unlock()
	select {
	case <-idle:
	case <-ctx.Done():
	}
}

// Undrain takes tool calls again (an update that drained, then failed).
func (s *Server) Undrain() {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	s.draining = false
}

// enter counts a tool call in flight, unless draining.
func (s *Server) enter() bool {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	if s.draining {
		return false
	}
	s.calls++
	return true
}

func (s *Server) leave() {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	s.calls--
	if s.calls == 0 && s.idle != nil {
		close(s.idle)
		s.idle = nil
	}
}

// DrainFor drains with a time limit.
func (s *Server) DrainFor(d time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	s.Drain(ctx)
}

// NewServer makes a server over the given connections.
func NewServer(version string, sources []db.Source) *Server {
	s := &Server{Version: version, sources: map[string]db.Source{}}
	for _, src := range sources {
		s.sources[src.Name()] = src
		s.order = append(s.order, src.Name())
	}
	return s
}

// WritesEnabled reports whether the relay enabled writes (never persisted).
func (s *Server) WritesEnabled() bool { return s.writes.Load() }

// Sources lists the connections, in configuration order.
func (s *Server) Sources() []db.Source {
	out := make([]db.Source, 0, len(s.order))
	for _, n := range s.order {
		out = append(out, s.sources[n])
	}
	return out
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Handle answers one message. It returns the response to send, or nil for a
// notification or a response (the bridge sends no requests of its own).
func (s *Server) Handle(ctx context.Context, raw []byte) []byte {
	var m message
	if err := json.Unmarshal(raw, &m); err != nil || m.JSONRPC != "2.0" {
		return encode(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "parse error"}})
	}
	if m.Method == "" {
		return nil // a response to nothing we asked; ignore
	}
	if len(m.ID) == 0 || string(m.ID) == "null" {
		s.notification(m)
		return nil
	}
	result, rerr := s.request(ctx, m)
	if rerr != nil {
		return encode(response{JSONRPC: "2.0", ID: m.ID, Error: rerr})
	}
	return encode(response{JSONRPC: "2.0", ID: m.ID, Result: result})
}

func encode(r response) []byte {
	b, _ := json.Marshal(r)
	return b
}

func (s *Server) notification(m message) {
	switch m.Method {
	case "bridge/rotate_token":
		var p struct {
			Token string `json:"token"`
		}
		if json.Unmarshal(m.Params, &p) == nil && p.Token != "" && s.OnRotateToken != nil {
			_ = s.OnRotateToken(p.Token)
		}
	case "bridge/identity":
		var p struct {
			Name         string `json:"name"`
			Organization string `json:"organization"`
		}
		if json.Unmarshal(m.Params, &p) == nil && strings.TrimSpace(p.Name) != "" && s.OnIdentity != nil {
			s.OnIdentity(strings.TrimSpace(p.Name), strings.TrimSpace(p.Organization))
		}
	case "bridge/set_writes":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			s.writes.Store(p.Enabled)
		}
	case "bridge/desired_version":
		if s.OnDesiredVersion != nil {
			s.OnDesiredVersion(m.Params)
		}
	case "bridge/restart":
		if s.OnRestart != nil {
			s.OnRestart()
		}
	case "bridge/diagnostics":
		if s.OnDiagnostics != nil {
			s.OnDiagnostics(m.Params)
		}
	}
}

// complete marks a result as final, as every 2026-07-28 result says.
func complete(result map[string]any) map[string]any {
	result["resultType"] = "complete"
	return result
}

// requestedVersion is the MCP version a request names in params._meta.
func requestedVersion(params json.RawMessage) string {
	var p struct {
		Meta map[string]any `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	v, _ := p.Meta[VersionMeta].(string)
	return v
}

func (s *Server) request(ctx context.Context, m message) (any, *rpcError) {
	if v := requestedVersion(m.Params); v != ProtocolVersion {
		return nil, &rpcError{Code: UnsupportedVersion, Message: "only MCP " + ProtocolVersion + " (stateless) is spoken here",
			Data: map[string]any{"supported": []string{ProtocolVersion}, "requested": v}}
	}
	switch m.Method {
	case "server/discover":
		return complete(map[string]any{
			"supportedVersions": []string{ProtocolVersion},
			"capabilities":      map[string]any{"tools": map[string]any{}},
			"ttlMs":             0,
			"cacheScope":        "private",
			"_meta": map[string]any{
				"io.modelcontextprotocol/serverInfo": map[string]any{"name": "askchief-bridge", "version": s.Version},
			},
		}), nil
	case "ping":
		return complete(map[string]any{}), nil
	case "tools/list":
		return complete(map[string]any{"tools": s.tools(), "ttlMs": 0, "cacheScope": "private"}), nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params"}
		}
		if !s.enter() {
			return toolError(ErrDraining), nil
		}
		defer s.leave()
		out, err := s.call(ctx, p.Name, p.Arguments)
		if err != nil {
			return toolError(err), nil
		}
		text, _ := json.Marshal(out)
		return complete(map[string]any{
			"content":           []any{map[string]any{"type": "text", "text": string(text)}},
			"structuredContent": out,
		}), nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + m.Method}
	}
}

func toolError(err error) map[string]any {
	return complete(map[string]any{
		"content": []any{map[string]any{"type": "text", "text": err.Error()}},
		"isError": true,
	})
}

var errUnknownTool = errors.New("unknown tool")

type args struct {
	Key        string         `json:"key"`
	UploadURL  string         `json:"upload_url"`
	ChunkBytes int            `json:"chunk_bytes"`
	Connection string         `json:"connection"`
	Schema     string         `json:"schema"`
	Table      string         `json:"table"`
	SQL        string         `json:"sql"`
	Params     map[string]any `json:"params"`
}

func (s *Server) call(ctx context.Context, name string, raw json.RawMessage) (any, error) {
	var a args
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
	}
	if name == "execute" {
		if !s.writes.Load() {
			return nil, errors.New("writes are off for this bridge")
		}
		return nil, errors.New("this bridge version has no write operations")
	}
	src, ok := s.sources[a.Connection]
	if !ok {
		return nil, fmt.Errorf("no connection named %q on this bridge", a.Connection)
	}
	switch name {
	case "list_tables":
		tables, err := src.ListTables(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"tables": tables}, nil
	case "describe":
		if a.Table == "" {
			return nil, errors.New("table is required")
		}
		cols, err := src.Describe(ctx, a.Schema, a.Table)
		if err != nil {
			return nil, err
		}
		return map[string]any{"columns": cols}, nil
	case "query":
		if a.SQL == "" {
			return nil, errors.New("sql is required")
		}
		res, err := src.Query(ctx, a.SQL, a.Params)
		if err != nil {
			if errors.Is(err, sqlguard.ErrRefused) {
				return nil, err
			}
			return nil, fmt.Errorf("database error: %w", err)
		}
		return res, nil
	case "fetch_file":
		return s.fetchFile(ctx, src, a)
	}
	return nil, fmt.Errorf("%w: %s", errUnknownTool, name)
}

// fetchFile sends one attached file, read in chunks from the granted file
// table by its key, to an Ask Chief upload session; never the whole file in
// memory.
func (s *Server) fetchFile(ctx context.Context, src db.Source, a args) (any, error) {
	fs, ok := src.(db.FileSource)
	if !ok {
		return nil, errors.New("this connection can't read files")
	}
	if a.Key == "" || a.UploadURL == "" {
		return nil, errors.New("key and upload_url are required")
	}
	allowed := false
	prefixes := s.UploadTo
	if prefixes == nil {
		prefixes = UploadPrefixes
	}
	for _, p := range prefixes {
		if strings.HasPrefix(a.UploadURL, p) {
			allowed = true
		}
	}
	if !allowed {
		return nil, errors.New("upload_url is not an Ask Chief upload session")
	}
	chunk := a.ChunkBytes
	if chunk <= 0 {
		chunk = DefaultChunkBytes
	}
	chunk = min(chunk, MaxChunkBytes) / upload.Quantum * upload.Quantum
	if chunk == 0 {
		chunk = upload.Quantum
	}
	limit := s.MaxFileBytes
	if limit <= 0 {
		limit = DefaultMaxFile
	}
	size, err := fs.FileSize(ctx, a.Key)
	if err != nil {
		return nil, err
	}
	if size > limit {
		return nil, fmt.Errorf("the file is %d MB, over this bridge's %d MB limit", size>>20, limit>>20)
	}
	u := s.Uploader
	if u == nil {
		u = &upload.Uploader{}
	}
	read := func(ctx context.Context, off int64, n int) ([]byte, error) {
		return fs.FileChunk(ctx, a.Key, off, n)
	}
	res, err := u.Send(ctx, a.UploadURL, size, chunk, read)
	if err != nil {
		return nil, fmt.Errorf("sending the file: %w", err)
	}
	return res, nil
}

func (s *Server) tools() []any {
	conn := map[string]any{"type": "string", "description": "The connection's name on this bridge.", "enum": s.order}
	return []any{
		tool("list_tables", "The tables, views and functions this connection's login can read (only what the customer granted), with approximate row counts.",
			map[string]any{"connection": conn}, "connection"),
		tool("describe", "The readable columns of one table or view.",
			map[string]any{
				"connection": conn,
				"schema":     map[string]any{"type": "string", "description": "Schema, dbo by default."},
				"table":      map[string]any{"type": "string"},
			}, "connection", "table"),
		tool("query", fmt.Sprintf("Run one read-only SELECT (or WITH … SELECT) query. Parameters are bound by name (@name). Nothing is ever written: the query runs in a transaction that is rolled back. It reads without locks (READ UNCOMMITTED; table hints that take locks are refused) and on one CPU core (OPTION (MAXDOP 1) is added, or set in its own OPTION (…) at the end). At most %d rows; %s timeout.", db.MaxRows, db.QueryTimeout),
			map[string]any{
				"connection": conn,
				"sql":        map[string]any{"type": "string"},
				"params":     map[string]any{"type": "object", "description": "Values for @name parameters: strings, numbers, booleans or null."},
			}, "connection", "sql"),
		tool("fetch_file", "Send one attached file, by its key in the granted file table, to an Ask Chief upload session (in chunks; nothing is written to the database).",
			map[string]any{
				"connection":  conn,
				"key":         map[string]any{"type": "string", "description": "The file's key (e.g. its GUID)."},
				"upload_url":  map[string]any{"type": "string", "description": "The resumable upload session Ask Chief created."},
				"chunk_bytes": map[string]any{"type": "integer", "description": "Chunk size, a multiple of 256 KiB (default 8 MiB)."},
			}, "connection", "key", "upload_url"),
		tool("execute", "Writes. Off on this bridge: always refused.",
			map[string]any{"connection": conn}, "connection"),
	}
}

func tool(name, desc string, props map[string]any, required ...string) map[string]any {
	return map[string]any{
		"name":        name,
		"description": desc,
		"inputSchema": map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false},
	}
}
