// Command runner drives the chaos and soak harness (test/chaos/README.md):
// it breaks the network between the bridge and the relay or SQL Server,
// restarts them, rotates the bridge's token and the login's password, loads
// it with concurrent and oversized queries, and checks after each that the
// bridge answers correctly again on its own, without anyone touching it.
// In soak mode it repeats random scenarios for a long time and checks the
// bridge's goroutines and memory don't grow.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	_ "github.com/microsoft/go-mssqldb"
)

var (
	toxi    = "http://toxiproxy:8474"
	control = "http://fakerelay:9090"
	debug   = "http://toxiproxy:6060"
	saDSN   = "sqlserver://sa:Chaos-Sa-Pass-1!Aa@mssql:1433?database=chaosdb&encrypt=true&TrustServerCertificate=true"
	project = "askchief-chaos"
	client  = &http.Client{Timeout: 90 * time.Second}
	docker  = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
	}}, Timeout: 5 * time.Minute}
)

// Bounds: how long the bridge may take to come back after each disruption.
const (
	recoverRelay = 90 * time.Second  // its reconnect backoff after a session reaches ~64 s at worst
	recoverSQL   = 120 * time.Second // SQL Server restarting takes most of this
	wantRows     = 200000
)

func main() {
	soak := flag.Duration("soak", 0, "repeat random scenarios for this long (0: each scenario once)")
	report := flag.String("report", "/out/report.json", "where to write the results")
	flag.Parse()

	r := &run{started: time.Now()}
	must(r.setup())
	scenarios := []scenario{
		{"baseline", r.baseline},
		{"latency and jitter on the relay link", r.relayLatency},
		{"packet loss on the relay link", r.relayLoss},
		{"connection resets on the relay link", r.relayResets},
		{"relay link down for 30 s", r.relayDown},
		{"relay restart", r.relayRestart},
		{"relay drops the tunnel", r.relayDrop},
		{"SQL Server link down for 30 s", r.sqlDown},
		{"SQL Server latency", r.sqlLatency},
		{"SQL Server restart", r.sqlRestart},
		{"token rotation under load", r.rotateUnderLoad},
		{"50 concurrent queries", r.concurrent},
		{"oversized result is capped", r.rowCap},
		{"answers never cross (ids and values)", r.noCrossedAnswers},
		{"password rotation interrupted", r.passwordInterrupted},
		{"bridge restart", r.bridgeRestart},
	}
	if *soak == 0 {
		for _, s := range scenarios {
			r.do(s)
		}
	} else {
		r.do(scenarios[0])
		deadline := time.Now().Add(*soak)
		for time.Now().Before(deadline) {
			r.do(scenarios[1+rand.IntN(len(scenarios)-1)])
			r.sample()
			// Quiet time between disruptions, with steady traffic.
			quiet := time.Now().Add(2 * time.Minute)
			for time.Now().Before(quiet) {
				_ = r.countOK(30 * time.Second)
				time.Sleep(5 * time.Second)
			}
		}
	}
	r.sample()
	r.finish(*report)
}

type scenario struct {
	name string
	fn   func() error
}

type result struct {
	Name     string        `json:"name"`
	OK       bool          `json:"ok"`
	Error    string        `json:"error,omitempty"`
	Took     time.Duration `json:"took_ns"`
	Recovery time.Duration `json:"recovery_ns,omitempty"`
}

type sample struct {
	At         time.Time `json:"at"`
	Goroutines int       `json:"goroutines"`
	HeapAlloc  uint64    `json:"heap_alloc"`
	Sys        uint64    `json:"sys"`
	Connects   int64     `json:"relay_connects"`
}

type run struct {
	started  time.Time
	mu       sync.Mutex
	results  []result
	samples  []sample
	recovery time.Duration
}

func (r *run) do(s scenario) {
	r.recovery = 0
	start := time.Now()
	err := s.fn()
	if err == nil {
		// Every scenario ends with the bridge answering correctly again.
		err = r.countOK(recoverSQL)
	}
	res := result{Name: s.name, OK: err == nil, Took: time.Since(start), Recovery: r.recovery}
	if err != nil {
		res.Error = err.Error()
	}
	_ = r.clearToxics()
	r.mu.Lock()
	r.results = append(r.results, res)
	r.mu.Unlock()
	fmt.Printf("%-40s %-5v %6.1fs  %s\n", s.name, res.OK, res.Took.Seconds(), res.Error)
}

func (r *run) finish(path string) {
	ok := true
	for _, res := range r.results {
		ok = ok && res.OK
	}
	growth := ""
	if len(r.samples) >= 2 {
		first, last := r.samples[0], r.samples[len(r.samples)-1]
		// Goroutines may vary by the calls in flight; a leak grows without bound.
		if last.Goroutines > first.Goroutines+40 {
			ok = false
			growth = fmt.Sprintf("goroutines grew %d -> %d", first.Goroutines, last.Goroutines)
		}
		if last.HeapAlloc > first.HeapAlloc*3+64<<20 {
			ok = false
			growth += fmt.Sprintf(" heap grew %d -> %d", first.HeapAlloc, last.HeapAlloc)
		}
	}
	out, _ := json.MarshalIndent(map[string]any{
		"ok": ok, "duration_s": time.Since(r.started).Seconds(), "results": r.results,
		"samples": r.samples, "growth": strings.TrimSpace(growth),
	}, "", "  ")
	_ = os.WriteFile(path, out, 0o644)
	fmt.Printf("\n%s\n", strings.TrimSpace(growth))
	if !ok {
		fmt.Println("CHAOS: FAILED")
		os.Exit(1)
	}
	fmt.Println("CHAOS: OK")
}

// ---- the harness's plumbing ----

func (r *run) setup() error {
	for _, p := range []map[string]any{
		{"name": "relay", "listen": "0.0.0.0:18080", "upstream": "fakerelay:8080", "enabled": true},
		{"name": "sql", "listen": "0.0.0.0:11433", "upstream": "mssql:1433", "enabled": true},
	} {
		if err := post(toxi+"/proxies", p, nil); err != nil && !strings.Contains(err.Error(), "409") {
			return err
		}
	}
	// The bridge starts once the proxies exist (the runner starts it).
	if err := containerAction("bridge", "start"); err != nil {
		return err
	}
	return r.waitConnected(3 * time.Minute)
}

func (r *run) waitConnected(within time.Duration) error {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		var st struct{ Connected bool }
		if get(control+"/control/status", &st) == nil && st.Connected {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("the bridge did not connect to the relay")
}

// call sends one tools/call through the relay and returns the tool's result.
func call(tool string, args map[string]any) (map[string]any, error) {
	var resp struct {
		Result map[string]any `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	err := post(control+"/control/call", map[string]any{"params": map[string]any{"name": tool, "arguments": args}}, &resp)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, errors.New(resp.Error.Message)
	}
	if isErr, _ := resp.Result["isError"].(bool); isErr {
		return nil, fmt.Errorf("tool error: %v", resp.Result["content"])
	}
	return resp.Result, nil
}

func query(sqlText string) (rows [][]any, truncated bool, err error) {
	res, err := call("query", map[string]any{"connection": "erp", "sql": sqlText})
	if err != nil {
		return nil, false, err
	}
	b, _ := json.Marshal(res["structuredContent"])
	var out struct {
		Rows      [][]any `json:"rows"`
		Truncated bool    `json:"truncated"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, false, err
	}
	return out.Rows, out.Truncated, nil
}

// countOK waits until a count over the work orders answers with the right
// number, and records how long that took.
func (r *run) countOK(within time.Duration) error {
	start := time.Now()
	deadline := start.Add(within)
	var last error
	for time.Now().Before(deadline) {
		rows, _, err := query("SELECT COUNT(*) AS n FROM dbo.work_orders")
		if err == nil {
			if len(rows) == 1 && len(rows[0]) == 1 && fmt.Sprint(rows[0][0]) == fmt.Sprint(wantRows) {
				if d := time.Since(start); d > r.recovery {
					r.recovery = d
				}
				return nil
			}
			return fmt.Errorf("wrong answer: %v", rows)
		}
		last = err
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("no correct answer within %s: %v", within, last)
}

func toxic(proxy string, t map[string]any) error {
	return post(toxi+"/proxies/"+proxy+"/toxics", t, nil)
}

func (r *run) clearToxics() error {
	for _, p := range []string{"relay", "sql"} {
		var ts []struct{ Name string }
		_ = get(toxi+"/proxies/"+p+"/toxics", &ts)
		for _, t := range ts {
			req, _ := http.NewRequest(http.MethodDelete, toxi+"/proxies/"+p+"/toxics/"+t.Name, nil)
			if resp, err := client.Do(req); err == nil {
				resp.Body.Close()
			}
		}
		_ = post(toxi+"/proxies/"+p, map[string]any{"enabled": true}, nil)
	}
	return nil
}

func setEnabled(proxy string, on bool) error {
	return post(toxi+"/proxies/"+proxy, map[string]any{"enabled": on}, nil)
}

func (r *run) sample() {
	var vars struct {
		Goroutines int `json:"goroutines"`
		Memstats   struct {
			HeapAlloc uint64
			Sys       uint64
		} `json:"memstats"`
	}
	var st struct{ Connects int64 }
	_ = get(control+"/control/status", &st)
	if get(debug+"/debug/vars", &vars) == nil {
		r.samples = append(r.samples, sample{At: time.Now(), Goroutines: vars.Goroutines, HeapAlloc: vars.Memstats.HeapAlloc, Sys: vars.Memstats.Sys, Connects: st.Connects})
	}
}

// ---- scenarios ----

func (r *run) baseline() error {
	r.sample()
	if _, err := call("list_tables", map[string]any{"connection": "erp"}); err != nil {
		return err
	}
	return r.countOK(30 * time.Second)
}

func (r *run) relayLatency() error {
	if err := toxic("relay", map[string]any{"type": "latency", "attributes": map[string]any{"latency": 800, "jitter": 600}}); err != nil {
		return err
	}
	for i := 0; i < 5; i++ {
		if err := r.countOK(60 * time.Second); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) relayLoss() error {
	// Toxiproxy has no packet loss as such: on TCP a lost segment shows as
	// data arriving late and in pieces, so both directions are cut into small
	// slices (each up to 20 ms late) and capped at 64 KB/s, and a capped
	// 5,000-row answer (about 1 MB) must still come through whole.
	for _, stream := range []string{"upstream", "downstream"} {
		if err := toxic("relay", map[string]any{"name": "slice-" + stream, "stream": stream, "type": "slicer",
			"attributes": map[string]any{"average_size": 512, "size_variation": 448, "delay": 20000}}); err != nil {
			return err
		}
		if err := toxic("relay", map[string]any{"name": "bw-" + stream, "stream": stream, "type": "bandwidth",
			"attributes": map[string]any{"rate": 64}}); err != nil {
			return err
		}
	}
	rows, truncated, err := query("SELECT a.ID, a.NOTES FROM dbo.work_orders a")
	if err != nil {
		return err
	}
	if !truncated || len(rows) != 5000 {
		return fmt.Errorf("through a lossy link: %d rows, truncated %v", len(rows), truncated)
	}
	return r.countOK(120 * time.Second)
}

func (r *run) relayResets() error {
	if err := toxic("relay", map[string]any{"type": "reset_peer", "attributes": map[string]any{"timeout": 2000}}); err != nil {
		return err
	}
	time.Sleep(20 * time.Second)
	_ = r.clearToxics()
	return r.countOK(recoverRelay)
}

func (r *run) relayDown() error {
	if err := setEnabled("relay", false); err != nil {
		return err
	}
	time.Sleep(30 * time.Second)
	if err := setEnabled("relay", true); err != nil {
		return err
	}
	return r.countOK(recoverRelay)
}

func (r *run) relayRestart() error {
	if err := containerAction("fakerelay", "restart"); err != nil {
		return err
	}
	return r.countOK(recoverRelay)
}

func (r *run) relayDrop() error {
	if err := post(control+"/control/drop", map[string]any{}, nil); err != nil {
		return err
	}
	return r.countOK(recoverRelay)
}

func (r *run) sqlDown() error {
	if err := setEnabled("sql", false); err != nil {
		return err
	}
	// While SQL Server is unreachable, queries fail cleanly (an error, not a
	// hang or a dropped tunnel).
	start := time.Now()
	if _, _, err := query("SELECT 1"); err == nil {
		return errors.New("a query succeeded with SQL Server unreachable")
	}
	if time.Since(start) > 70*time.Second {
		return fmt.Errorf("a query with SQL Server unreachable took %s to fail", time.Since(start))
	}
	time.Sleep(30 * time.Second)
	if err := setEnabled("sql", true); err != nil {
		return err
	}
	return r.countOK(recoverSQL)
}

func (r *run) sqlLatency() error {
	if err := toxic("sql", map[string]any{"type": "latency", "attributes": map[string]any{"latency": 500, "jitter": 400}}); err != nil {
		return err
	}
	return r.countOK(120 * time.Second)
}

func (r *run) sqlRestart() error {
	if err := containerAction("mssql", "restart"); err != nil {
		return err
	}
	return r.countOK(recoverSQL + 60*time.Second)
}

func (r *run) rotateUnderLoad() error {
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.countOK(120 * time.Second); err != nil {
				errs <- err
			}
		}()
	}
	if err := post(control+"/control/rotate", map[string]any{}, nil); err != nil {
		return err
	}
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		return err
	}
	// The bridge uses the new token from its next connection; the relay then
	// accepts only that one.
	if err := post(control+"/control/drop", map[string]any{}, nil); err != nil {
		return err
	}
	if err := r.countOK(recoverRelay); err != nil {
		return err
	}
	var st struct {
		RotationPending bool `json:"rotation_pending"`
	}
	if err := get(control+"/control/status", &st); err != nil {
		return err
	}
	if st.RotationPending {
		return errors.New("the bridge reconnected without the rotated token")
	}
	return nil
}

func (r *run) concurrent() error {
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rows, _, err := query(fmt.Sprintf("SELECT COUNT(*) AS n, %d AS i FROM dbo.work_orders WHERE VESSEL = %d", i, 1+i%50))
			if err != nil {
				errs <- err
				return
			}
			if len(rows) != 1 || fmt.Sprint(rows[0][1]) != fmt.Sprint(i) || fmt.Sprint(rows[0][0]) != "4000" {
				errs <- fmt.Errorf("query %d answered %v", i, rows)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	return <-errs
}

func (r *run) rowCap() error {
	rows, truncated, err := query("SELECT a.ID, b.ID FROM dbo.work_orders a CROSS JOIN dbo.vessels b")
	if err != nil {
		return err
	}
	if !truncated || len(rows) > 5000 {
		return fmt.Errorf("oversized result: %d rows, truncated %v", len(rows), truncated)
	}
	return nil
}

func (r *run) noCrossedAnswers() error {
	// Distinct values through flaky links: each answer must be its own.
	if err := toxic("relay", map[string]any{"type": "latency", "attributes": map[string]any{"latency": 300, "jitter": 300}}); err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rows, _, err := query(fmt.Sprintf("SELECT %d AS i, NAME FROM dbo.vessels WHERE ID = %d", i, 1+i))
			if err != nil {
				return // a dropped call may fail; it must not answer wrongly
			}
			if len(rows) != 1 || fmt.Sprint(rows[0][0]) != fmt.Sprint(i) || fmt.Sprint(rows[0][1]) != fmt.Sprintf("Vessel %d", 1+i) {
				errs <- fmt.Errorf("call %d answered %v", i, rows)
			}
		}(i)
		if i == 20 {
			_ = post(control+"/control/drop", map[string]any{}, nil)
		}
	}
	wg.Wait()
	close(errs)
	return <-errs
}

// passwordInterrupted: the login's password was changed on the server but the
// bridge stopped before saving it (the new one is still "next" in its
// config). On start it must finish the rotation and work.
func (r *run) passwordInterrupted() error {
	if err := containerAction("bridge", "stop"); err != nil {
		return err
	}
	cfgText, err := volumeRead("/config/config.json")
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(cfgText), &cfg); err != nil {
		return fmt.Errorf("config: %v", err)
	}
	conns := cfg["connections"].([]any)
	c := conns[0].(map[string]any)
	next := fmt.Sprintf("Chaos-Next-%d!Aa", rand.IntN(1e9))
	c["password_next"] = next
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := volumeWrite("/config/config.json", string(b)); err != nil {
		return err
	}
	db, err := sql.Open("sqlserver", saDSN)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec("ALTER LOGIN askchief_chaos WITH PASSWORD = '" + next + "'"); err != nil {
		return err
	}
	if err := containerAction("bridge", "start"); err != nil {
		return err
	}
	if err := r.countOK(recoverRelay); err != nil {
		return err
	}
	after, err := volumeRead("/config/config.json")
	if err != nil {
		return err
	}
	if strings.Contains(after, "password_next") {
		return errors.New("the interrupted rotation was not finished")
	}
	if !strings.Contains(after, next) {
		return errors.New("the bridge did not keep the new password")
	}
	return nil
}

func (r *run) bridgeRestart() error {
	if err := containerAction("bridge", "restart"); err != nil {
		return err
	}
	return r.countOK(recoverRelay)
}

// ---- HTTP and Docker helpers ----

func post(url string, body any, out any) error {
	b, _ := json.Marshal(body)
	resp, err := client.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %d %s", url, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func get(url string, out any) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %d", url, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func dockerDo(method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, "http://docker"+path, rd)
	req.Header.Set("Content-Type", "application/json")
	resp, err := docker.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 && resp.StatusCode != 304 {
		return nil, fmt.Errorf("docker %s %s: %d %s", method, path, resp.StatusCode, data)
	}
	return data, nil
}

func containerAction(service, action string) error {
	_, err := dockerDo(http.MethodPost, fmt.Sprintf("/containers/%s-%s-1/%s", project, service, action), nil)
	return err
}

// volumeRead and volumeWrite reach the bridge's config volume through a
// throwaway busybox container (the bridge's image has no shell).
func volumeRead(path string) (string, error) {
	return helper([]string{"cat", path}, "")
}

func volumeWrite(path, content string) error {
	enc := strings.ReplaceAll(content, "'", `'\''`)
	_, err := helper([]string{"sh", "-c", "printf '%s' '" + enc + "' > " + path + " && chown 65532:65532 " + path + " && chmod 600 " + path}, "")
	return err
}

func helper(cmd []string, _ string) (string, error) {
	data, err := dockerDo(http.MethodPost, "/containers/create", map[string]any{
		"Image": "busybox:1.36", "Cmd": cmd,
		"HostConfig": map[string]any{"Binds": []string{project + "_bridge-config:/config"}},
	})
	if err != nil {
		return "", err
	}
	var c struct{ Id string }
	_ = json.Unmarshal(data, &c)
	defer dockerDo(http.MethodDelete, "/containers/"+c.Id+"?force=1", nil)
	if _, err := dockerDo(http.MethodPost, "/containers/"+c.Id+"/start", nil); err != nil {
		return "", err
	}
	if _, err := dockerDo(http.MethodPost, "/containers/"+c.Id+"/wait", nil); err != nil {
		return "", err
	}
	logs, err := dockerDo(http.MethodGet, "/containers/"+c.Id+"/logs?stdout=1", nil)
	if err != nil {
		return "", err
	}
	return demux(logs), nil
}

// demux strips Docker's 8-byte stream headers from a non-TTY log.
func demux(b []byte) string {
	var out bytes.Buffer
	for len(b) >= 8 {
		n := int(b[4])<<24 | int(b[5])<<16 | int(b[6])<<8 | int(b[7])
		b = b[8:]
		if n > len(b) {
			n = len(b)
		}
		out.Write(b[:n])
		b = b[n:]
	}
	return out.String()
}

func must(err error) {
	if err != nil {
		fmt.Println("setup:", err)
		os.Exit(2)
	}
}
