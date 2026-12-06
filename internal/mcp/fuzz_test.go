package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/sqlguard"
)

// FuzzHandle: whatever the relay sends, the bridge never panics, answers with
// well-formed JSON-RPC 2.0 (or nothing, for a notification), and never lets a
// query past the guard or a write through.
func FuzzHandle(f *testing.F) {
	for _, s := range []string{
		`{"jsonrpc":"2.0","id":"1","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":"1","method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":"2","method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"name":"query","arguments":{"connection":"erp","sql":"SELECT TOP 5 ID FROM work_orders"}}}`,
		`{"jsonrpc":"2.0","id":"4","method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"name":"execute","arguments":{"connection":"erp","sql":"DELETE FROM t"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"name":"describe","arguments":{"connection":"erp","table":"dbo.work_orders"}}}`,
		`{"jsonrpc":"2.0","method":"bridge/rotate_token","params":{"token":"x"}}`,
		`{"jsonrpc":"2.0","method":"bridge/set_writes","params":{"enabled":true}}`,
		`{"jsonrpc":"2.0","id":"6","result":{}}`,
		`[]`, `null`, `{"id":{}}`, `{"jsonrpc":"1.0","id":"7","method":"x"}`, "\x00",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		src := &fakeSource{}
		s := NewServer("fuzz", []db.Source{src})
		s.OnRotateToken = func(string) error { return nil }
		out := s.Handle(context.Background(), raw)
		if out != nil {
			var r struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Result  json.RawMessage `json:"result"`
				Error   *struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(out, &r); err != nil {
				t.Fatalf("answer to %q is not JSON: %v: %q", raw, err, out)
			}
			if r.JSONRPC != "2.0" {
				t.Fatalf("answer to %q is not JSON-RPC 2.0: %q", raw, out)
			}
			if (r.Result == nil) == (r.Error == nil) {
				t.Fatalf("answer to %q has neither or both result and error: %q", raw, out)
			}
		}
		for _, q := range src.queries {
			if err := sqlguard.Check(q); err != nil {
				t.Fatalf("query %q reached the database: %v", q, err)
			}
		}
	})
}
