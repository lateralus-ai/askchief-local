// Package update keeps an installed bridge on the version Ask Chief chose for
// it, safely.
//
// The relay sends `bridge/desired_version` with the release's binary URL and
// SHA-256, and the URLs of its SHA256SUMS and that file's ed25519 signature.
// The bridge trusts none of it until:
//
//  1. the binary's URL is one of this project's GitHub release downloads (or
//     the prefix a test sets) and names this platform's binary;
//  2. SHA256SUMS's signature verifies with the release key built into this
//     program (no key built in: no automatic updates at all);
//  3. the signed SHA256SUMS lists that binary with the offered SHA-256, and
//     the downloaded bytes hash to it.
//
// Then, inside the maintenance window if one is set, it drains the queries in
// flight, keeps the running binary as `<binary>.prev`, puts the new one in
// its place and restarts (the service manager starts the new one). The new
// version is on probation: once it connects to the relay it is healthy; if it
// crashes three times or has not connected within ProbationFor, it puts the
// previous binary back and restarts again, reporting `rolled_back` (and never
// takes that version again unless offered a different one).
//
// Only a bridge installed as a service (Windows service, systemd) updates
// itself. In Docker or a window it only reports that an update is available.
package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// PublicKey is the built-in release key, or nil when this build has none.
func PublicKey() ed25519.PublicKey {
	return parseKey(releasePublicKey)
}

func parseKey(b64 string) ed25519.PublicKey {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(raw)
}

// releasePrefix is where release binaries may be downloaded from: this
// project's GitHub releases. (The end-to-end update test builds bridges with
// its local release server's, -X ...update.releasePrefix=..., as it sets
// releasePublicKey.)
var releasePrefix = "https://github.com/lateralus-ai/askchief-local/releases/download/"

// The ways a bridge runs; only the first two update themselves.
const (
	RuntimeWindowsService = "windows-service"
	RuntimeSystemd        = "systemd"
	RuntimeDocker         = "docker"
	RuntimeForeground     = "foreground"
)

// SelfUpdates reports whether a bridge running this way updates itself.
func SelfUpdates(runtimeKind string) bool {
	return runtimeKind == RuntimeWindowsService || runtimeKind == RuntimeSystemd
}

// AssetName is this platform's release binary's name.
func AssetName(goos, goarch string) string {
	name := "askchief-bridge-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// Update states, as the heartbeat reports them.
const (
	StateIdle          = "idle"
	StateAvailable     = "available"
	StateWaitingWindow = "waiting_window"
	StateDownloading   = "downloading"
	StateStaged        = "staged"
	StateProbation     = "probation"
	StateHealthy       = "healthy"
	StateFailed        = "failed"
	StateRolledBack    = "rolled_back"
)

// Offer is a `bridge/desired_version` notification's params.
type Offer struct {
	Version    string  `json:"version"`
	URL        string  `json:"url"`
	SHA256     string  `json:"sha256"`
	SumsURL    string  `json:"sums_url"`
	SumsSigURL string  `json:"sums_sig_url"`
	Window     *Window `json:"window"`
}

// Window is a maintenance window in the bridge's local time, "HH:MM" to
// "HH:MM" (an end before its start runs past midnight).
type Window struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

func minutes(hhmm string) (int, bool) {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// Contains reports whether t (in its own location) is inside the window. A
// window that cannot be read contains every time (never blocks an update).
func (w *Window) Contains(t time.Time) bool {
	if w == nil {
		return true
	}
	start, ok1 := minutes(w.Start)
	end, ok2 := minutes(w.End)
	if !ok1 || !ok2 || start == end {
		return true
	}
	now := t.Hour()*60 + t.Minute()
	if start < end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

// State is what the updater keeps between runs (update.json beside the
// configuration).
type State struct {
	State     string    `json:"state"`
	Version   string    `json:"version,omitempty"`
	Previous  string    `json:"previous,omitempty"`
	Error     string    `json:"error,omitempty"`
	At        time.Time `json:"at"`
	SwappedAt time.Time `json:"swapped_at,omitzero"`
	// The new version's first start: its probation runs from here (a
	// machine off after the swap does not use it up).
	StartedAt time.Time `json:"started_at,omitzero"`
	// Starts of the new version while on probation.
	Starts int `json:"starts,omitempty"`
	// Versions rolled back from: never taken again unless offered another.
	Refused []string `json:"refused,omitempty"`
}

// LoadState reads the state; a missing or unreadable file is idle.
func LoadState(p string) State {
	b, err := os.ReadFile(p)
	if err != nil {
		return State{State: StateIdle}
	}
	var s State
	if json.Unmarshal(b, &s) != nil || s.State == "" {
		return State{State: StateIdle}
	}
	return s
}

func saveState(p string, s State) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync() // a probation must survive a power cut
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Fetcher downloads a URL, at most max bytes.
type Fetcher interface {
	Fetch(ctx context.Context, url string, max int64) ([]byte, error)
}

// HTTPFetcher fetches over HTTPS (honouring HTTPS_PROXY), following redirects
// (GitHub sends release downloads to its object storage) only over https.
type HTTPFetcher struct{ Client *http.Client }

func (h HTTPFetcher) Fetch(ctx context.Context, u string, max int64) ([]byte, error) {
	c := h.Client
	if c == nil {
		c = &http.Client{
			Timeout:   10 * time.Minute,
			Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
			CheckRedirect: func(r *http.Request, via []*http.Request) error {
				if r.URL.Scheme != "https" {
					return errors.New("refusing a redirect away from https")
				}
				if len(via) > 5 {
					return errors.New("too many redirects")
				}
				return nil
			},
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("GET %s: larger than %d bytes", u, max)
	}
	return b, nil
}

// Limits on what is downloaded.
const (
	maxSums   = 64 << 10
	maxSig    = 4 << 10
	maxBinary = 256 << 20
)

// DefaultProbation is how long a new version has to connect to the relay and
// stay connected for DefaultStable.
const (
	DefaultProbation = 5 * time.Minute
	DefaultStable    = time.Minute
)

// Updater applies offers for one running bridge.
type Updater struct {
	Current    string // the running version
	Runtime    string // RuntimeWindowsService, ...
	BinaryPath string // the installed binary (the one the service starts)
	StatePath  string
	Key        ed25519.PublicKey // nil: never updates itself
	Fetch      Fetcher
	// Prefix the binary and SHA256SUMS URLs must start with (releasePrefix by default).
	Prefix string
	GOOS   string // runtime.GOOS by default
	GOARCH string // runtime.GOARCH by default
	Now    func() time.Time
	// Drain stops new tool calls and waits for those in flight; Undrain
	// takes them again (the update failed after draining).
	Drain   func()
	Undrain func()
	// Restart ends this run so the service manager starts the binary again.
	Restart func(reason string)
	Log     *slog.Logger
	// ProbationFor is how long a new version has to connect (DefaultProbation).
	ProbationFor time.Duration
	// StableFor is how long it must stay connected to be healthy (DefaultStable).
	StableFor time.Duration

	mu          sync.Mutex
	linkedSince time.Time
	state       State
	pending     *Offer
	busy        bool
}

func (u *Updater) defaults() {
	if u.Fetch == nil {
		u.Fetch = HTTPFetcher{}
	}
	if u.Prefix == "" {
		u.Prefix = releasePrefix
	}
	if u.GOOS == "" {
		u.GOOS = runtime.GOOS
	}
	if u.GOARCH == "" {
		u.GOARCH = runtime.GOARCH
	}
	if u.Now == nil {
		u.Now = time.Now
	}
	if u.Log == nil {
		u.Log = slog.Default()
	}
	if u.ProbationFor == 0 {
		u.ProbationFor = DefaultProbation
	}
	if u.StableFor == 0 {
		u.StableFor = DefaultStable
	}
	if u.Drain == nil {
		u.Drain = func() {}
	}
	if u.Undrain == nil {
		u.Undrain = func() {}
	}
	if u.Restart == nil {
		u.Restart = func(string) {}
	}
}

// ErrRollback means Start rolled back to the previous binary: the caller
// ends this run so the service manager starts it.
var ErrRollback = errors.New("this version failed its probation; the previous one is back in place")

// Start is called when the bridge starts, before anything else. On probation
// it counts the start; a third start, or one past the probation deadline,
// puts the previous binary back (ErrRollback). It loads the state the
// heartbeat reports.
func (u *Updater) Start() error {
	u.defaults()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.state = LoadState(u.StatePath)
	if u.state.State != StateProbation || u.state.Version != u.Current {
		if u.state.State == StateProbation {
			// Running another version than the one on probation (put back by
			// hand?): nothing to judge.
			u.state.State = StateIdle
		}
		return nil
	}
	u.state.Starts++
	if u.state.StartedAt.IsZero() {
		u.state.StartedAt = u.Now().UTC()
	}
	if u.state.Starts >= 3 {
		return u.rollbackLocked(fmt.Sprintf("%s stopped %d times after starting", u.Current, u.state.Starts-1))
	}
	return saveState(u.StatePath, u.state)
}

// Link is told whenever the bridge connects to the relay, sends a heartbeat
// (connected) or loses the connection. A version on probation is healthy
// once it has stayed connected for StableFor.
func (u *Updater) Link(connected bool) {
	u.defaults()
	u.mu.Lock()
	defer u.mu.Unlock()
	now := u.Now()
	if !connected {
		u.linkedSince = time.Time{}
		return
	}
	if u.linkedSince.IsZero() {
		u.linkedSince = now
	}
	if now.Sub(u.linkedSince) < u.StableFor {
		return
	}
	if u.state.State == StateProbation && u.state.Version == u.Current {
		u.state.State = StateHealthy
		u.state.At = u.Now().UTC()
		u.state.Error = ""
		if err := saveState(u.StatePath, u.state); err != nil {
			u.Log.Warn("saving the update state failed", "err", err)
		}
		u.Log.Info("updated version is healthy", "version", u.Current)
	}
}

// Report is the heartbeat's `update`.
func (u *Updater) Report() map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.state
	if s.State == "" {
		s.State = StateIdle
	}
	out := map[string]any{"state": s.State, "version": s.Version, "previous": s.Previous, "error": s.Error}
	if !s.At.IsZero() {
		out["at"] = s.At.UTC().Format(time.RFC3339)
	}
	return out
}

// Watch runs until ctx ends: it rolls back a probation that runs out, and
// applies an offer waiting for its window once the window opens.
func (u *Updater) Watch(ctx context.Context, every time.Duration) {
	u.defaults()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			u.tick(ctx)
		}
	}
}

func (u *Updater) tick(ctx context.Context) {
	u.mu.Lock()
	if u.state.State == StateProbation && u.state.Version == u.Current &&
		!u.state.StartedAt.IsZero() && u.Now().After(u.state.StartedAt.Add(u.ProbationFor)) {
		err := u.rollbackLocked(fmt.Sprintf("%s did not connect to Ask Chief within %s", u.Current, u.ProbationFor))
		u.mu.Unlock()
		if errors.Is(err, ErrRollback) {
			u.Restart("rolled back a failed update")
		}
		return
	}
	pending := u.pending
	u.mu.Unlock()
	if pending != nil && pending.Window.Contains(u.Now()) {
		u.Offer(ctx, *pending)
	}
}

// Offer handles a desired version: ignored when it is the running one or one
// rolled back from; recorded as available when this bridge does not update
// itself; kept for its window; else downloaded, verified, swapped in, and
// the bridge restarted.
func (u *Updater) Offer(ctx context.Context, o Offer) {
	u.defaults()
	u.mu.Lock()
	// One update at a time: an offer while one downloads, drains or swaps
	// is ignored (busy stays set until it failed or the bridge restarts).
	if o.Version == "" || o.Version == u.Current || u.busy || u.state.State == StateProbation {
		u.mu.Unlock()
		return
	}
	if slices.Contains(u.state.Refused, o.Version) {
		u.mu.Unlock()
		return
	}
	if !SelfUpdates(u.Runtime) {
		u.setLocked(StateAvailable, o.Version, "")
		u.mu.Unlock()
		return
	}
	if u.Key == nil {
		u.setLocked(StateAvailable, o.Version, "this build has no release key: update it by hand")
		u.mu.Unlock()
		return
	}
	if !o.Window.Contains(u.Now()) {
		copy := o
		u.pending = &copy
		u.setLocked(StateWaitingWindow, o.Version, "")
		u.mu.Unlock()
		return
	}
	u.pending = nil
	u.busy = true
	u.setLocked(StateDownloading, o.Version, "")
	u.mu.Unlock()

	staged, err := u.download(ctx, o)
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		u.busy = false
		u.setLocked(StateFailed, o.Version, err.Error())
		u.Log.Error("update failed before installing", "version", o.Version, "err", err)
		return
	}
	u.setLocked(StateStaged, o.Version, "")
	u.mu.Unlock()
	u.Drain()
	u.mu.Lock()
	if err := u.swapLocked(staged, o.Version); err != nil {
		os.Remove(staged) //nolint:errcheck
		u.busy = false
		u.setLocked(StateFailed, o.Version, err.Error())
		u.Log.Error("installing the update failed", "version", o.Version, "err", err)
		u.Undrain()
		return
	}
	u.Log.Info("update installed; restarting into it", "from", u.Current, "to", o.Version)
	u.Restart("updating to " + o.Version) // busy stays set: this run ends
}

func (u *Updater) setLocked(state, version, errText string) {
	u.state.State = state
	u.state.Version = version
	u.state.Error = errText
	u.state.At = u.Now().UTC()
	if err := saveState(u.StatePath, u.state); err != nil {
		u.Log.Warn("saving the update state failed", "err", err)
	}
}

// download fetches and verifies the offered binary, writing it beside the
// installed one (<binary>.new). It returns that path.
func (u *Updater) download(ctx context.Context, o Offer) (string, error) {
	want := AssetName(u.GOOS, u.GOARCH)
	if !validVersion(o.Version) {
		return "", fmt.Errorf("refusing version %q", o.Version)
	}
	if err := u.checkURL(o.URL, o.Version, want); err != nil {
		return "", err
	}
	if err := u.checkURL(o.SumsURL, o.Version, "SHA256SUMS"); err != nil {
		return "", err
	}
	if err := u.checkURL(o.SumsSigURL, o.Version, "SHA256SUMS.sig"); err != nil {
		return "", err
	}
	sums, err := u.Fetch.Fetch(ctx, o.SumsURL, maxSums)
	if err != nil {
		return "", err
	}
	sig, err := u.Fetch.Fetch(ctx, o.SumsSigURL, maxSig)
	if err != nil {
		return "", err
	}
	if err := VerifySums(u.Key, o.Version, sums, sig); err != nil {
		return "", err
	}
	listed, err := SumFor(sums, want)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(listed, o.SHA256) {
		return "", fmt.Errorf("the offered SHA-256 of %s is not the signed one", want)
	}
	bin, err := u.Fetch.Fetch(ctx, o.URL, maxBinary)
	if err != nil {
		return "", err
	}
	got := sha256.Sum256(bin)
	if hex.EncodeToString(got[:]) != strings.ToLower(listed) {
		return "", fmt.Errorf("the downloaded %s does not match its signed SHA-256", want)
	}
	// A file of its own (never a path another offer could write).
	f, err := os.CreateTemp(filepath.Dir(u.BinaryPath), ".askchief-bridge-new-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(bin)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o755)
	}
	if err != nil {
		os.Remove(f.Name()) //nolint:errcheck
		return "", err
	}
	return f.Name(), nil
}

func (u *Updater) checkURL(raw, version, wantName string) error {
	if !strings.HasPrefix(raw, u.Prefix) {
		return fmt.Errorf("refusing %q: not a release download of this project", raw)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Contains(parsed.Path, "..") {
		return fmt.Errorf("refusing %q", raw)
	}
	if path.Base(parsed.Path) != wantName || path.Base(path.Dir(parsed.Path)) != version {
		return fmt.Errorf("refusing %q: expected %s of %s", raw, wantName, version)
	}
	return nil
}

var versionPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

func validVersion(v string) bool { return len(v) <= 50 && versionPattern.MatchString(v) }

// SignedMessage is what a release's SHA256SUMS.sig signs: its tag and its
// SHA256SUMS, so a signature vouches for which version those binaries are.
func SignedMessage(version string, sums []byte) []byte {
	return append([]byte("askchief-bridge release "+version+"\n"), sums...)
}

// VerifySums checks a release's SHA256SUMS and its version against its
// signature (base64 of the 64-byte ed25519 signature over SignedMessage,
// surrounding space ignored).
func VerifySums(key ed25519.PublicKey, version string, sums, sig []byte) error {
	if len(key) != ed25519.PublicKeySize {
		return errors.New("no release key")
	}
	raw, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return errors.New("SHA256SUMS.sig is not a signature")
	}
	if !ed25519.Verify(key, SignedMessage(version, sums), raw) {
		return fmt.Errorf("SHA256SUMS is not signed by the release key as %s", version)
	}
	return nil
}

// SumFor is the SHA-256 SHA256SUMS lists for name.
func SumFor(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			if _, err := hex.DecodeString(f[0]); err == nil {
				return strings.ToLower(f[0]), nil
			}
		}
	}
	return "", fmt.Errorf("SHA256SUMS does not list %s", name)
}

// swapLocked puts the staged binary in place, keeping the running one as
// <binary>.prev, and starts the probation.
func (u *Updater) swapLocked(staged, version string) error {
	prev := u.BinaryPath + ".prev"
	os.Remove(prev) //nolint:errcheck
	if u.GOOS != "windows" {
		// A second name for the running binary, then one atomic rename: the
		// installed path always holds a whole binary.
		if err := os.Link(u.BinaryPath, prev); err != nil {
			return fmt.Errorf("keeping the current version: %w", err)
		}
		if err := os.Rename(staged, u.BinaryPath); err != nil {
			return fmt.Errorf("installing the new version: %w", err)
		}
	} else {
		// Windows renames a running program but never replaces it.
		if err := os.Rename(u.BinaryPath, prev); err != nil {
			return fmt.Errorf("keeping the current version: %w", err)
		}
		if err := os.Rename(staged, u.BinaryPath); err != nil {
			os.Rename(prev, u.BinaryPath) //nolint:errcheck // put it back
			return fmt.Errorf("installing the new version: %w", err)
		}
	}
	u.state = State{
		State:     StateProbation,
		Version:   version,
		Previous:  u.Current,
		At:        u.Now().UTC(),
		SwappedAt: u.Now().UTC(),
		Refused:   u.state.Refused,
	}
	return saveState(u.StatePath, u.state)
}

// rollbackLocked puts <binary>.prev back in place.
func (u *Updater) rollbackLocked(why string) error {
	prev := u.BinaryPath + ".prev"
	if _, err := os.Stat(prev); err != nil {
		u.state.State = StateFailed
		u.state.Error = why + "; no previous version kept to go back to"
		u.state.At = u.Now().UTC()
		saveState(u.StatePath, u.state) //nolint:errcheck
		return nil
	}
	failed := u.BinaryPath + ".failed"
	os.Remove(failed) //nolint:errcheck
	if err := os.Rename(u.BinaryPath, failed); err != nil {
		return fmt.Errorf("moving the failed version aside: %w", err)
	}
	if err := os.Rename(prev, u.BinaryPath); err != nil {
		os.Rename(failed, u.BinaryPath) //nolint:errcheck
		return fmt.Errorf("putting the previous version back: %w", err)
	}
	bad := u.state.Version
	u.state = State{
		State:    StateRolledBack,
		Version:  bad,
		Previous: u.state.Previous,
		Error:    why,
		At:       u.Now().UTC(),
		Refused:  appendUnique(u.state.Refused, bad),
	}
	if err := saveState(u.StatePath, u.state); err != nil {
		return err
	}
	u.Log.Error("update rolled back", "version", bad, "why", why)
	return ErrRollback
}

func appendUnique(list []string, v string) []string {
	if v == "" || slices.Contains(list, v) {
		return list
	}
	list = append(list, v)
	if len(list) > 10 {
		list = list[len(list)-10:]
	}
	return list
}

// StatePathFor is the update state's file, beside the configuration.
func StatePathFor(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "update.json")
}

// Describe says in a few words what the update state means, for the setup's
// Home screen ("" when there is nothing to say).
func Describe(s State) string {
	switch s.State {
	case StateAvailable:
		if s.Error != "" {
			return s.Version + " available: " + s.Error
		}
		return s.Version + " available: update this bridge by hand"
	case StateWaitingWindow:
		return "updating to " + s.Version + " in the maintenance window"
	case StateDownloading, StateStaged:
		return "updating to " + s.Version
	case StateProbation:
		return s.Version + " installed, checking that it connects"
	case StateFailed:
		return "updating to " + s.Version + " failed: " + s.Error
	case StateRolledBack:
		return s.Version + " was rolled back: " + s.Error
	}
	return ""
}
