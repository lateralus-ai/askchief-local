package upload

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSession is a GCS resumable upload session: it keeps what it was sent,
// answers 308 with its Range until the last byte, then 200; fail can make a
// request fail (a 503, or keep only part of the chunk) before it is handled.
type fakeSession struct {
	mu    sync.Mutex
	data  []byte
	total int64
	done  bool
	puts  int
	fail  func(n int, w http.ResponseWriter, body []byte, first int64) (handled bool)
}

func (f *fakeSession) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	cr := r.Header.Get("Content-Range")
	f.puts++
	spec := strings.TrimPrefix(cr, "bytes ")
	rng, tot, _ := strings.Cut(spec, "/")
	total, _ := strconv.ParseInt(tot, 10, 64)
	f.total = total
	if rng == "*" { // a status query, or an empty file
		if total == 0 {
			f.done = true
			w.WriteHeader(http.StatusOK)
			return
		}
		f.answer(w)
		return
	}
	a, b, _ := strings.Cut(rng, "-")
	first, _ := strconv.ParseInt(a, 10, 64)
	last, _ := strconv.ParseInt(b, 10, 64)
	if f.fail != nil && f.fail(f.puts, w, body, first) {
		return
	}
	if first != int64(len(f.data)) || last-first+1 != int64(len(body)) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.data = append(f.data, body...)
	f.answer(w)
}

func (f *fakeSession) answer(w http.ResponseWriter) {
	if int64(len(f.data)) == f.total {
		f.done = true
		w.WriteHeader(http.StatusOK)
		return
	}
	if len(f.data) > 0 {
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(f.data)-1))
	}
	w.WriteHeader(http.StatusPermanentRedirect)
}

func source(b []byte) ReadAt {
	return func(_ context.Context, off int64, n int) ([]byte, error) {
		end := min(int(off)+n, len(b))
		return append([]byte(nil), b[off:end]...), nil
	}
}

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/1000)
	}
	return b
}

func check(t *testing.T, got *Result, want []byte) {
	t.Helper()
	s := sha256.Sum256(want)
	m := md5.Sum(want) //nolint:gosec
	if got.Bytes != int64(len(want)) || got.SHA256 != hex.EncodeToString(s[:]) || got.MD5 != base64.StdEncoding.EncodeToString(m[:]) {
		t.Fatalf("result %+v does not describe the %d bytes sent", got, len(want))
	}
}

func uploader() *Uploader {
	return &Uploader{Sleep: func(context.Context, time.Duration) error { return nil }}
}

func TestSendsAFileInChunks(t *testing.T) {
	want := payload(3*Quantum + 1234)
	f := &fakeSession{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	got, err := uploader().Send(context.Background(), srv.URL, int64(len(want)), Quantum, source(want))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.data, want) || !f.done || f.puts != 4 {
		t.Fatalf("session has %d bytes, done=%v, after %d puts", len(f.data), f.done, f.puts)
	}
	check(t, got, want)
}

func TestAnEmptyFile(t *testing.T) {
	f := &fakeSession{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	got, err := uploader().Send(context.Background(), srv.URL, 0, Quantum, source(nil))
	if err != nil || !f.done {
		t.Fatalf("err %v done %v", err, f.done)
	}
	check(t, got, nil)
}

func TestResumesAfterAServerError(t *testing.T) {
	want := payload(2*Quantum + 10)
	f := &fakeSession{fail: func(n int, w http.ResponseWriter, _ []byte, _ int64) bool {
		if n == 2 { // the second chunk's first try
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	got, err := uploader().Send(context.Background(), srv.URL, int64(len(want)), Quantum, source(want))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.data, want) {
		t.Fatalf("session holds %d bytes", len(f.data))
	}
	check(t, got, want)
}

func TestResendsWhatTheSessionDidNotKeep(t *testing.T) {
	want := payload(2 * Quantum)
	f := &fakeSession{}
	f.fail = func(n int, w http.ResponseWriter, body []byte, first int64) bool {
		if n == 1 { // keep only half of the first chunk
			f.data = append(f.data, body[:Quantum/2]...)
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", Quantum/2-1))
			w.WriteHeader(http.StatusPermanentRedirect)
			return true
		}
		return false
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	got, err := uploader().Send(context.Background(), srv.URL, int64(len(want)), Quantum, source(want))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.data, want) {
		t.Fatalf("session holds %d bytes, want %d", len(f.data), len(want))
	}
	check(t, got, want)
}

func TestAnExpiredSessionIsNotRetried(t *testing.T) {
	f := &fakeSession{fail: func(int, http.ResponseWriter, []byte, int64) bool { return false }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.puts++
		f.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	_, err := uploader().Send(context.Background(), srv.URL, 10, Quantum, source(payload(10)))
	if err == nil || !strings.Contains(err.Error(), "expired") || f.puts != 1 {
		t.Fatalf("err %v after %d puts", err, f.puts)
	}
}

func TestGivesUpAfterItsRetries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	u := uploader()
	u.Retries = 2
	if _, err := u.Send(context.Background(), srv.URL, 10, Quantum, source(payload(10))); err == nil {
		t.Fatal("a session that always fails must fail the upload")
	}
}

func TestRefusesAChunkSizeGCSWouldReject(t *testing.T) {
	if _, err := uploader().Send(context.Background(), "http://x", 10, 1000, source(payload(10))); err == nil {
		t.Fatal("a chunk size that is not a multiple of 256 KiB must be refused")
	}
}

func TestAFileThatShrinksWhileReadFails(t *testing.T) {
	f := &fakeSession{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	short := func(context.Context, int64, int) ([]byte, error) { return []byte("abc"), nil }
	if _, err := uploader().Send(context.Background(), srv.URL, 10, Quantum, short); err == nil {
		t.Fatal("a short read must fail the upload")
	}
}
