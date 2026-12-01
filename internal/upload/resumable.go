// Package upload sends a file to a Google Cloud Storage resumable upload
// session, chunk by chunk, using the standard resumable protocol: each PUT
// carries Content-Range: bytes first-last/total; the session answers 308 with
// the Range it has persisted until the last chunk, then 200 or 201. After a
// dropped connection or a server error the session is asked how far it got
// (Content-Range: bytes */total) and the upload resumes from there. The whole
// file is never held: chunks are read from their source as they are sent.
package upload

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // GCS reports an object's MD5: compared, not trusted for security
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Quantum is the granularity GCS requires of every chunk but the last.
const Quantum = 256 << 10

// ReadAt reads n bytes of the file starting at offset (0-based); it may
// return fewer only at the end of the file.
type ReadAt func(ctx context.Context, offset int64, n int) ([]byte, error)

// Result is what was uploaded.
type Result struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	// MD5 is base64, as GCS reports an object's md5Hash.
	MD5 string `json:"md5"`
}

// Uploader sends files to resumable sessions.
type Uploader struct {
	Client *http.Client
	// Retries is how many times one chunk is retried after a dropped
	// connection or a server error (default 5).
	Retries int
	// Backoff is the wait before a retry (doubled each time; default 1s).
	Backoff time.Duration
	// Sleep waits (tests replace it).
	Sleep func(ctx context.Context, d time.Duration) error
}

// Send uploads total bytes, read with read in chunks of chunk bytes (a
// multiple of Quantum), to the session at url.
func (u *Uploader) Send(ctx context.Context, url string, total int64, chunk int, read ReadAt) (*Result, error) {
	if chunk <= 0 || chunk%Quantum != 0 {
		return nil, fmt.Errorf("chunk size must be a positive multiple of %d", Quantum)
	}
	sha, sum5 := sha256.New(), md5.New() //nolint:gosec
	hashed := int64(0)
	hashTo := func(buf []byte, start, end int64) {
		// Hash the confirmed bytes [hashed, end) that lie in buf (from start).
		if end > hashed && hashed >= start {
			w := io.MultiWriter(sha, sum5)
			w.Write(buf[hashed-start : end-start]) //nolint:errcheck
			hashed = end
		}
	}
	if total == 0 {
		done, _, err := u.put(ctx, url, nil, 0, 0)
		if err != nil {
			return nil, err
		}
		if !done {
			return nil, errors.New("the upload session did not complete an empty file")
		}
		return result(0, sha, sum5), nil
	}
	offset := int64(0)
	for offset < total {
		n := int64(chunk)
		if offset+n > total {
			n = total - offset
		}
		buf, err := read(ctx, offset, int(n))
		if err != nil {
			return nil, err
		}
		if int64(len(buf)) != n {
			return nil, fmt.Errorf("the file changed while it was read (expected %d bytes at %d, got %d)", n, offset, len(buf))
		}
		done, persisted, err := u.putRetrying(ctx, url, buf, offset, total)
		if err != nil {
			return nil, err
		}
		if done {
			hashTo(buf, offset, offset+n)
			if hashed != total {
				return nil, errors.New("the upload session completed before the whole file was sent")
			}
			return result(total, sha, sum5), nil
		}
		if persisted <= offset || persisted > offset+n {
			// Nothing of this chunk kept (or a range we didn't send): resend
			// from where the session is.
			if persisted > offset+n {
				return nil, fmt.Errorf("the upload session reports %d bytes, more than sent", persisted)
			}
			offset = persisted
			continue
		}
		hashTo(buf, offset, persisted)
		offset = persisted
	}
	return nil, errors.New("the upload session never completed")
}

func result(total int64, sha, sum5 hash.Hash) *Result {
	return &Result{Bytes: total, SHA256: hex.EncodeToString(sha.Sum(nil)), MD5: base64.StdEncoding.EncodeToString(sum5.Sum(nil))}
}

// putRetrying sends one chunk, asking the session how far it got and
// retrying after a dropped connection or a server error. persisted is the
// number of bytes the session holds (when not done).
func (u *Uploader) putRetrying(ctx context.Context, url string, buf []byte, offset, total int64) (done bool, persisted int64, err error) {
	retries, wait := u.Retries, u.Backoff
	if retries <= 0 {
		retries = 5
	}
	if wait <= 0 {
		wait = time.Second
	}
	for attempt := 0; ; attempt++ {
		done, persisted, err = u.put(ctx, url, buf, offset, total)
		if err == nil {
			return done, persisted, nil
		}
		var perm *permanentError
		if errors.As(err, &perm) || attempt >= retries || ctx.Err() != nil {
			return false, 0, err
		}
		if serr := u.sleep(ctx, wait); serr != nil {
			return false, 0, serr
		}
		wait *= 2
		// Where is the session now? Resume from there.
		d, p, qerr := u.status(ctx, url, total)
		if qerr == nil {
			if d {
				return true, total, nil
			}
			if p != offset {
				return false, p, nil
			}
		}
	}
}

type permanentError struct{ msg string }

func (e *permanentError) Error() string { return e.msg }

func (u *Uploader) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
}

func (u *Uploader) sleep(ctx context.Context, d time.Duration) error {
	if u.Sleep != nil {
		return u.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// put sends buf as bytes [offset, offset+len) of total.
func (u *Uploader) put(ctx context.Context, url string, buf []byte, offset, total int64) (bool, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(buf))
	if err != nil {
		return false, 0, &permanentError{err.Error()}
	}
	req.ContentLength = int64(len(buf))
	if len(buf) == 0 {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", total))
	} else {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+int64(len(buf))-1, total))
	}
	return u.do(req)
}

// status asks the session how many bytes it holds.
func (u *Uploader) status(ctx context.Context, url string, total int64) (bool, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, nil)
	if err != nil {
		return false, 0, err
	}
	req.ContentLength = 0
	req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", total))
	return u.do(req)
}

func (u *Uploader) do(req *http.Request) (bool, int64, error) {
	resp, err := u.client().Do(req)
	if err != nil {
		return false, 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) //nolint:errcheck
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated:
		return true, 0, nil
	case resp.StatusCode == http.StatusPermanentRedirect:
		return false, persistedFrom(resp.Header.Get("Range")), nil
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout:
		return false, 0, fmt.Errorf("the upload session answered %s", resp.Status)
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return false, 0, &permanentError{"the upload session expired or was cancelled (" + resp.Status + ")"}
	default:
		return false, 0, &permanentError{"the upload session refused the file (" + resp.Status + ")"}
	}
}

// persistedFrom reads "bytes=0-N" as N+1 bytes persisted; none: 0.
func persistedFrom(r string) int64 {
	r = strings.TrimPrefix(strings.TrimSpace(r), "bytes=")
	_, last, ok := strings.Cut(r, "-")
	if !ok {
		return 0
	}
	n, err := strconv.ParseInt(last, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n + 1
}
