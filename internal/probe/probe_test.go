package probe

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestProbeReachable(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL+"/generate_204")

	res := p.probe(context.Background(), "good", profile(testutil.VLESSOutbound("good.example")))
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

	res := p.probe(context.Background(), "bad", profile(testutil.VLESSOutbound("broken")))
	if res.OK || !strings.Contains(res.Err, "bad outbound") {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeRefusedConnection(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL)

	res := p.probe(context.Background(), "hole", profile(testutil.VLESSOutbound("blackhole")))
	if res.OK || res.Err == "" {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeHTTPError(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusBadGateway)
	p := fakeProber(t, srv.URL)

	res := p.probe(context.Background(), "x", profile(testutil.VLESSOutbound("good.example")))
	if res.OK || res.Err != "HTTP 502" {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeMissingBinary(t *testing.T) {
	p := Prober{Bin: "/nonexistent/xray", URL: "http://127.0.0.1:1", Timeout: time.Second}
	res := p.probe(context.Background(), "x", profile(testutil.VLESSOutbound("good.example")))
	if res.OK || !strings.Contains(res.Err, "cannot start xray") {
		t.Errorf("result = %+v", res)
	}
}

func TestProbeAllKeepsOrder(t *testing.T) {
	srv := testutil.NewTarget(t, http.StatusNoContent)
	p := fakeProber(t, srv.URL)

	names := []string{"one", "two", "three", "four"}
	profiles := []outbound.Profile{
		profile(testutil.VLESSOutbound("good.example")),
		profile(testutil.VLESSOutbound("broken")),
		profile(testutil.VLESSOutbound("good.example")),
		profile(testutil.VLESSOutbound("blackhole")),
	}
	results := p.ProbeAll(context.Background(), names, profiles, 2)

	wantOK := []bool{true, false, true, false}
	for i, r := range results {
		if r.Name != names[i] || r.OK != wantOK[i] {
			t.Errorf("results[%d] = %+v", i, r)
		}
	}

	Sort(results)
	if !results[0].OK || !results[1].OK || results[2].OK || results[3].OK {
		t.Errorf("sorted results = %+v", results)
	}
	if results[2].Name != "four" || results[3].Name != "two" {
		t.Errorf("failures must be ordered by name: %+v", results)
	}
	if best, ok := Fastest(results); !ok || !best.OK {
		t.Errorf("fastest = %+v, %v", best, ok)
	}
}

func TestProbeAllCancelled(t *testing.T) {
	p := Prober{Bin: "/nonexistent/xray", URL: "http://127.0.0.1:1", Timeout: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results := p.ProbeAll(ctx, []string{"a"}, []outbound.Profile{profile(testutil.VLESSOutbound("x"))}, 1)
	if results[0].OK || results[0].Err == "" {
		t.Errorf("results = %+v", results)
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

func profile(ob map[string]any) outbound.Profile {
	return outbound.Profile{Outbounds: []map[string]any{ob}}
}

func TestProbeConfig(t *testing.T) {
	prof := outbound.Profile{Outbounds: []map[string]any{
		testutil.VLESSOutbound("x.example"),
		{"tag": "warp", "protocol": "freedom"},
	}}
	cfg := probeConfig(12345, prof)
	testutil.Expect(t, cfg, 12345, "inbounds", 0, "port")
	testutil.Expect(t, cfg, "127.0.0.1", "inbounds", 0, "listen")
	testutil.Expect(t, cfg, "socks", "inbounds", 0, "protocol")
	testutil.Expect(t, cfg, "proxy", "outbounds", 0, "tag")
	testutil.Expect(t, cfg, "x.example", "outbounds", 0, "settings", "vnext", 0, "address")
	testutil.Expect(t, cfg, "warp", "outbounds", 1, "tag")
	if outs := cfg["outbounds"].([]any); len(outs) != 2 {
		t.Errorf("a probe config must hold the outbound under test and its chain support, got %d", len(outs))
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

	res := p.probe(context.Background(), "good", profile(testutil.VLESSOutbound("good.example")))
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
	if res.Throttled() || res.broken() || res.lossy() {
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
	res := p.probe(context.Background(), "slow", profile(testutil.VLESSOutbound("good.example")))
	if !res.OK || res.Down == nil || res.Down.Err != "" {
		t.Fatalf("result = %+v", res)
	}
	if !res.Down.Throttled() {
		t.Errorf("download = %+v, want throttled", res.Down)
	}
	if !res.Throttled() || res.rank() != 1 {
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
	res := p.probe(context.Background(), "reset", profile(testutil.VLESSOutbound("good.example")))
	if !res.OK {
		t.Fatalf("the outbound is reachable: %+v", res)
	}
	if res.Down == nil || res.Down.Err == "" {
		t.Fatalf("download = %+v, want an error", res.Down)
	}
	if !res.broken() || res.rank() != 2 {
		t.Errorf("result = %+v, want broken", res)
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
	res := p.probe(context.Background(), "upload", profile(testutil.VLESSOutbound("good.example")))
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
		{"stable", Result{OK: true}, StateStable},
		{"broken", Result{OK: true, Down: &Transfer{Err: "reset"}}, StateBroken},
		{"throttled", Result{OK: true, Down: &Transfer{Burst: 10e6, Sustained: 1e6}}, StateThrottled},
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
	res := p.probe(context.Background(), "retry", profile(testutil.VLESSOutbound("good.example")))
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
	res := p.probe(context.Background(), "chunked", profile(testutil.VLESSOutbound("good.example")))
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
	})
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
	steady := &Transfer{marks: []mark{
		{256 << 10, 100 * time.Millisecond},
		{1 << 20, 500 * time.Millisecond},
		{4 << 20, 2 * time.Second},
	}}
	steady.finish()
	if steady.Throttled() {
		t.Errorf("steady = %+v, want not throttled", steady)
	}
	if steady.Sustained <= 0 {
		t.Errorf("steady sustained = %v", steady.Sustained)
	}

	slow := &Transfer{marks: []mark{
		{256 << 10, 10 * time.Millisecond},
		{1 << 20, 20 * time.Millisecond},
		{4 << 20, 2 * time.Second},
	}}
	slow.finish()
	if !slow.Throttled() {
		t.Errorf("slow = %+v, want throttled", slow)
	}

	short := &Transfer{marks: []mark{{128 << 10, 100 * time.Millisecond}}}
	short.finish()
	if short.Sustained != 0 || short.Throttled() {
		t.Errorf("short = %+v, want burst only", short)
	}
	if short.Burst <= 0 {
		t.Errorf("short burst = %v", short.Burst)
	}

	small := &Transfer{marks: []mark{
		{256 << 10, 10 * time.Millisecond},
		{512 << 10, 20 * time.Millisecond},
		{1 << 20, 1020 * time.Millisecond},
	}}
	small.finish()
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
