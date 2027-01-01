package probe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xs/internal/outbound"
	"xs/internal/testutil"
)

// fakeProber returns a Prober that runs this test binary as the xray binary.
func fakeProber(t *testing.T, url string) Prober {
	t.Helper()
	t.Setenv(testutil.FakeXrayEnv, "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Prober{Bin: exe, URL: url, Timeout: 3 * time.Second}
}

// probe tests a single target.
func (p Prober) probe(ctx context.Context, target Target) Result {
	return p.ProbeAll(ctx, []Target{target})[0]
}

func TestProbeReachable(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL+"/generate_204")

	res := p.probe(context.Background(), Target{Name: "good", Profile: testutil.Server("good.example")})
	if !res.OK || res.Err != "" {
		t.Fatalf("result = %+v", res)
	}
	if res.Latency <= 0 {
		t.Errorf("latency = %v", res.Latency)
	}
}

func TestProbeBrokenOutbound(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL)

	res := p.probe(context.Background(), Target{Name: "bad", Profile: testutil.Server("broken")})
	if res.OK || !strings.Contains(res.Err, "bad outbound") {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeRefusedConnection(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL)

	res := p.probe(context.Background(), Target{Name: "hole", Profile: testutil.Server("blackhole")})
	if want := "dial tcp 192.0.2.1:443: connect: connection refused"; res.OK || res.Err != want {
		t.Errorf("result = %+v, want the reason from xray's log", res)
	}
}

func TestProbeHTTPError(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusBadGateway)
	p := fakeProber(t, srv.URL)

	res := p.probe(context.Background(), Target{Name: "x", Profile: testutil.Server("good.example")})
	if res.OK || res.Err != "HTTP 502" {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeMissingBinary(t *testing.T) {
	p := Prober{Bin: "/nonexistent/xray", URL: "http://127.0.0.1:1", Timeout: time.Second}
	res := p.probe(context.Background(), Target{Name: "x", Profile: testutil.Server("good.example")})
	if res.OK || !strings.Contains(res.Err, "cannot start xray") {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeAllKeepsOrder(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL)
	p.Parallel = 2
	results := p.ProbeAll(context.Background(), []Target{
		{Name: "one", Profile: testutil.Server("good.example")},
		{Name: "two", Profile: testutil.Server("broken")},
		{Name: "three", Profile: testutil.Server("good.example")},
		{Name: "four", Err: errors.New("unreadable profile")},
	})
	for i, want := range []Result{{Name: "one", OK: true}, {Name: "two"}, {Name: "three", OK: true}, {Name: "four"}} {
		if r := results[i]; r.Name != want.Name || r.OK != want.OK {
			t.Errorf("results[%d] = %+v", i, r)
		}
	}
	if results[3].Err != "unreadable profile" {
		t.Errorf("a target without a profile: %+v", results[3])
	}

	Sort(results)
	if !results[0].OK || !results[1].OK || results[2].Name != "four" || results[3].Name != "two" {
		t.Errorf("sorted results = %+v, want failures last and by name", results)
	}
}

// An interrupted probe has no verdict, even when a request had succeeded.
func TestProbeAllCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		if requests.Add(1) == 3 {
			cancel()
		}
	}))
	defer srv.Close()
	p := fakeProber(t, srv.URL)
	p.Attempts = 2
	p.OnResult = func(r Result) {
		if r.Cancelled {
			t.Errorf("OnResult called for %+v", r)
		}
	}
	server := testutil.Server("good.example")
	results := p.ProbeAll(ctx, []Target{{Name: "a", Profile: server}, {Name: "b", Profile: server}, {Name: "c", Profile: server}})
	counts := map[State]int{}
	for _, r := range results {
		counts[r.State()]++
	}
	if counts[StateReachable] != 1 || counts[StateCancelled] != 2 {
		t.Errorf("states = %v, want one finished and two cancelled", counts)
	}
}

func TestProbeTimeout(t *testing.T) {
	p := fakeProber(t, "http://target.example")
	p.Timeout = 100 * time.Millisecond
	res := p.probe(context.Background(), Target{Name: "x", Profile: testutil.Server("silent")})
	if res.OK || res.Err != "timeout" {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeLeavesNothingBehind(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	for _, address := range []string{"good.example", "broken", "blackhole"} {
		p.probe(context.Background(), Target{Profile: testutil.Server(address)})
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
}

func TestProbeSocketPathTooLong(t *testing.T) {
	p := fakeProber(t, "http://target.example")
	long := filepath.Join(t.TempDir(), strings.Repeat("x", 100))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	res := p.probe(context.Background(), Target{Profile: testutil.Server("good.example")})
	if res.OK || !strings.Contains(res.Err, "TMPDIR") {
		t.Errorf("result = %+v", res)
	}
}

func TestFastest(t *testing.T) {
	results := []Result{
		{Name: "slow", OK: true, Latency: 300 * time.Millisecond},
		{Name: "down", OK: false},
		{Name: "quick", OK: true, Latency: 80 * time.Millisecond},
	}
	best, ok := Fastest(results)
	if !ok || best.Name != "quick" {
		t.Errorf("Fastest = %+v, %v", best, ok)
	}
	if _, ok := Fastest([]Result{{Name: "down"}}); ok {
		t.Error("no reachable outbound must report not found")
	}
}

func TestWorthSwitching(t *testing.T) {
	ms := func(n int) Result { return Result{OK: true, Latency: time.Duration(n) * time.Millisecond} }
	rate := func(r float64) Result { return Result{OK: true, Down: &Transfer{Sustained: r}} }
	lossy := ms(50)
	lossy.Jitter = &Jitter{Samples: 5, Failures: 1}
	cases := []struct {
		name          string
		current, best Result
		want          bool
	}{
		{"noise", ms(212), ms(205), false},
		{"clearly faster", ms(300), ms(200), true},
		{"large share of very little", ms(20), ms(10), false},
		{"current is down", Result{}, ms(900), true},
		{"current loses requests", lossy, ms(300), true},
		{"similar rate", rate(4e6), rate(4.5e6), false},
		{"much higher rate", rate(4e6), rate(6e6), true},
	}
	for _, c := range cases {
		if got := WorthSwitching(c.current, c.best); got != c.want {
			t.Errorf("%s: WorthSwitching = %v", c.name, got)
		}
	}
}

func TestInstanceConfig(t *testing.T) {
	prof := testutil.Server("x.example")
	prof.Outbounds = append(prof.Outbounds, map[string]any{"tag": "warp", "protocol": "freedom"})
	cfg := instanceConfig("/run/probe.sock", prof)
	testutil.Expect(t, cfg, "/run/probe.sock", "inbounds", 0, "listen")
	testutil.Expect(t, cfg, "http", "inbounds", 0, "protocol")
	testutil.Expect(t, cfg, "proxy", "outbounds", 0, "tag")
	testutil.Expect(t, cfg, "x.example", "outbounds", 0, "settings", "address")
	testutil.Expect(t, cfg, "warp", "outbounds", 1, "tag")
	if outs := outbound.Outbounds(cfg); len(outs) != 2 {
		t.Errorf("a probe config must hold the outbound under test and its support, got %d", len(outs))
	}
}

// stabilityProber returns a Prober with the stability test enabled. It runs
// this test binary as the xray binary.
func stabilityProber(t *testing.T, probeURL string, s *Stability) Prober {
	t.Helper()
	t.Setenv(testutil.FakeXrayEnv, "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Prober{Bin: exe, URL: probeURL, Timeout: 3 * time.Second, Stability: s}
}

func TestProbeStability(t *testing.T) {
	const size = 4 << 20
	srv, uploaded := testutil.NewStabilityTarget(t, size)
	p := stabilityProber(t, srv.URL+"/generate_204", &Stability{
		DownURL: srv.URL + "/down",
		UpURL:   srv.URL + "/up",
		Bytes:   size,
		Timeout: 5 * time.Second,
		Samples: 2,
	})

	res := p.probe(context.Background(), Target{Name: "good", Profile: testutil.Server("good.example")})
	if !res.OK || res.Err != "" {
		t.Fatalf("result = %+v", res)
	}
	if res.Down == nil || res.Down.Err != "" {
		t.Fatalf("download = %+v", res.Down)
	}
	if res.Down.Bytes != size || res.Down.Burst <= 0 || res.Down.Sustained <= 0 {
		t.Errorf("download = %+v", res.Down)
	}
	if res.Down.Throttled() {
		t.Errorf("a steady transfer must not be throttled: %+v", res.Down)
	}
	if res.Up == nil || res.Up.Err != "" || res.Up.Bytes != size {
		t.Errorf("upload = %+v", res.Up)
	}
	if got := uploaded.Load(); got != size {
		t.Errorf("server received %d upload bytes, want %d", got, size)
	}
	if res.Jitter == nil || res.Jitter.Samples != 2 || res.Jitter.Failures != 0 {
		t.Errorf("jitter = %+v", res.Jitter)
	}
	if res.State() != StateStable {
		t.Errorf("result must be usable: %+v", res)
	}
}

func TestProbeStabilityThrottled(t *testing.T) {
	const size = 4 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/down" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(size))
		// The burst and the start of the sustained window are fast, then the
		// transfer stalls before the remaining bytes arrive.
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1536<<10))
		w.(http.Flusher).Flush()
		time.Sleep(1500 * time.Millisecond)
		_, _ = w.Write(bytes.Repeat([]byte("x"), size-(1536<<10)))
	}))
	defer srv.Close()

	p := stabilityProber(t, srv.URL, &Stability{
		DownURL: srv.URL + "/down",
		Bytes:   size,
		Timeout: 10 * time.Second,
	})
	res := p.probe(context.Background(), Target{Name: "slow", Profile: testutil.Server("good.example")})
	if !res.OK || res.Down == nil || res.Down.Err != "" {
		t.Fatalf("result = %+v", res)
	}
	if !res.Down.Throttled() {
		t.Errorf("download = %+v, want throttled", res.Down)
	}
	if res.State() != StateThrottled {
		t.Errorf("result = %+v, want degraded", res)
	}
}

func TestProbeStabilityTransferReset(t *testing.T) {
	const size = 4 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/down" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(size))
		_, _ = w.Write(bytes.Repeat([]byte("x"), 300<<10))
	}))
	defer srv.Close()

	p := stabilityProber(t, srv.URL, &Stability{
		DownURL: srv.URL + "/down",
		Bytes:   size,
		Timeout: 5 * time.Second,
	})
	res := p.probe(context.Background(), Target{Name: "reset", Profile: testutil.Server("good.example")})
	if !res.OK {
		t.Fatalf("the outbound is reachable: %+v", res)
	}
	if res.Down == nil || res.Down.Err == "" {
		t.Fatalf("download = %+v, want an error", res.Down)
	}
	if res.State() != StateBroken {
		t.Errorf("result = %+v, want broken", res)
	}
}

// stallingTarget serves a stability test. Transfers through paths that start
// with /cut stop after some kilobytes, like behind a filter.
func stallingTarget(t *testing.T, size int) *httptest.Server {
	t.Helper()
	// A server does not notice that the client of an unread upload is gone.
	over := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down", "/cut/down":
			w.Header().Set("Content-Length", strconv.Itoa(size))
			if r.URL.Path == "/cut/down" {
				_, _ = w.Write(make([]byte, 50<<10))
				w.(http.Flusher).Flush()
				<-over
				return
			}
			_, _ = w.Write(make([]byte, size))
		case "/up", "/cut/up":
			if r.URL.Path == "/cut/up" && r.ContentLength > trialUpload {
				_, _ = io.CopyN(io.Discard, r.Body, trialUpload)
				<-over
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(func() {
		close(over)
		srv.Close()
	})
	return srv
}

// Broken outbounds must not cost the time limit, nor be waited for in turn.
func TestProbeStabilityGivesUpOnStalls(t *testing.T) {
	const size = 2 << 20
	srv := stallingTarget(t, size)
	p := stabilityProber(t, srv.URL, &Stability{
		DownURL: srv.URL + "/cut/down",
		UpURL:   srv.URL + "/up",
		Bytes:   size,
		Timeout: time.Minute,
		Samples: 5,
	})
	p.Timeout = time.Second
	p.Parallel = 4
	p.OnMeasure = func(name string) { t.Errorf("%s was measured although its check failed", name) }
	server := testutil.Server("good.example")
	start := time.Now()
	results := p.ProbeAll(context.Background(), []Target{{Name: "a", Profile: server}, {Name: "b", Profile: server}, {Name: "c", Profile: server}})
	if took := time.Since(start); took > 2500*time.Millisecond {
		t.Errorf("took %v, want the stall time once and not per outbound", took)
	}
	for _, r := range results {
		if r.State() != StateBroken || r.Down == nil || r.Down.Err != "stalled" || r.Down.Bytes != 50<<10 {
			t.Errorf("result = %+v, download %+v", r, r.Down)
		}
		if r.Up != nil || r.Jitter != nil {
			t.Errorf("%s was tested further after the download had failed", r.Name)
		}
	}
}

func TestProbeStabilityUploadStalls(t *testing.T) {
	const size = 2 << 20
	srv := stallingTarget(t, size)
	p := stabilityProber(t, srv.URL, &Stability{
		DownURL: srv.URL + "/down",
		UpURL:   srv.URL + "/cut/up",
		Bytes:   size,
		Timeout: time.Minute,
		Samples: 5,
	})
	p.Timeout = time.Second
	start := time.Now()
	res := p.probe(context.Background(), Target{Name: "x", Profile: testutil.Server("good.example")})
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v, want far less than the time limit", took)
	}
	if res.State() != StateBroken || res.Up == nil || res.Up.Err != "stalled" || res.Down.Rate() == 0 {
		t.Errorf("result = %+v, upload %+v", res, res.Up)
	}
	if res.Jitter != nil {
		t.Error("the connection was sampled after the upload had failed")
	}
}

// Data that still flows when the time is up makes an outbound slow, not broken.
func TestProbeStabilitySlow(t *testing.T) {
	const size = 8 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/down" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(size))
		for r.Context().Err() == nil {
			if _, err := w.Write(make([]byte, 64<<10)); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	p := stabilityProber(t, srv.URL, &Stability{DownURL: srv.URL + "/down", Bytes: size, Timeout: time.Second})
	res := p.probe(context.Background(), Target{Name: "slow", Profile: testutil.Server("good.example")})
	if res.State() != StateSlow || !res.Down.TimedOut || res.Down.Rate() <= 0 {
		t.Errorf("result = %+v, download %+v", res, res.Down)
	}
	if best, ok := Fastest([]Result{{Name: "broken", OK: true, Down: &Transfer{Err: "stalled"}}, res}); !ok || best.Name != "slow" {
		t.Errorf("Fastest = %+v, want the slow outbound over a broken one", best)
	}
}

// A dead outbound takes little longer than one timeout, not one per attempt.
func TestProbeStaggersAttempts(t *testing.T) {
	p := fakeProber(t, "http://target.example")
	p.Timeout = 2 * time.Second
	p.Attempts = 2
	start := time.Now()
	res := p.probe(context.Background(), Target{Name: "x", Profile: testutil.Server("silent")})
	if took := time.Since(start); took > 3700*time.Millisecond {
		t.Errorf("took %v, want about 3s", took)
	}
	if res.OK || res.Attempts != 2 || res.Failures != 2 || res.Err != "timeout" {
		t.Errorf("result = %+v", res)
	}
}

func TestTrialURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://speed.example/__down?bytes=2097152": "https://speed.example/__down?bytes=262144",
		"https://speed.example/__down?bytes=1000":    "https://speed.example/__down?bytes=1000",
		"https://files.example/big.bin":              "https://files.example/big.bin",
	} {
		if got := (&Stability{DownURL: in}).trialURL(); got != want {
			t.Errorf("trialURL(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestProbeUploadTimedByResponse(t *testing.T) {
	const size = 1 << 20
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/up" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		// A slow response must show up in the upload rate: the local proxy
		// takes the body long before the server has it.
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	p := stabilityProber(t, srv.URL, &Stability{
		UpURL:   srv.URL + "/up",
		Bytes:   size,
		Timeout: 5 * time.Second,
	})
	res := p.probe(context.Background(), Target{Name: "upload", Profile: testutil.Server("good.example")})
	if !res.OK || res.Up == nil || res.Up.Err != "" || res.Up.Bytes != size {
		t.Fatalf("result = %+v", res.Up)
	}
	if res.Up.Sustained <= 0 || res.Up.Sustained > float64(size)/0.25 {
		t.Errorf("upload rate = %.0f B/s, want below %.0f", res.Up.Sustained, float64(size)/0.25)
	}
	if res.Up.Burst != 0 {
		t.Errorf("upload burst = %.0f, want no burst for uploads", res.Up.Burst)
	}
}

func TestResultState(t *testing.T) {
	cases := []struct {
		name string
		r    Result
		want State
	}{
		{"unreachable", Result{}, StateUnreachable},
		{"cancelled", Result{Cancelled: true}, StateCancelled},
		{"reachable", Result{OK: true}, StateReachable},
		{"stable", Result{OK: true, Down: &Transfer{Sustained: 1e6}}, StateStable},
		{"broken", Result{OK: true, Down: &Transfer{Err: "reset"}}, StateBroken},
		{"throttled", Result{OK: true, Down: &Transfer{Burst: 10e6, Sustained: 1e6}}, StateThrottled},
		{"slow", Result{OK: true, Up: &Transfer{Sustained: 1e4, TimedOut: true}}, StateSlow},
		{"lossy", Result{OK: true, Jitter: &Jitter{Samples: 5, Failures: 1}}, StateLossy},
	}
	for _, c := range cases {
		if got := c.r.State(); got != c.want {
			t.Errorf("%s: State = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestProbeRetries(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	p := stabilityProber(t, srv.URL, nil)
	p.Attempts = 2
	res := p.probe(context.Background(), Target{Name: "retry", Profile: testutil.Server("good.example")})
	if !res.OK || res.Attempts != 2 || res.Failures != 1 {
		t.Fatalf("result = %+v", res)
	}
	if res.Latency <= 0 {
		t.Errorf("latency = %v", res.Latency)
	}
}

func TestProbeChunksLargeDownload(t *testing.T) {
	const size = MaxDownloadChunk + 1
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/down" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(size))
		_, _ = w.Write(bytes.Repeat([]byte("x"), size))
	}))
	defer srv.Close()

	p := stabilityProber(t, srv.URL, &Stability{
		DownURL: srv.URL + "/down",
		Bytes:   size,
		Timeout: 20 * time.Second,
	})
	res := p.probe(context.Background(), Target{Name: "chunked", Profile: testutil.Server("good.example")})
	if !res.OK || res.Down == nil || res.Down.Err != "" {
		t.Fatalf("result = %+v", res)
	}
	if res.Down.Bytes != size {
		t.Errorf("downloaded %d bytes, want %d", res.Down.Bytes, size)
	}
	if got := requests.Load(); got < 2 {
		t.Errorf("requests = %d, want at least 2 chunks", got)
	}
}

func TestMeasureBaseline(t *testing.T) {
	const size = 1 << 20
	srv, uploaded := testutil.NewStabilityTarget(t, size)
	b := MeasureBaseline(context.Background(), &Stability{
		DownURL: srv.URL + "/down",
		UpURL:   srv.URL + "/up",
		Bytes:   size,
		Timeout: 10 * time.Second,
	}, 5*time.Second)
	if b.Down == nil || b.Down.Err != "" || b.Down.Bytes != size {
		t.Errorf("baseline down = %+v", b.Down)
	}
	if b.Up == nil || b.Up.Err != "" || b.Up.Bytes != size {
		t.Errorf("baseline up = %+v", b.Up)
	}
	if got := uploaded.Load(); got != size {
		t.Errorf("baseline uploaded %d bytes, want %d", got, size)
	}
}

func TestTransferThrottled(t *testing.T) {
	steady := (&progress{marks: []mark{
		{256 << 10, 100 * time.Millisecond},
		{1 << 20, 500 * time.Millisecond},
		{4 << 20, 2 * time.Second},
	}}).transfer()
	if steady.Throttled() {
		t.Errorf("steady = %+v, want not throttled", steady)
	}
	if steady.Sustained <= 0 {
		t.Errorf("steady sustained = %v", steady.Sustained)
	}

	slow := (&progress{marks: []mark{
		{256 << 10, 10 * time.Millisecond},
		{1 << 20, 20 * time.Millisecond},
		{4 << 20, 2 * time.Second},
	}}).transfer()
	if !slow.Throttled() {
		t.Errorf("slow = %+v, want throttled", slow)
	}

	short := (&progress{marks: []mark{{128 << 10, 100 * time.Millisecond}}}).transfer()
	if short.Sustained != 0 || short.Throttled() {
		t.Errorf("short = %+v, want burst only", short)
	}
	if short.Burst <= 0 {
		t.Errorf("short burst = %v", short.Burst)
	}

	small := (&progress{marks: []mark{
		{256 << 10, 10 * time.Millisecond},
		{512 << 10, 20 * time.Millisecond},
		{1 << 20, 1020 * time.Millisecond},
	}}).transfer()
	if small.Sustained <= 0 || !small.Throttled() {
		t.Errorf("small = %+v, want a throttled sustained window", small)
	}

	var none *Transfer
	if none.Throttled() {
		t.Error("a nil transfer must not be throttled")
	}
}

func TestFastestWithStability(t *testing.T) {
	throttled := Result{
		Name: "throttled", OK: true, Latency: 50 * time.Millisecond,
		Down: &Transfer{Bytes: 4 << 20, Burst: 10e6, Sustained: 4e6},
	}
	steady := Result{
		Name: "steady", OK: true, Latency: 300 * time.Millisecond,
		Down: &Transfer{Bytes: 4 << 20, Burst: 5e6, Sustained: 4.2e6},
	}
	broken := Result{
		Name: "broken", OK: true, Latency: 10 * time.Millisecond,
		Down: &Transfer{Err: "reset"},
	}
	unreachable := Result{Name: "down", OK: false}

	best, ok := Fastest([]Result{throttled, broken, unreachable, steady})
	if !ok || best.Name != "steady" {
		t.Errorf("Fastest = %+v, %v, want the steady outbound", best, ok)
	}
	best, ok = Fastest([]Result{throttled, broken})
	if !ok || best.Name != "throttled" {
		t.Errorf("Fastest = %+v, %v, want the throttled outbound", best, ok)
	}
	lossy := Result{
		Name: "lossy", OK: true, Latency: 10 * time.Millisecond,
		Down:   &Transfer{Bytes: 4 << 20, Burst: 5e6, Sustained: 4.5e6},
		Jitter: &Jitter{Samples: 5, Failures: 1},
	}
	if best, _ := Fastest([]Result{lossy, steady}); best.Name != "steady" {
		t.Errorf("Fastest = %+v, want the steady outbound over a lossy one", best)
	}
	if _, ok := Fastest([]Result{unreachable}); ok {
		t.Error("no reachable outbound must report not found")
	}

	results := []Result{unreachable, broken, throttled, steady}
	Sort(results)
	want := []string{"steady", "throttled", "broken", "down"}
	for i, name := range want {
		if got := results[i].Name; got != name {
			t.Errorf("results[%d] = %q, want %q", i, got, name)
		}
	}
}

func TestProbeUploadRefusedEarly(t *testing.T) {
	const size = 8 << 20
	for status, want := range map[int]string{
		http.StatusRequestEntityTooLarge: "HTTP 413",
		http.StatusNoContent:             "before it had the data",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Connection", "close")
			w.WriteHeader(status)
		}))
		up := measureUpload(context.Background(), newClient(&http.Transport{}, 0), srv.URL, size, 5*time.Second)
		srv.Close()
		// Whether the client sees the answer or the closed connection first is
		// up to the kernel; either way it is not a success.
		if up.Rate() != 0 || (!strings.Contains(up.Err, want) && up.Err != "connection closed") {
			t.Errorf("status %d: upload = %+v", status, up)
		}
	}
}
