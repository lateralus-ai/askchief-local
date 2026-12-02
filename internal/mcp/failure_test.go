package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// What the relay sends down the tunnel, from a newer Ask Chief (fields this
// bridge doesn't know) or malformed: newer fields are ignored and the
// message still acts; malformed ones are dropped, never answered, and never
// end the tunnel (docs/failure-matrix.md, "Tunnel messages").
func TestTunnelMessagesFromANewerOrBrokenRelay(t *testing.T) {
	s := NewServer("v", nil)
	var got []string
	s.OnIdentity = func(name, org string) { got = append(got, "identity "+name+"|"+org) }
	s.OnRotateToken = func(tok string) error { got = append(got, "rotate "+tok); return nil }
	s.OnDesiredVersion = func(p json.RawMessage) { got = append(got, "version") }
	s.OnRestart = func() { got = append(got, "restart") }
	s.OnDiagnostics = func(p json.RawMessage) { got = append(got, "diagnostics") }
	for _, m := range []string{
		`{"jsonrpc":"2.0","method":"bridge/identity","params":{"name":"N","organization":"O","avatar":"x.png"},"meta":{"trace":"1"}}`,
		`{"jsonrpc":"2.0","method":"bridge/rotate_token","params":{"token":"t2","expires_at":"2027-01-01"}}`,
		`{"jsonrpc":"2.0","method":"bridge/set_writes","params":{"enabled":false,"reason":"policy"}}`,
		`{"jsonrpc":"2.0","method":"bridge/desired_version","params":{"version":"v2","channel":"pilot"}}`,
		`{"jsonrpc":"2.0","method":"bridge/restart","params":{"why":"asked"}}`,
		`{"jsonrpc":"2.0","method":"bridge/diagnostics","params":{"request_id":"d1","max_bytes":1,"since":"1h"}}`,
		// A method a newer relay sends that this bridge doesn't know.
		`{"jsonrpc":"2.0","method":"bridge/something_new","params":{"x":1}}`,
		// Malformed params: dropped.
		`{"jsonrpc":"2.0","method":"bridge/rotate_token","params":{"token":7}}`,
		`{"jsonrpc":"2.0","method":"bridge/rotate_token","params":{"token":""}}`,
		`{"jsonrpc":"2.0","method":"bridge/identity","params":[1,2]}`,
	} {
		if out := s.Handle(context.Background(), []byte(m)); out != nil {
			t.Fatalf("a notification was answered: %s -> %s", m, out)
		}
	}
	want := "identity N|O,rotate t2,version,restart,diagnostics"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v", got)
	}
	// A request with newer fields is answered; an unknown method is
	// "method not found", the tunnel stays.
	r := call(t, s, `{"jsonrpc":"2.0","id":"1","method":"initialize","params":{"protocolVersion":"2099-01-01","capabilities":{"new":{}}},"extra":true}`)
	if r["result"].(map[string]any)["protocolVersion"] == "" {
		t.Fatalf("initialize %v", r)
	}
	if r := call(t, s, `{"jsonrpc":"2.0","id":"2","method":"bridge/new_request"}`); r["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("%v", r)
	}
}
