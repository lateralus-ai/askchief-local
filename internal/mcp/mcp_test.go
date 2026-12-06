package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/sqlguard"
)

// fakeSource stands in for a database.
type fakeSource struct {
	queries []string
}

func (f *fakeSource) Name() string     { return "erp" }
func (f *fakeSource) Type() string     { return "mssql" }
func (f *fakeSource) Database() string { return "ERP" }
func (f *fakeSource) Close() error     { return nil }
func (f *fakeSource) ListTables(context.Context) ([]db.Table, error) {
	return []db.Table{{Schema: "dbo", Name: "work_orders", Kind: "table", AllColumns: true}}, nil
}
func (f *fakeSource) Describe(_ context.Context, _, name string) ([]db.Column, error) {
	return []db.Column{{Name: "ID", Type: "int"}}, nil
}
func (f *fakeSource) Query(_ context.Context, q string, _ map[string]any) (*db.Result, error) {
	if err := sqlguard.Check(q); err != nil {
		return nil, err
	}
	f.queries = append(f.queries, q)
	return &db.Result{Columns: []db.Column{{Name: "ID", Type: "int"}}, Rows: [][]any{{1}}, RowCount: 1}, nil
}
func (f *fakeSource) GrantsDigest(context.Context) (string, error) { return "d", nil }

// versioned is a request as the relay sends it: naming ProtocolVersion in
// params._meta. Anything not a JSON-RPC request is left as it is.
func versioned(msg string) string {
	var m map[string]any
	if json.Unmarshal([]byte(msg), &m) != nil || m["method"] == nil || m["id"] == nil {
		return msg
	}
	params, _ := m["params"].(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	params["_meta"] = map[string]any{VersionMeta: ProtocolVersion}
	m["params"] = params
	b, _ := json.Marshal(m)
	return string(b)
}

// call sends msg as the relay would, its version named (versioned).
func call(t *testing.T, s *Server, msg string) map[string]any {
	t.Helper()
	return raw(t, s, versioned(msg))
}

// raw sends msg exactly as given.
func raw(t *testing.T, s *Server, msg string) map[string]any {
	t.Helper()
	out := s.Handle(context.Background(), []byte(msg))
	if out == nil {
		t.Fatalf("no response to %s", msg)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDiscoverAndList(t *testing.T) {
	s := NewServer("1.0.0", []db.Source{&fakeSource{}})
	d := call(t, s, `{"jsonrpc":"2.0","id":"1","method":"server/discover"}`)
	res := d["result"].(map[string]any)
	if v := res["supportedVersions"].([]any); len(v) != 1 || v[0] != "2026-07-28" || d["id"] != "1" {
		t.Fatalf("discover %v", d)
	}
	if res["resultType"] != "complete" || res["cacheScope"] != "private" || res["ttlMs"].(float64) != 0 {
		t.Fatalf("discover %v", res)
	}
	info := res["_meta"].(map[string]any)["io.modelcontextprotocol/serverInfo"].(map[string]any)
	if info["name"] != "askchief-bridge" || info["version"] != "1.0.0" {
		t.Fatalf("serverInfo %v", info)
	}
	list := call(t, s, `{"jsonrpc":"2.0","id":"2","method":"tools/list"}`)
	if list["result"].(map[string]any)["resultType"] != "complete" {
		t.Fatalf("list %v", list)
	}
	tools := list["result"].(map[string]any)["tools"].([]any)
	var names []string
	for _, tl := range tools {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "list_tables,describe,query,fetch_file,execute" {
		t.Fatalf("tools %v", names)
	}
}

func TestQuery(t *testing.T) {
	src := &fakeSource{}
	s := NewServer("1.0.0", []db.Source{src})
	r := call(t, s, `{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"name":"query","arguments":{"connection":"erp","sql":"SELECT TOP 5 ID FROM work_orders"}}}`)
	res := r["result"].(map[string]any)
	if res["isError"] == true || res["structuredContent"].(map[string]any)["row_count"].(float64) != 1 {
		t.Fatalf("query %v", r)
	}
	if res["resultType"] != "complete" {
		t.Fatalf("query %v", r)
	}
	if len(src.queries) != 1 {
		t.Fatalf("queries %v", src.queries)
	}
}

func TestRefusalsAreToolErrors(t *testing.T) {
	s := NewServer("1.0.0", []db.Source{&fakeSource{}})
	for _, msg := range []string{
		`{"jsonrpc":"2.0","id":"4","method":"tools/call","params":{"name":"query","arguments":{"connection":"erp","sql":"DELETE FROM work_orders"}}}`,
		`{"jsonrpc":"2.0","id":"5","method":"tools/call","params":{"name":"query","arguments":{"connection":"other","sql":"SELECT 1"}}}`,
		`{"jsonrpc":"2.0","id":"6","method":"tools/call","params":{"name":"execute","arguments":{"connection":"erp"}}}`,
		`{"jsonrpc":"2.0","id":"7","method":"tools/call","params":{"name":"nope","arguments":{"connection":"erp"}}}`,
	} {
		r := call(t, s, msg)
		if res := r["result"].(map[string]any); res["isError"] != true || res["resultType"] != "complete" {
			t.Errorf("%s: %v, want a tool error", msg, r)
		}
	}
}

func TestWritesStayRefusedEvenWhenEnabled(t *testing.T) {
	s := NewServer("1.0.0", []db.Source{&fakeSource{}})
	if s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"bridge/set_writes","params":{"enabled":true}}`)) != nil {
		t.Fatal("a notification got a response")
	}
	if !s.WritesEnabled() {
		t.Fatal("writes flag not set")
	}
	r := call(t, s, `{"jsonrpc":"2.0","id":"8","method":"tools/call","params":{"name":"execute","arguments":{"connection":"erp"}}}`)
	if r["result"].(map[string]any)["isError"] != true {
		t.Fatalf("execute %v", r)
	}
}

func TestRotateToken(t *testing.T) {
	s := NewServer("1.0.0", nil)
	var got string
	s.OnRotateToken = func(tok string) error { got = tok; return nil }
	s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"bridge/rotate_token","params":{"token":"new"}}`))
	if got != "new" {
		t.Fatalf("token %q", got)
	}
}

// Only 2026-07-28: initialize, or a request naming another version or none,
// is refused with -32022 and the one spoken, and nothing runs.
func TestARequestOfAnotherVersionIsRefused(t *testing.T) {
	src := &fakeSource{}
	s := NewServer("1.0.0", []db.Source{src})
	for _, msg := range []string{
		`{"jsonrpc":"2.0","id":"1","method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":"2","method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2025-06-18"},"name":"query","arguments":{"connection":"erp","sql":"SELECT 1"}}}`,
		`{"jsonrpc":"2.0","id":"4","method":"tools/call","params":{"name":"query","arguments":{"connection":"erp","sql":"SELECT 1"}}}`,
	} {
		e, _ := raw(t, s, msg)["error"].(map[string]any)
		if e == nil || e["code"].(float64) != UnsupportedVersion {
			t.Fatalf("%s: %v", msg, e)
		}
		if got := e["data"].(map[string]any)["supported"].([]any); len(got) != 1 || got[0] != ProtocolVersion {
			t.Fatalf("supported %v", got)
		}
	}
	if len(src.queries) != 0 {
		t.Fatalf("a query ran: %v", src.queries)
	}
}

func TestProtocolErrors(t *testing.T) {
	s := NewServer("1.0.0", nil)
	if r := raw(t, s, `not json`); r["error"].(map[string]any)["code"].(float64) != -32700 {
		t.Fatalf("%v", r)
	}
	if r := call(t, s, `{"jsonrpc":"2.0","id":"9","method":"nope"}`); r["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("%v", r)
	}
	if s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":"10","result":{}}`)) != nil {
		t.Fatal("answered a response")
	}
}

// blockingSource holds each query until released.
type blockingSource struct {
	fakeSource
	started, release chan struct{}
}

func (b *blockingSource) Query(ctx context.Context, q string, args map[string]any) (*db.Result, error) {
	b.started <- struct{}{}
	<-b.release
	return b.fakeSource.Query(ctx, q, args)
}

func TestDrainWaitsForCallsInFlightAndRefusesNewOnes(t *testing.T) {
	src := &blockingSource{started: make(chan struct{}), release: make(chan struct{})}
	s := NewServer("1.0.0", []db.Source{src})
	q := `{"jsonrpc":"2.0","id":"1","method":"tools/call","params":{"name":"query","arguments":{"connection":"erp","sql":"SELECT TOP 5 ID FROM work_orders"}}}`
	first := make(chan map[string]any)
	go func() {
		out := s.Handle(context.Background(), []byte(versioned(q)))
		var m map[string]any
		json.Unmarshal(out, &m)
		first <- m
	}()
	<-src.started
	drained := make(chan struct{})
	go func() { s.Drain(context.Background()); close(drained) }()

	// A call after the drain began is refused, and does not wait.
	for {
		s.callMu.Lock()
		d := s.draining
		s.callMu.Unlock()
		if d {
			break
		}
	}
	later := call(t, s, q)["result"].(map[string]any)
	if later["isError"] != true || !strings.Contains(later["content"].([]any)[0].(map[string]any)["text"].(string), "restarting") {
		t.Fatalf("a call during the drain: %v", later)
	}
	select {
	case <-drained:
		t.Fatal("the drain ended with a call in flight")
	default:
	}
	close(src.release)
	if res := (<-first)["result"].(map[string]any); res["isError"] == true {
		t.Fatalf("the call in flight failed: %v", res)
	}
	<-drained
}

func TestCareNotificationsReachTheirHooks(t *testing.T) {
	s := NewServer("1.0.0", nil)
	var got []string
	s.OnDesiredVersion = func(p json.RawMessage) { got = append(got, "version "+string(p)) }
	s.OnRestart = func() { got = append(got, "restart") }
	s.OnDiagnostics = func(p json.RawMessage) { got = append(got, "diagnostics "+string(p)) }
	for _, m := range []string{
		`{"jsonrpc":"2.0","method":"bridge/desired_version","params":{"version":"v2"}}`,
		`{"jsonrpc":"2.0","method":"bridge/restart"}`,
		`{"jsonrpc":"2.0","method":"bridge/diagnostics","params":{"request_id":"d1"}}`,
	} {
		if out := s.Handle(context.Background(), []byte(m)); out != nil {
			t.Fatalf("a notification was answered: %s", out)
		}
	}
	want := `version {"version":"v2"}|restart|diagnostics {"request_id":"d1"}`
	if strings.Join(got, "|") != want {
		t.Fatalf("got %v", got)
	}
}

func TestUndrainTakesCallsAgain(t *testing.T) {
	s := NewServer("1.0.0", []db.Source{&fakeSource{}})
	s.Drain(context.Background())
	q := `{"jsonrpc":"2.0","id":"1","method":"tools/call","params":{"name":"query","arguments":{"connection":"erp","sql":"SELECT TOP 5 ID FROM work_orders"}}}`
	if call(t, s, q)["result"].(map[string]any)["isError"] != true {
		t.Fatal("answered while draining")
	}
	s.Undrain()
	if r := call(t, s, q)["result"].(map[string]any); r["isError"] == true {
		t.Fatalf("still refused after Undrain: %v", r)
	}
}

// A rename on Ask Chief's Connectors page reaches the bridge: its name and
// its organization's, as Ask Chief has them now. An empty name is ignored.
func TestTheBridgesNameFromAskChief(t *testing.T) {
	s := NewServer("v", nil)
	var got []string
	s.OnIdentity = func(name, org string) { got = append(got, name+"|"+org) }
	for _, msg := range []string{
		`{"jsonrpc":"2.0","method":"bridge/identity","params":{"name":" Office server ","organization":"Tavia Shipping"}}`,
		`{"jsonrpc":"2.0","method":"bridge/identity","params":{"name":"","organization":"X"}}`,
		`{"jsonrpc":"2.0","method":"bridge/identity","params":"nonsense"}`,
	} {
		if s.Handle(context.Background(), []byte(msg)) != nil {
			t.Fatalf("a notification was answered: %s", msg)
		}
	}
	if len(got) != 1 || got[0] != "Office server|Tavia Shipping" {
		t.Fatalf("named %v", got)
	}
}
