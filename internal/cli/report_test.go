package cli

import (
	"strings"
	"testing"
	"time"

	"xs/internal/probe"
	"xs/internal/testutil"
)

func TestResultDetail(t *testing.T) {
	for _, c := range []struct {
		result probe.Result
		want   string
	}{
		{probe.Result{Err: "timeout"}, "timeout"},
		{probe.Result{OK: true, Attempts: 2}, ""},
		{probe.Result{OK: true, Attempts: 2, Failures: 1}, "1 of 2 requests failed"},
		{probe.Result{OK: true, Down: &probe.Transfer{Bytes: 50 << 10, Err: "stalled"}}, "down: stalled after 50 KiB"},
		{probe.Result{OK: true, Up: &probe.Transfer{Bytes: 1, Err: "HTTP 403"}}, "up: HTTP 403"},
		{
			probe.Result{OK: true, Down: &probe.Transfer{Sustained: 5e4, Elapsed: 20 * time.Second, TimedOut: true}},
			"down not finished in 20s",
		},
		{
			probe.Result{OK: true, Down: &probe.Transfer{Burst: 1.9e6, Sustained: 1.2e5}, Jitter: &probe.Jitter{Samples: 5, Failures: 2}},
			"down 1.9 MB/s -> 120 KB/s, 2 of 5 samples lost",
		},
	} {
		if got := resultDetail(c.result); got != c.want {
			t.Errorf("resultDetail(%+v) = %q, want %q", c.result, got, c.want)
		}
	}
}

func TestProbeBaseline(t *testing.T) {
	app, out, _ := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv, _ := testutil.NewStabilityTarget(t, 1<<20)
	app.mustSave(t, "good", "good.example")
	for _, format := range []string{"--json=false", "--json"} {
		out.Reset()
		app.mustRun(t, "probe", "--stability", "--baseline", format, "--stability-bytes", "1MiB", "--stability-samples", "0",
			"--stability-url", srv.URL+"/down", "--stability-upload-url", srv.URL+"/up", "--url", srv.URL)
		if want := map[string]string{"--json=false": "baseline (direct): down ", "--json": `"baseline": {`}[format]; !strings.Contains(out.String(), want) {
			t.Errorf("%s: the output lacks %q:\n%s", format, want, out)
		}
	}
}
