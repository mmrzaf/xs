// Package probe tests outbounds with temporary Xray instances.
package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"xs/internal/jsonx"
	"xs/internal/outbound"
)

// startupTimeout is how long a probe waits for its xray instance to listen.
const startupTimeout = 5 * time.Second

// The stability test splits each transfer into a burst window at the start and
// a sustained window after the first sustainedFrom bytes. Comparing the two
// keeps a drop after an initially fast start visible instead of averaging it
// away.
const (
	burstWindow    = 256 << 10
	sustainedFrom  = 1 << 20
	minSustained   = 512 << 10
	throttleRatio  = 0.5
	throttleFloor  = 8 << 20 // below this sustained rate, compare with the burst
	jitterInterval = 200 * time.Millisecond

	// MaxDownloadChunk is the largest download request the probe issues. The
	// default Cloudflare endpoint refuses a bytes parameter above this.
	MaxDownloadChunk = 8 << 20
)

// State is the verdict for one outbound.
type State string

const (
	StateStable      State = "stable"
	StateThrottled   State = "throttled"
	StateLossy       State = "lossy"
	StateBroken      State = "broken"
	StateUnreachable State = "unreachable"
)

// Result is the outcome of testing one outbound.
type Result struct {
	Name     string
	OK       bool
	Latency  time.Duration // best time to fetch the probe URL through the outbound
	Attempts int           // latency requests made
	Failures int           // latency requests that failed
	Down     *Transfer     // download test, nil when stability is off or skipped
	Up       *Transfer     // upload test, nil when stability is off or skipped
	Jitter   *Jitter       // latency samples after the transfers, nil when skipped
	Err      string
}

// State returns the verdict for the result.
func (r Result) State() State {
	switch {
	case !r.OK:
		return StateUnreachable
	case r.broken():
		return StateBroken
	case r.Throttled():
		return StateThrottled
	case r.lossy():
		return StateLossy
	default:
		return StateStable
	}
}

// Transfer is the throughput of one bulk transfer through an outbound.
type Transfer struct {
	Bytes     int64   // bytes that went through
	Burst     float64 // download rate over the first burstWindow bytes
	Sustained float64 // rate over the sustained window; uploads report the average
	Elapsed   time.Duration
	Err       string // empty when the transfer completed

	start time.Time
	marks []mark
}

type mark struct {
	bytes int64
	at    time.Duration
}

// Jitter is a series of small requests after the bulk transfers. It shows
// whether an outbound that transfers fine still answers reliably.
type Jitter struct {
	Samples  int
	Failures int
	Min      time.Duration
	Max      time.Duration
}

// Stability configures the bulk transfers and the jitter series. An empty
// DownURL or UpURL skips that direction.
type Stability struct {
	DownURL   string
	UpURL     string
	JitterURL string // defaults to the probe URL when empty
	Bytes     int64
	Timeout   time.Duration // per direction
	Samples   int
}

// Prober tests outbounds by running a temporary xray instance per outbound
// with a local SOCKS inbound and fetching a URL through it. The running
// service is never touched.
type Prober struct {
	Bin       string
	URL       string
	Timeout   time.Duration
	Attempts  int          // latency attempts, at least one
	Stability *Stability   // nil disables the stability test
	OnResult  func(Result) // called as each outbound finishes, may be nil
}

// ProbeAll probes the profiles concurrently. Results keep the order of names.
func (p Prober) ProbeAll(ctx context.Context, names []string, profiles []outbound.Profile, parallel int) []Result {
	if parallel < 1 {
		parallel = 1
	}
	results := make([]Result, len(names))
	slots := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	var mu sync.Mutex
	finish := func(i int, r Result) {
		results[i] = r
		if p.OnResult != nil {
			mu.Lock()
			p.OnResult(r)
			mu.Unlock()
		}
	}
	for i := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				finish(i, Result{Name: names[i], Err: "cancelled"})
				return
			}
			finish(i, p.probe(ctx, names[i], profiles[i]))
		}()
	}
	wg.Wait()
	return results
}

// probe tests one profile.
func (p Prober) probe(ctx context.Context, name string, profile outbound.Profile) Result {
	res := Result{Name: name}
	if profile.Primary() == nil {
		res.Err = "profile has no outbounds"
		return res
	}
	fail := func(format string, args ...any) Result {
		res.Err = fmt.Sprintf(format, args...)
		return res
	}

	port, err := freePort()
	if err != nil {
		return fail("no free local port: %v", err)
	}
	dir, err := os.MkdirTemp("", "xs-probe-*")
	if err != nil {
		return fail("%v", err)
	}
	defer os.RemoveAll(dir)
	data, err := jsonx.Encode(probeConfig(port, profile))
	if err != nil {
		return fail("%v", err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		return fail("%v", err)
	}

	attempts := p.Attempts
	if attempts < 1 {
		attempts = 1
	}
	budget := startupTimeout + time.Duration(attempts)*p.Timeout
	if s := p.Stability; s != nil {
		budget += 2*s.Timeout + time.Duration(s.Samples)*(p.Timeout+jitterInterval)
	}
	pctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	var output bytes.Buffer
	cmd := exec.CommandContext(pctx, p.Bin, "run", "-c", cfgPath)
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return fail("cannot start xray: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	// Deferred calls run last-in first: stop the process, then wait for it.
	defer func() {
		cancel()
		<-exited
	}()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if err := waitListening(pctx, addr, exited); err != nil {
		select {
		case <-exited:
			// The process is gone, so its output is complete.
			if msg := lastLine(output.String()); msg != "" {
				return fail("xray exited: %s", msg)
			}
		default:
		}
		return fail("%v", err)
	}

	tr := &http.Transport{
		Proxy:             http.ProxyURL(&url.URL{Scheme: "socks5", Host: addr}),
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   p.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var lastErr string
	for i := 0; i < attempts; i++ {
		res.Attempts++
		latency, err := fetch(pctx, client, p.URL)
		if err != nil {
			res.Failures++
			lastErr = requestError(err)
			if i+1 < attempts && !sleep(pctx, 100*time.Millisecond) {
				break
			}
			continue
		}
		if res.Latency == 0 || latency < res.Latency {
			res.Latency = latency
		}
	}
	if res.Attempts == res.Failures {
		return fail("%s", lastErr)
	}
	res.OK = true
	if p.Stability != nil {
		testStability(pctx, tr, client, p.URL, &res, p.Stability)
	}
	return res
}

// fetch makes one small request through the probe instance.
func fetch(ctx context.Context, client *http.Client, url string) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return time.Since(start), nil
}

// testStability runs the bulk transfers and the jitter series through the
// probe instance that is already listening.
func testStability(ctx context.Context, tr *http.Transport, small *http.Client, probeURL string, res *Result, s *Stability) {
	// Bulk transfers keep the connection alive so chunks do not pay a new
	// handshake; the latency and jitter requests stay cold on purpose.
	bulkTr := tr.Clone()
	bulkTr.DisableKeepAlives = false
	defer bulkTr.CloseIdleConnections()
	bulk := &http.Client{
		Transport: bulkTr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if s.DownURL != "" {
		dctx, cancel := context.WithTimeout(ctx, s.Timeout)
		res.Down = measureDownload(dctx, bulk, s.DownURL, s.Bytes)
		cancel()
	}
	if s.UpURL != "" {
		uctx, cancel := context.WithTimeout(ctx, s.Timeout)
		res.Up = measureUpload(uctx, bulk, s.UpURL, s.Bytes)
		cancel()
	}
	jitterURL := s.JitterURL
	if jitterURL == "" {
		jitterURL = probeURL
	}
	if s.Samples > 0 {
		res.Jitter = measureJitter(ctx, small, jitterURL, s.Samples)
	}
}

// Baseline is a direct measurement of the bulk endpoints without a proxy. It
// tells the caller whether the local link, rather than an outbound, is the
// limit.
type Baseline struct {
	Down *Transfer
	Up   *Transfer
}

// MeasureBaseline transfers the same data as the stability test directly.
func MeasureBaseline(ctx context.Context, s *Stability) Baseline {
	tr := &http.Transport{DisableKeepAlives: false}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var b Baseline
	if s.DownURL != "" {
		dctx, cancel := context.WithTimeout(ctx, s.Timeout)
		b.Down = measureDownload(dctx, client, s.DownURL, s.Bytes)
		cancel()
	}
	if s.UpURL != "" {
		uctx, cancel := context.WithTimeout(ctx, s.Timeout)
		b.Up = measureUpload(uctx, client, s.UpURL, s.Bytes)
		cancel()
	}
	return b
}

// measureDownload fetches up to limit bytes, in chunks the default endpoint
// accepts, and records the progress across all of them.
func measureDownload(ctx context.Context, client *http.Client, rawURL string, limit int64) *Transfer {
	t := &Transfer{}
	if limit <= 0 {
		t.Err = "no size"
		return t
	}
	for t.Bytes < limit {
		want := min(limit-t.Bytes, int64(MaxDownloadChunk))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			t.Err = requestError(err)
			break
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Err = requestError(err)
			break
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Err = fmt.Sprintf("HTTP %d", resp.StatusCode)
			resp.Body.Close()
			break
		}
		n, err := io.Copy(io.Discard, &progressReader{r: io.LimitReader(resp.Body, want), t: t})
		resp.Body.Close()
		if err != nil {
			t.Err = requestError(err)
			break
		}
		if n == 0 {
			t.Err = "no data"
			break
		}
		if n < want {
			// The source is shorter than requested; keep what arrived.
			break
		}
	}
	t.finish()
	return t
}

func measureUpload(ctx context.Context, client *http.Client, rawURL string, limit int64) *Transfer {
	t := &Transfer{}
	body := &progressReader{r: io.LimitReader(zeroReader{}, limit), t: t}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, body)
	if err != nil {
		t.Err = requestError(err)
		return t
	}
	req.ContentLength = limit
	req.Header.Set("Content-Type", "application/octet-stream")
	start := time.Now()
	resp, err := client.Do(req)
	t.Elapsed = time.Since(start)
	if err != nil {
		t.Err = requestError(err)
		return t
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		t.Err = fmt.Sprintf("HTTP %d", resp.StatusCode)
	case t.Bytes == 0:
		t.Err = "no data"
	case t.Elapsed > 0:
		t.Sustained = float64(t.Bytes) / t.Elapsed.Seconds()
	}
	return t
}

// measureJitter sends small requests and reports the spread of their latency
// and how many failed. It runs after the bulk transfers so a connection that
// degrades under load shows up here too.
func measureJitter(ctx context.Context, client *http.Client, url string, samples int) *Jitter {
	j := &Jitter{Samples: samples}
	latencies := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		if i > 0 && !sleep(ctx, jitterInterval) {
			break
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			break
		}
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			j.Failures++
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			j.Failures++
			continue
		}
		latencies = append(latencies, time.Since(start))
	}
	if len(latencies) > 0 {
		sort.Slice(latencies, func(i, k int) bool { return latencies[i] < latencies[k] })
		j.Min = latencies[0]
		j.Max = latencies[len(latencies)-1]
	}
	return j
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// progressReader records how many bytes went through and when.
type progressReader struct {
	r io.Reader
	t *Transfer
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.t.add(n)
	return n, err
}

// zeroReader is the body of the upload test. The content is irrelevant; only
// the number of bytes matters.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func (t *Transfer) add(n int) {
	if n <= 0 {
		return
	}
	if t.start.IsZero() {
		t.start = time.Now()
	}
	t.Bytes += int64(n)
	t.marks = append(t.marks, mark{bytes: t.Bytes, at: time.Since(t.start)})
}

func (t *Transfer) finish() {
	if len(t.marks) == 0 {
		return
	}
	last := t.marks[len(t.marks)-1]
	t.Elapsed = last.at
	if m := t.markAt(burstWindow, true); m != nil && m.at > 0 {
		t.Burst = float64(m.bytes) / m.at.Seconds()
	}
	start := int64(sustainedFrom)
	if last.bytes < 2*sustainedFrom {
		// A short transfer still gets a sustained window: its second half.
		start = last.bytes / 2
	}
	if last.bytes-start >= minSustained {
		if m := t.markAt(start, false); m != nil {
			if dt := last.at - m.at; dt > 0 {
				t.Sustained = float64(last.bytes-m.bytes) / dt.Seconds()
			}
		}
	}
}

// markAt returns the first mark at or after n bytes, or the last mark as a
// fallback when allowed.
func (t *Transfer) markAt(n int64, fallback bool) *mark {
	for i := range t.marks {
		if t.marks[i].bytes >= n {
			return &t.marks[i]
		}
	}
	if fallback {
		return &t.marks[len(t.marks)-1]
	}
	return nil
}

// Throttled reports whether the transfer started fast and then slowed sharply.
// A high sustained rate is never throttled: loopback and very fast links can
// make the short burst window look artificially faster than the sustained one.
func (t *Transfer) Throttled() bool {
	return t != nil && t.Err == "" && t.Burst > 0 && t.Sustained > 0 &&
		t.Sustained < throttleFloor && t.Sustained < t.Burst*throttleRatio
}

// Throttled reports whether either direction was throttled.
func (r Result) Throttled() bool { return r.Down.Throttled() || r.Up.Throttled() }

// broken reports whether a stability transfer failed.
func (r Result) broken() bool {
	return (r.Down != nil && r.Down.Err != "") || (r.Up != nil && r.Up.Err != "")
}

// lossy reports whether a request in the jitter series failed.
func (r Result) lossy() bool { return r.Jitter != nil && r.Jitter.Failures > 0 }

// rate is the slowest sustained rate of the transfers, which is the useful
// throughput of the outbound. It falls back to the burst rate when the
// transfer was too short for a sustained window.
func (r Result) rate() float64 {
	var slowest float64
	for _, t := range []*Transfer{r.Down, r.Up} {
		if t == nil || t.Err != "" {
			continue
		}
		rate := t.Sustained
		if rate == 0 {
			rate = t.Burst
		}
		if rate > 0 && (slowest == 0 || rate < slowest) {
			slowest = rate
		}
	}
	return slowest
}

// rank orders results: usable outbounds first, then throttled or lossy ones,
// then outbounds whose transfers failed, then unreachable ones.
func (r Result) rank() int {
	switch {
	case !r.OK:
		return 3
	case r.broken():
		return 2
	case r.Throttled() || r.lossy():
		return 1
	default:
		return 0
	}
}

// better reports whether a should come before b.
func better(a, b Result) bool {
	if a.rank() != b.rank() {
		return a.rank() < b.rank()
	}
	if a.rank() <= 1 {
		if ra, rb := a.rate(), b.rate(); ra != rb {
			return ra > rb
		}
	}
	if a.Latency != b.Latency {
		return a.Latency < b.Latency
	}
	return a.Name < b.Name
}

// probeConfig is the config of a probe instance: a SOCKS inbound on loopback
// and the profile under test. The first outbound is the default; support
// outbounds remain available by tag (for example a WARP dialerProxy).
func probeConfig(port int, profile outbound.Profile) map[string]any {
	outbounds := make([]any, 0, len(profile.Outbounds))
	for i, ob := range profile.Outbounds {
		if i == 0 {
			outbounds = append(outbounds, outbound.WithTag(ob))
			continue
		}
		if ob["tag"] == outbound.Tag {
			continue
		}
		outbounds = append(outbounds, ob)
	}
	return map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"inbounds": []any{map[string]any{
			"tag":      "probe",
			"listen":   "127.0.0.1",
			"port":     port,
			"protocol": "socks",
			"settings": map[string]any{"auth": "noauth", "udp": false},
		}},
		"outbounds": outbounds,
	}
}

// freePort asks the OS for an unused loopback port.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// waitListening blocks until addr accepts connections, the process exits, or
// the startup timeout passes.
func waitListening(ctx context.Context, addr string, exited <-chan struct{}) error {
	deadline := time.Now().Add(startupTimeout)
	for {
		select {
		case <-exited:
			return errors.New("xray exited before listening")
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("xray did not start listening in time")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// requestError condenses an HTTP client error into a short message.
func requestError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return "timeout"
	}
	return shorten(err.Error(), 120)
}

// lastLine returns the last non-empty line of s, shortened.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return shorten(strings.TrimSpace(lines[len(lines)-1]), 160)
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

// Sort orders results with usable outbounds first, fastest first, then the
// degraded and failed ones, and the unreachable ones by name.
func Sort(results []Result) {
	sort.SliceStable(results, func(i, j int) bool {
		return better(results[i], results[j])
	})
}

// Fastest returns the best reachable outbound. Without a stability test that
// is the one with the lowest latency; with one, outbounds with a failed
// transfer or throttling come after the ones that hold their speed.
func Fastest(results []Result) (Result, bool) {
	var best Result
	found := false
	for _, r := range results {
		if r.OK && (!found || better(r, best)) {
			best, found = r, true
		}
	}
	return best, found
}
