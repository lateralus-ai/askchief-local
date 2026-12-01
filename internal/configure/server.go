package configure

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed page.html
var page []byte

// Server serves the configuration screen on 127.0.0.1, behind a one-time
// token in the URL, until the administrator clicks Done (or ctx ends).
type Server struct {
	Session *Session
	// Port is the local port (0: a random free one).
	Port int
	// OpenBrowser opens the page in the default browser.
	OpenBrowser bool
	// Ready is called with the page's URL once it is listening.
	Ready func(url string)
	// Listen is the address to listen on (default 127.0.0.1). In a container
	// it may be 0.0.0.0, with Port published on the host's 127.0.0.1 only:
	// the page's URL and the Host check still use 127.0.0.1:Port.
	Listen string

	token string
	addr  string
	done  chan struct{}
	once  sync.Once
}

// finish ends the screen (Done clicked), once.
func (s *Server) finish() { s.once.Do(func() { close(s.done) }) }

// Run serves until Done is clicked or ctx ends.
func (s *Server) Run(ctx context.Context) error {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	s.token = hex.EncodeToString(b)
	s.done = make(chan struct{})
	listen := s.Listen
	if listen == "" || listen == "localhost" {
		listen = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(listen, fmt.Sprint(s.Port)))
	if err != nil {
		return err
	}
	// The address the browser uses (and the only Host accepted): the
	// loopback address and the port, which in a container is the port
	// published on the host's loopback.
	s.addr = net.JoinHostPort("127.0.0.1", fmt.Sprint(ln.Addr().(*net.TCPAddr).Port))
	url := fmt.Sprintf("http://%s/%s/", s.addr, s.token)
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln) //nolint:errcheck
	if s.Ready != nil {
		s.Ready(url)
	}
	if s.OpenBrowser {
		openBrowser(url)
	}
	select {
	case <-ctx.Done():
	case <-s.done:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Start() //nolint:errcheck
}

// ServeHTTP checks the request is for this screen (its token, its own
// host and origin, so no other web page can drive it) and routes it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !s.sameHost(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/"+s.token+"/")
	if !ok || subtle.ConstantTimeCompare([]byte(strings.SplitN(r.URL.Path, "/", 3)[1]), []byte(s.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	if rest == "" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		w.Write(page) //nolint:errcheck
		return
	}
	if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	switch rest {
	case "api/state":
		cat, src, err := s.Session.Catalog(ctx)
		resp := map[string]any{"connections": s.Session.Connections()}
		if err == nil {
			resp["catalog_version"], resp["catalog_source"] = cat.Version, src
		}
		writeJSON(w, resp, nil)
	case "api/inspect":
		var d Draft
		if decode(w, r, &d) {
			out, err := s.Session.Inspect(ctx, d)
			writeJSON(w, out, err)
		}
	case "api/preview":
		var req struct {
			Name    string   `json:"name"`
			Choices []Choice `json:"choices"`
		}
		if decode(w, r, &req) {
			out, err := s.Session.Preview(req.Name, req.Choices)
			writeJSON(w, map[string]any{"statements": out}, err)
		}
	case "api/apply":
		var req struct {
			Draft   Draft    `json:"draft"`
			Choices []Choice `json:"choices"`
		}
		if decode(w, r, &req) {
			out, err := s.Session.Apply(ctx, req.Draft, req.Choices)
			writeJSON(w, out, err)
		}
	case "api/done":
		writeJSON(w, map[string]any{"ok": true}, nil)
		s.finish()
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) sameHost(r *http.Request) bool {
	if r.Host == s.addr {
		return true
	}
	_, port, _ := net.SplitHostPort(s.addr)
	return r.Host == net.JoinHostPort("localhost", port)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, nil, fmt.Errorf("bad request: %w", err))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()}) //nolint:errcheck
		return
	}
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}
