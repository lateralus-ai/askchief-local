package configure

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
)

func startServer(t *testing.T) (string, *Server) {
	t.Helper()
	c, _ := catalog.Bundled("mssql")
	s := &Session{Path: filepath.Join(t.TempDir(), "config.json"), Cfg: &config.Config{RelayURL: "https://relay.example", BridgeToken: "t"}}
	s.UseCatalog(c, "test")
	urls := make(chan string, 1)
	srv := &Server{Session: s, Ready: func(u string) { urls <- u }}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Run(ctx) //nolint:errcheck
	select {
	case u := <-urls:
		return u, srv
	case <-time.After(5 * time.Second):
		t.Fatal("the screen didn't start")
	}
	return "", nil
}

func post(t *testing.T, url, body string, hdr map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestServerGuards(t *testing.T) {
	u, srv := startServer(t)
	if !strings.HasPrefix(u, "http://127.0.0.1:") {
		t.Fatalf("listens on loopback only: %s", u)
	}
	if code, body := post(t, u+"api/state", "{}", nil); code != 200 || !strings.Contains(body, `"catalog_version":"builtin-example-1"`) {
		t.Errorf("state: %d %s", code, body)
	}
	wrongToken := strings.Replace(u, srv.token, strings.Repeat("0", len(srv.token)), 1)
	if code, _ := post(t, wrongToken+"api/state", "{}", nil); code != 404 {
		t.Errorf("wrong token: %d", code)
	}
	if code, _ := post(t, u+"api/state", "{}", map[string]string{"Host": "evil.example"}); code != 403 {
		t.Errorf("another host (DNS rebinding): %d", code)
	}
	if code, _ := post(t, u+"api/state", "{}", map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Errorf("another origin: %d", code)
	}
	if code, _ := post(t, u+"api/state", "{}", map[string]string{"Content-Type": "text/plain"}); code != 405 {
		t.Errorf("a form post (no JSON): %d", code)
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Ask Chief bridge") || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("page: %d", resp.StatusCode)
	}
	if code, body := post(t, u+"api/preview", `{"name":"x","choices":[]}`, nil); code != 422 || !strings.Contains(body, "inspect the connection first") {
		t.Errorf("preview before inspect: %d %s", code, body)
	}
	if code, _ := post(t, u+"api/inspect", `{"name":"x","bogus":1}`, nil); code != 422 {
		t.Errorf("unknown fields refused: %d", code)
	}
	if code, body := post(t, u+"api/inspect", `{"name":"x","server":"s","database":"d","mode":"create"}`, nil); code != 422 || !strings.Contains(body, "administrator") {
		t.Errorf("create without an administrator: %d %s", code, body)
	}
}

func TestUnattendedRefusesPasswordsInTheFile(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "sel.json")
	os.WriteFile(f, []byte(`{"connections":[{"name":"erp","server":"s","database":"d","mode":"create","admin_user":"sa","admin_password":"secret","objects":"detected"}]}`), 0o600)
	s := &Session{Path: filepath.Join(dir, "config.json"), Cfg: &config.Config{RelayURL: "https://r", BridgeToken: "t"}}
	err := RunUnattended(context.Background(), s, f, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "environment variable") {
		t.Fatalf("got %v", err)
	}
}
