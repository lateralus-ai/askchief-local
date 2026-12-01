package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const prefix = "https://releases.test/download/"

// release is a signed release made with a throwaway key.
type release struct {
	key     ed25519.PublicKey
	files   map[string][]byte
	version string
}

func newRelease(t *testing.T, version string, binary []byte) *release {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return signedWith(pub, priv, version, binary)
}

func signedWith(pub ed25519.PublicKey, priv ed25519.PrivateKey, version string, binary []byte) *release {
	name := AssetName("linux", "amd64")
	sum := sha256.Sum256(binary)
	sums := []byte(fmt.Sprintf("%s  %s\n%s  other-file\n", hex.EncodeToString(sum[:]), name, strings.Repeat("0", 64)))
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, SignedMessage(version, sums)))
	base := prefix + version + "/"
	return &release{key: pub, version: version, files: map[string][]byte{
		base + name:             binary,
		base + "SHA256SUMS":     sums,
		base + "SHA256SUMS.sig": []byte(sig + "\n"),
	}}
}

func (r *release) offer() Offer {
	base := prefix + r.version + "/"
	name := AssetName("linux", "amd64")
	sum := sha256.Sum256(r.files[base+name])
	return Offer{
		Version: r.version, URL: base + name, SHA256: hex.EncodeToString(sum[:]),
		SumsURL: base + "SHA256SUMS", SumsSigURL: base + "SHA256SUMS.sig",
	}
}

type fakeFetch struct {
	mu    sync.Mutex
	files map[string][]byte
	got   []string
}

func (f *fakeFetch) Fetch(_ context.Context, u string, max int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, u)
	b, ok := f.files[u]
	if !ok {
		return nil, errors.New("404 " + u)
	}
	if int64(len(b)) > max {
		return nil, errors.New("too large")
	}
	return b, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock(hhmm string) *clock {
	t, _ := time.Parse("2006-01-02 15:04", "2026-12-02 "+hhmm)
	return &clock{t}
}
func read(t *testing.T, p string) string { b, _ := os.ReadFile(p); return string(b) }

type bridge struct {
	u        *Updater
	bin      string
	restarts []string
	drained  int
	clock    *clock
}

// installed is a bridge running "v1.0.0" as a systemd service, its binary in a
// temporary folder.
func installed(t *testing.T, r *release) *bridge {
	t.Helper()
	dir := t.TempDir()
	b := &bridge{bin: filepath.Join(dir, "askchief-bridge"), clock: newClock("12:00")}
	if err := os.WriteFile(b.bin, []byte("v1 binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.u = b.run("v1.0.0", r)
	return b
}

// run is a start of the binary now in place, reporting version.
func (b *bridge) run(version string, r *release) *Updater {
	return &Updater{
		Current: version, Runtime: RuntimeSystemd, BinaryPath: b.bin,
		StatePath: filepath.Join(filepath.Dir(b.bin), "update.json"),
		Key:       r.key, Fetch: &fakeFetch{files: r.files}, Prefix: prefix,
		GOOS: "linux", GOARCH: "amd64", Now: b.clock.now,
		Drain:   func() { b.drained++ },
		Restart: func(why string) { b.restarts = append(b.restarts, why) },
	}
}

func TestAVerifiedReleaseIsSwappedInAndTheBridgeRestarts(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	if err := b.u.Start(); err != nil {
		t.Fatal(err)
	}
	b.u.Offer(context.Background(), r.offer())
	if got := read(t, b.bin); got != "v2 binary" {
		t.Fatalf("installed binary = %q", got)
	}
	if got := read(t, b.bin+".prev"); got != "v1 binary" {
		t.Fatalf("kept binary = %q", got)
	}
	if b.drained != 1 || len(b.restarts) != 1 {
		t.Fatalf("drained %d, restarts %v", b.drained, b.restarts)
	}
	if s := LoadState(b.u.StatePath); s.State != StateProbation || s.Version != "v2.0.0" || s.Previous != "v1.0.0" {
		t.Fatalf("state %+v", s)
	}
}

func TestTheNewVersionIsHealthyOnceItStaysConnected(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	b.u.Offer(context.Background(), r.offer())

	v2 := b.run("v2.0.0", r)
	if err := v2.Start(); err != nil {
		t.Fatal(err)
	}
	v2.Link(true)
	b.clock.add(30 * time.Second)
	v2.Link(true)
	if s := LoadState(v2.StatePath); s.State != StateProbation {
		t.Fatalf("healthy too soon: %+v", s)
	}
	b.clock.add(31 * time.Second)
	v2.Link(true)
	if s := LoadState(v2.StatePath); s.State != StateHealthy {
		t.Fatalf("state %+v", s)
	}
	if got := v2.Report()["state"]; got != StateHealthy {
		t.Fatalf("report %v", got)
	}
}

func TestADisconnectRestartsTheStableClock(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	b.u.Offer(context.Background(), r.offer())
	v2 := b.run("v2.0.0", r)
	v2.Start()
	v2.Link(true)
	b.clock.add(50 * time.Second)
	v2.Link(false)
	b.clock.add(20 * time.Second)
	v2.Link(true)
	if s := LoadState(v2.StatePath); s.State != StateProbation {
		t.Fatalf("a connection that dropped counted as stable: %+v", s)
	}
}

func TestANewVersionThatKeepsStoppingIsRolledBack(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	b.u.Offer(context.Background(), r.offer())
	for i := 1; i <= 2; i++ {
		if err := b.run("v2.0.0", r).Start(); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	err := b.run("v2.0.0", r).Start()
	if !errors.Is(err, ErrRollback) {
		t.Fatalf("third start: %v", err)
	}
	if got := read(t, b.bin); got != "v1 binary" {
		t.Fatalf("installed binary = %q", got)
	}
	if got := read(t, b.bin+".failed"); got != "v2 binary" {
		t.Fatalf("failed binary = %q", got)
	}
	s := LoadState(b.u.StatePath)
	if s.State != StateRolledBack || s.Version != "v2.0.0" || len(s.Refused) != 1 {
		t.Fatalf("state %+v", s)
	}

	// Back on v1, the same version is not taken again.
	v1 := b.run("v1.0.0", r)
	if err := v1.Start(); err != nil {
		t.Fatal(err)
	}
	v1.Offer(context.Background(), r.offer())
	if read(t, b.bin) != "v1 binary" || len(b.restarts) != 1 {
		t.Fatal("a rolled-back version was installed again")
	}
	if got := v1.Report()["state"]; got != StateRolledBack {
		t.Fatalf("report %v", got)
	}
}

func TestANewVersionThatNeverConnectsIsRolledBackAtItsDeadline(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	b.u.Offer(context.Background(), r.offer())
	v2 := b.run("v2.0.0", r)
	v2.Start()
	b.restarts = nil
	b.clock.add(DefaultProbation + time.Second)
	v2.tick(context.Background())
	if len(b.restarts) != 1 || read(t, b.bin) != "v1 binary" {
		t.Fatalf("restarts %v, binary %q", b.restarts, read(t, b.bin))
	}
}

func TestAMachineOffAfterTheSwapKeepsItsProbation(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	b.u.Offer(context.Background(), r.offer())
	b.clock.add(time.Hour) // off for an hour after the swap
	v2 := b.run("v2.0.0", r)
	if err := v2.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	b.clock.add(DefaultProbation - time.Second)
	v2.tick(context.Background())
	if read(t, b.bin) != "v2 binary" {
		t.Fatal("rolled back before its probation ran out")
	}
}

func TestASecondOfferWhileOneIsUnderwayIsIgnored(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	second := false
	b.u.Drain = func() {
		// While the first drains: another offer, of a version not signed.
		o := r.offer()
		o.Version = "v3.0.0"
		b.u.Offer(context.Background(), o)
		second = true
	}
	b.u.Offer(context.Background(), r.offer())
	if !second || read(t, b.bin) != "v2 binary" || read(t, b.bin+".prev") != "v1 binary" {
		t.Fatalf("binary %q, prev %q", read(t, b.bin), read(t, b.bin+".prev"))
	}
	if s := LoadState(b.u.StatePath); s.State != StateProbation || s.Version != "v2.0.0" {
		t.Fatalf("state %+v", s)
	}
	if len(b.restarts) != 1 {
		t.Fatalf("restarts %v", b.restarts)
	}
}

func TestAFailedSwapTakesQueriesAgain(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	undrained := 0
	b.u.Undrain = func() { undrained++ }
	b.u.Drain = func() { os.Remove(b.bin) } // the installed binary vanished
	b.u.Offer(context.Background(), r.offer())
	if undrained != 1 || len(b.restarts) != 0 {
		t.Fatalf("undrained %d, restarts %v", undrained, b.restarts)
	}
	if s := LoadState(b.u.StatePath); s.State != StateFailed {
		t.Fatalf("state %+v", s)
	}
}

func TestReleasesThatDoNotVerifyAreRefused(t *testing.T) {
	cases := map[string]func(r *release, o *Offer){
		"a signature for another version": func(r *release, o *Offer) {
			// Release v2.0.0's files offered as v9.9.9.
			o.Version = "v9.9.9"
			for _, u := range []*string{&o.URL, &o.SumsURL, &o.SumsSigURL} {
				*u = strings.Replace(*u, "/v2.0.0/", "/v9.9.9/", 1)
				r.files[*u] = r.files[strings.Replace(*u, "/v9.9.9/", "/v2.0.0/", 1)]
			}
		},
		"a URL of another release": func(r *release, o *Offer) {
			o.URL = strings.Replace(o.URL, "/v2.0.0/", "/v1.9.0/", 1)
		},
		"signed by another key": func(r *release, o *Offer) {
			other := newRelease(t, r.version, []byte("v2 binary"))
			r.files[o.SumsSigURL] = other.files[o.SumsSigURL]
		},
		"binary changed after signing": func(r *release, o *Offer) {
			r.files[o.URL] = []byte("tampered")
		},
		"offered hash not the signed one": func(r *release, o *Offer) {
			sum := sha256.Sum256([]byte("tampered"))
			o.SHA256 = hex.EncodeToString(sum[:])
			r.files[o.URL] = []byte("tampered")
		},
		"SHA256SUMS changed after signing": func(r *release, o *Offer) {
			r.files[o.SumsURL] = append(r.files[o.SumsURL], []byte("x\n")...)
		},
		"not a release download": func(r *release, o *Offer) {
			o.URL = "https://elsewhere.test/askchief-bridge-linux-amd64"
		},
		"another platform's binary": func(r *release, o *Offer) {
			o.URL = prefix + "v2.0.0/askchief-bridge-windows-amd64.exe"
		},
		"a query on the URL": func(r *release, o *Offer) {
			o.URL += "?x=1"
		},
		"no signature": func(r *release, o *Offer) {
			delete(r.files, o.SumsSigURL)
		},
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRelease(t, "v2.0.0", []byte("v2 binary"))
			b := installed(t, r)
			b.u.Start()
			o := r.offer()
			spoil(r, &o)
			b.u.Offer(context.Background(), o)
			if read(t, b.bin) != "v1 binary" || len(b.restarts) != 0 || b.drained != 0 {
				t.Fatal("installed an unverified release")
			}
			if s := LoadState(b.u.StatePath); s.State != StateFailed || s.Error == "" {
				t.Fatalf("state %+v", s)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(b.bin), ".askchief-bridge-new-*")); len(left) > 0 {
				t.Fatalf("left an unverified binary staged: %v", left)
			}
		})
	}
}

func TestABuildWithoutAKeyOnlyReportsTheUpdate(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Key = nil
	b.u.Start()
	b.u.Offer(context.Background(), r.offer())
	f := b.u.Fetch.(*fakeFetch)
	if len(f.got) != 0 || read(t, b.bin) != "v1 binary" {
		t.Fatal("a build without a release key downloaded or installed")
	}
	if s := LoadState(b.u.StatePath); s.State != StateAvailable {
		t.Fatalf("state %+v", s)
	}
}

func TestDockerAndAWindowOnlyReportTheUpdate(t *testing.T) {
	for _, kind := range []string{RuntimeDocker, RuntimeForeground} {
		r := newRelease(t, "v2.0.0", []byte("v2 binary"))
		b := installed(t, r)
		b.u.Runtime = kind
		b.u.Start()
		b.u.Offer(context.Background(), r.offer())
		if read(t, b.bin) != "v1 binary" || len(b.restarts) != 0 {
			t.Fatalf("%s installed an update", kind)
		}
		if got := b.u.Report(); got["state"] != StateAvailable || got["version"] != "v2.0.0" {
			t.Fatalf("%s report %v", kind, got)
		}
	}
}

func TestAnOfferWaitsForItsWindow(t *testing.T) {
	r := newRelease(t, "v2.0.0", []byte("v2 binary"))
	b := installed(t, r)
	b.u.Start()
	o := r.offer()
	o.Window = &Window{Start: "22:00", End: "02:00"}
	b.u.Offer(context.Background(), o)
	if s := LoadState(b.u.StatePath); s.State != StateWaitingWindow {
		t.Fatalf("state %+v", s)
	}
	b.u.tick(context.Background())
	if read(t, b.bin) != "v1 binary" {
		t.Fatal("installed outside the window")
	}
	b.clock.add(11 * time.Hour) // 23:00
	b.u.tick(context.Background())
	if read(t, b.bin) != "v2 binary" {
		t.Fatal("not installed inside the window")
	}
}

func TestWindows(t *testing.T) {
	at := func(hhmm string) time.Time { return newClock(hhmm).t }
	cases := []struct {
		w    *Window
		at   string
		want bool
	}{
		{nil, "03:00", true},
		{&Window{"01:00", "05:00"}, "03:00", true},
		{&Window{"01:00", "05:00"}, "05:00", false},
		{&Window{"22:00", "02:00"}, "23:30", true},
		{&Window{"22:00", "02:00"}, "01:59", true},
		{&Window{"22:00", "02:00"}, "12:00", false},
		{&Window{"bad", "02:00"}, "12:00", true},
	}
	for _, c := range cases {
		if got := c.w.Contains(at(c.at)); got != c.want {
			t.Errorf("%v at %s = %v", c.w, c.at, got)
		}
	}
}

func TestTheRunningVersionIsNotOfferedAgain(t *testing.T) {
	r := newRelease(t, "v1.0.0", []byte("v1 binary"))
	b := installed(t, r)
	b.u.Start()
	b.u.Offer(context.Background(), r.offer())
	if len(b.u.Fetch.(*fakeFetch).got) != 0 {
		t.Fatal("downloaded the running version")
	}
}

func TestSumFor(t *testing.T) {
	sums := []byte(strings.Repeat("a", 64) + "  askchief-bridge-linux-amd64\n" + strings.Repeat("b", 64) + " *askchief-bridge-windows-amd64.exe\n")
	if got, _ := SumFor(sums, "askchief-bridge-windows-amd64.exe"); got != strings.Repeat("b", 64) {
		t.Fatalf("got %q", got)
	}
	if _, err := SumFor(sums, "askchief-bridge-darwin-arm64"); err == nil {
		t.Fatal("found a file SHA256SUMS does not list")
	}
}
