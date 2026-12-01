package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/upload"
)

// fileSource is a connection with a file store: one file per key.
type fileSource struct {
	fakeSource
	files map[string][]byte
	reads int
}

func (f *fileSource) FileSize(_ context.Context, key string) (int64, error) {
	b, ok := f.files[key]
	if !ok {
		return 0, db.ErrFileNotFound
	}
	return int64(len(b)), nil
}

func (f *fileSource) FileChunk(_ context.Context, key string, off int64, n int) ([]byte, error) {
	f.reads++
	b := f.files[key]
	end := min(int(off)+n, len(b))
	return append([]byte(nil), b[off:end]...), nil
}

// gcs is a resumable session that accepts every chunk in order.
type gcs struct {
	mu   sync.Mutex
	data []byte
}

func (g *gcs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	g.data = append(g.data, b...)
	cr := r.Header.Get("Content-Range")
	if strings.HasSuffix(cr, "/"+itoa(len(g.data))) || strings.HasSuffix(cr, "*/0") {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Range", "bytes=0-"+itoa(len(g.data)-1))
	w.WriteHeader(http.StatusPermanentRedirect)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func fileServer(t *testing.T, src *fileSource, url string) *Server {
	t.Helper()
	s := NewServer("1.0.0", []db.Source{src})
	s.UploadTo = []string{url}
	s.Uploader = &upload.Uploader{Sleep: func(context.Context, time.Duration) error { return nil }}
	return s
}

func fetch(t *testing.T, s *Server, key, url string) map[string]any {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"connection": "erp", "key": key, "upload_url": url, "chunk_bytes": 256 << 10})
	r := call(t, s, `{"jsonrpc":"2.0","id":"9","method":"tools/call","params":{"name":"fetch_file","arguments":`+string(args)+`}}`)
	return r["result"].(map[string]any)
}

func TestFetchFileSendsTheFileInChunks(t *testing.T) {
	g := &gcs{}
	srv := httptest.NewServer(g)
	defer srv.Close()
	body := make([]byte, 600<<10)
	for i := range body {
		body[i] = byte(i)
	}
	src := &fileSource{files: map[string][]byte{"G1": body}}
	res := fetch(t, fileServer(t, src, srv.URL), "G1", srv.URL+"/session")
	if res["isError"] == true {
		t.Fatalf("fetch_file failed: %v", res)
	}
	out := res["structuredContent"].(map[string]any)
	if out["bytes"].(float64) != float64(len(body)) || len(g.data) != len(body) || src.reads != 3 {
		t.Fatalf("sent %v bytes, session holds %d, %d reads", out["bytes"], len(g.data), src.reads)
	}
}

func TestFetchFileRefusesOtherDestinations(t *testing.T) {
	src := &fileSource{files: map[string][]byte{"G1": []byte("x")}}
	s := NewServer("1.0.0", []db.Source{src})
	res := fetch(t, s, "G1", "https://example.com/steal")
	if res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "not an Ask Chief upload session") {
		t.Fatalf("an upload anywhere but GCS must be refused: %v", res)
	}
	if src.reads != 0 {
		t.Fatal("nothing may be read before the destination is checked")
	}
}

func TestFetchFileRespectsTheSizeLimit(t *testing.T) {
	g := &gcs{}
	srv := httptest.NewServer(g)
	defer srv.Close()
	src := &fileSource{files: map[string][]byte{"G1": make([]byte, 2048)}}
	s := fileServer(t, src, srv.URL)
	s.MaxFileBytes = 1024
	res := fetch(t, s, "G1", srv.URL+"/s")
	if res["isError"] != true || src.reads != 0 || len(g.data) != 0 {
		t.Fatalf("a file over the limit must be refused before reading: %v", res)
	}
}

func TestFetchFileUnknownKeyAndNoFileStore(t *testing.T) {
	srv := httptest.NewServer(&gcs{})
	defer srv.Close()
	res := fetch(t, fileServer(t, &fileSource{files: map[string][]byte{}}, srv.URL), "nope", srv.URL+"/s")
	if res["isError"] != true {
		t.Fatal("an unknown key must fail")
	}
	plain := NewServer("1.0.0", []db.Source{&fakeSource{}})
	plain.UploadTo = []string{srv.URL}
	if res := fetch(t, plain, "G1", srv.URL+"/s"); res["isError"] != true {
		t.Fatal("a connection without files must fail")
	}
}
