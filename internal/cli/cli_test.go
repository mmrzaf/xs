package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"xs/internal/jsonx"
	"xs/internal/store"
	"xs/internal/testutil"
)

const testID = "11111111-2222-3333-4444-555555555555"

func newTestApp(t *testing.T) (*app, *bytes.Buffer, *testutil.FakeController) {
	t.Helper()
	var out bytes.Buffer
	ctl := &testutil.FakeController{Active: true}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := &app{
		store:   store.Store{Dir: t.TempDir()},
		ctl:     ctl,
		binPath: func() (string, error) { return exe, nil },
		out:     &out,
		errOut:  &out,
	}
	return a, &out, ctl
}

func (a *app) mustRun(t *testing.T, command string, args ...string) {
	t.Helper()
	if err := a.Run(context.Background(), command, args); err != nil {
		t.Fatalf("xs %s %v: %v", command, args, err)
	}
}

// sampleConfig is a complete Xray config with comments, as users keep them.
func sampleConfig(tag, address string) string {
	return fmt.Sprintf(`{
  // one config per server
  "log": {"loglevel": "warning"},
  "inbounds": [{"tag": "in", "listen": "127.0.0.1", "port": 10808, "protocol": "socks"}],
  "outbounds": [
    {"tag": %q, "protocol": "vless", "settings": {"vnext": [{"address": %q, "port": 443, "users": [{"id": "u", "encryption": "none"}]}]}},
    {"tag": "direct", "protocol": "freedom"}
  ],
  "routing": {"rules": [
    {"type": "field", "ip": ["geoip:private"], "outboundTag": "direct"},
    {"type": "field", "network": "tcp,udp", "outboundTag": %q}
  ]}
}`, tag, address, tag)
}

func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAddChainAndUse(t *testing.T) {
	app, out, _ := newTestApp(t)
	dir := app.store.Dir
	base := writeTestFile(t, dir, "base-source.json", sampleConfig("proxy", "base.example"))
	app.mustRun(t, "import", base)

	chain := writeTestFile(t, dir, "warp-chain.json", `{
	  "chain": [
	    {
	      "tag": "exit",
	      "protocol": "vless",
	      "settings": {"vnext": [{"address": "exit.example", "port": 443, "users": [{"id": "u", "encryption": "none"}]}]},
	      "streamSettings": {"network": "tcp", "sockopt": {"dialerProxy": "warp"}}
	    },
	    {"tag": "warp", "protocol": "masque", "settings": {"address": "warp.example", "port": 443}}
	  ]
	}`)
	app.mustRun(t, "add", "warp-chain", chain)
	app.mustRun(t, "use", "warp-chain")

	if got := app.store.Active(); got != "warp-chain" {
		t.Fatalf("Active = %q\n%s", got, out)
	}
	generated, err := jsonx.ReadObject(app.store.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	testutil.Expect(t, generated, "proxy", "outbounds", 0, "tag")
	testutil.Expect(t, generated, "warp", "outbounds", 0, "streamSettings", "sockopt", "dialerProxy")
	testutil.Expect(t, generated, "warp", "outbounds", 1, "tag")
	testutil.Expect(t, generated, "direct", "outbounds", 2, "tag")
	if got := generated["outbounds"].([]any); len(got) != 3 {
		t.Fatalf("generated outbounds = %v", got)
	}
}

func TestImportUseBack(t *testing.T) {
	app, out, ctl := newTestApp(t)
	dir := app.store.Dir
	a := writeTestFile(t, dir, "a.json", sampleConfig("vless-out", "a.example"))
	b := writeTestFile(t, dir, "b.json", sampleConfig("proxy", "b.example"))
	// The hand-copied active config: the same server as a.json.
	cfg := writeTestFile(t, dir, "config.json", sampleConfig("vless-out", "a.example"))

	app.mustRun(t, "import", cfg, a, b)

	names, _ := app.store.List()
	if !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Fatalf("outbounds = %v\n%s", names, out)
	}
	if !strings.Contains(out.String(), `config.json: same outbound as "a"`) {
		t.Errorf("config.json should be recognized as a duplicate:\n%s", out)
	}

	base, err := app.store.LoadBase()
	if err != nil {
		t.Fatal(err)
	}
	if outs := base["outbounds"].([]any); len(outs) != 1 {
		t.Errorf("base outbounds = %v", outs)
	}
	testutil.Expect(t, base, "direct", "outbounds", 0, "tag")
	testutil.Expect(t, base, "proxy", "routing", "rules", 1, "outboundTag")
	testutil.Expect(t, base, 10808, "inbounds", 0, "port")

	app.mustRun(t, "use", "a")
	if got := app.store.Active(); got != "a" {
		t.Errorf("Active = %q after use a", got)
	}
	generated, err := jsonx.ReadObject(app.store.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	testutil.Expect(t, generated, "proxy", "outbounds", 0, "tag")
	testutil.Expect(t, generated, "a.example", "outbounds", 0, "settings", "vnext", 0, "address")
	testutil.Expect(t, generated, "direct", "outbounds", 1, "tag")
	testutil.Expect(t, generated, "proxy", "routing", "rules", 1, "outboundTag")

	app.mustRun(t, "use", "b")
	if got := app.store.Active(); got != "b" {
		t.Errorf("Active = %q after use b", got)
	}

	app.mustRun(t, "back")
	if got := app.store.Active(); got != "a" {
		t.Errorf("Active = %q after back", got)
	}
	app.mustRun(t, "back")
	if got := app.store.Active(); got != "b" {
		t.Errorf("Active = %q after a second back", got)
	}

	before := ctl.Restarts
	app.mustRun(t, "use", "b")
	if ctl.Restarts != before || !strings.Contains(out.String(), "already using b") {
		t.Errorf("re-selecting the active outbound must not restart; restarts %d -> %d", before, ctl.Restarts)
	}

	out.Reset()
	app.mustRun(t, "ls")
	listing := out.String()
	if got := markedNames(listing); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("ls marks %v as active, want [b]:\n%s", got, listing)
	}
	for _, want := range []string{"vless", "a.example:443", "b.example:443", "tcp"} {
		if !strings.Contains(listing, want) {
			t.Errorf("ls output lacks %q:\n%s", want, listing)
		}
	}
}

// markedNames returns the names in a listing whose first column is "*".
func markedNames(listing string) []string {
	var names []string
	for _, line := range strings.Split(listing, "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "*" {
			names = append(names, fields[1])
		}
	}
	return names
}

// tableRows counts the table rows whose name column equals name, with or
// without the active marker.
func tableRows(output, name string) int {
	rows := 0
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] == "*" {
			fields = fields[1:]
		}
		if len(fields) > 1 && fields[0] == name && (fields[1] == "ok" || fields[1] == "fail") {
			rows++
		}
	}
	return rows
}

func TestImportEdgeCases(t *testing.T) {
	app, out, _ := newTestApp(t)
	dir := app.store.Dir
	good := writeTestFile(t, dir, "good.json", sampleConfig("proxy", "g.example"))
	broken := writeTestFile(t, dir, "broken.json", `{"outbounds": [`)
	noProxy := writeTestFile(t, dir, "plain.json", `{"outbounds": [{"tag": "direct", "protocol": "freedom"}]}`)

	err := runErr(app, "import", good, broken, noProxy)
	if err == nil || !strings.Contains(err.Error(), "1 file(s)") {
		t.Errorf("a broken file must make import fail, got %v", err)
	}
	if names, _ := app.store.List(); !reflect.DeepEqual(names, []string{"good"}) {
		t.Errorf("outbounds = %v\n%s", names, out)
	}
	if !strings.Contains(out.String(), "plain.json: no proxy outbound, skipped") {
		t.Errorf("output:\n%s", out)
	}

	// Importing again leaves the existing outbound alone.
	out.Reset()
	if err := runErr(app, "import", good); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "0 outbound(s) imported") {
		t.Errorf("output:\n%s", out)
	}
}

// runErr runs a command and returns its error.
func runErr(app *app, command string, args ...string) error {
	return app.Run(context.Background(), command, args)
}

func TestImportBareOutboundHasNoBase(t *testing.T) {
	app, out, _ := newTestApp(t)
	bare := writeTestFile(t, app.store.Dir, "solo.json", `{"protocol": "vless", "settings": {"vnext": [{"address": "s.example", "port": 1, "users": []}]}}`)
	app.mustRun(t, "import", bare)

	if _, err := os.Stat(app.store.BasePath()); err == nil {
		t.Error("base.json must not be created from a bare outbound")
	}
	if !strings.Contains(out.String(), "base.json does not exist") {
		t.Errorf("output:\n%s", out)
	}
	if err := runErr(app, "use", "solo"); err == nil || !strings.Contains(err.Error(), "base.json") {
		t.Errorf("use without base.json: %v", err)
	}
}

func TestAddLinkAndFile(t *testing.T) {
	app, out, _ := newTestApp(t)

	app.mustRun(t, "add", "vless://"+testID+"@nl.example.com:443?security=reality&pbk=K&sni=x.org#NL%201")
	app.mustRun(t, "add", "de", "vless://"+testID+"@de.example.com:443?type=ws&security=tls#ignored")
	file := writeTestFile(t, app.store.Dir, "from-file.json", sampleConfig("proxy", "f.example"))
	app.mustRun(t, "add", file)

	names, _ := app.store.List()
	if !reflect.DeepEqual(names, []string{"NL-1", "de", "from-file"}) {
		t.Errorf("outbounds = %v\n%s", names, out)
	}

	err := runErr(app, "add", "NL-1", "vless://"+testID+"@other.example.com:443")
	if !errors.Is(err, store.ErrExists) {
		t.Errorf("duplicate add error = %v", err)
	}
	app.mustRun(t, "add", "--force", "NL-1", "vless://"+testID+"@other.example.com:443")
	ob, _ := app.store.Load("NL-1")
	testutil.Expect(t, ob, "other.example.com", "settings", "vnext", 0, "address")

	// Flags may follow the arguments.
	app.mustRun(t, "add", "late", "vless://"+testID+"@late.example.com:443", "--force")

	if err := runErr(app, "add", "vless://nope"); err == nil {
		t.Error("an invalid link must fail")
	}
	if err := runErr(app, "add", "bad name", "vless://"+testID+"@x.example.com:443"); err == nil {
		t.Error("an invalid name must fail")
	}
	var usage usageError
	if err := runErr(app, "add"); !errors.As(err, &usage) {
		t.Errorf("add without arguments: %v", err)
	}
}

func TestRemoveAndList(t *testing.T) {
	app, out, _ := newTestApp(t)
	app.mustRun(t, "ls")
	if !strings.Contains(out.String(), "no outbounds yet") {
		t.Errorf("output:\n%s", out)
	}

	app.mustRun(t, "add", "x", "vless://"+testID+"@x.example.com:443")
	app.mustRun(t, "add", "y", "vless://"+testID+"@y.example.com:443")
	app.mustRun(t, "rm", "x")
	if names, _ := app.store.List(); !reflect.DeepEqual(names, []string{"y"}) {
		t.Errorf("outbounds = %v", names)
	}
	if err := runErr(app, "rm", "y", "missing"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("rm error = %v", err)
	}
	if names, _ := app.store.List(); len(names) != 0 {
		t.Errorf("rm must still remove the valid names: %v", names)
	}
}

func TestBackWithoutPrevious(t *testing.T) {
	app, _, _ := newTestApp(t)
	if err := runErr(app, "back"); err == nil || !strings.Contains(err.Error(), "no previous config") {
		t.Errorf("back error = %v", err)
	}
}

func TestUseErrors(t *testing.T) {
	app, _, _ := newTestApp(t)
	var usage usageError
	if err := runErr(app, "use"); !errors.As(err, &usage) {
		t.Errorf("use without a name: %v", err)
	}
	if err := runErr(app, "use", "one", "two"); !errors.As(err, &usage) {
		t.Errorf("use with two names: %v", err)
	}
	if err := runErr(app, "use", "ghost"); err == nil || !strings.Contains(err.Error(), "unknown outbound") {
		t.Errorf("use ghost: %v", err)
	}
	if err := runErr(app, "frobnicate"); !errors.As(err, &usage) {
		t.Errorf("unknown command: %v", err)
	}
}

func TestUseCheck(t *testing.T) {
	app, _, ctl := newTestApp(t)
	if err := app.store.SaveBase(map[string]any{"inbounds": []any{}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if err := app.store.Save(name, testutil.VLESSOutbound(name+".example"), false); err != nil {
			t.Fatal(err)
		}
	}

	app.mustRun(t, "use", "a")
	if ctl.Settles != 0 {
		t.Errorf("a plain use must not wait for the service: settles = %d", ctl.Settles)
	}
	app.mustRun(t, "use", "--check", "b")
	if ctl.Settles != 1 {
		t.Errorf("use --check settles = %d, want 1", ctl.Settles)
	}
	app.mustRun(t, "back", "--check")
	if ctl.Settles != 2 {
		t.Errorf("back --check settles = %d, want 2", ctl.Settles)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestUseFastest(t *testing.T) {
	app, out, ctl := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)

	if err := app.store.SaveBase(map[string]any{"inbounds": []any{}}); err != nil {
		t.Fatal(err)
	}
	for name, address := range map[string]string{"good": "good.example", "dead": "broken", "hole": "blackhole"} {
		if err := app.store.Save(name, testutil.VLESSOutbound(address), false); err != nil {
			t.Fatal(err)
		}
	}

	app.mustRun(t, "use", "--fastest", "--url", srv.URL+"/generate_204", "--timeout", "3s")
	if got := app.store.Active(); got != "good" {
		t.Errorf("Active = %q, want good\n%s", got, out)
	}
	if ctl.Restarts != 1 {
		t.Errorf("restarts = %d", ctl.Restarts)
	}
	for _, want := range []string{"good", "ok", "dead", "fail", "hole"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("results table lacks %q:\n%s", want, out)
		}
	}

	// Only unreachable outbounds: the config stays as it is.
	before := readFile(t, app.store.ConfigPath())
	err := runErr(app, "use", "--fastest", "--url", srv.URL, "--timeout", "3s", "dead", "hole")
	if err == nil || !strings.Contains(err.Error(), "no outbound is reachable") {
		t.Errorf("error = %v", err)
	}
	if readFile(t, app.store.ConfigPath()) != before {
		t.Error("config.json changed although nothing was reachable")
	}

	// A stability run still picks the reachable outbound.
	bulk, _ := testutil.NewStabilityTarget(t, 1<<20)
	app.mustRun(t, "use", "hole")
	app.mustRun(t, "use", "--fastest", "--stability", "--stability-bytes", "1MiB",
		"--stability-samples", "1", "--stability-time", "5s",
		"--stability-url", bulk.URL+"/down", "--stability-upload-url", bulk.URL+"/up",
		"--url", srv.URL, "--timeout", "3s")
	if got := app.store.Active(); got != "good" {
		t.Errorf("Active = %q after a stability run, want good\n%s", got, out)
	}
	if !strings.Contains(out.String(), "stable") {
		t.Errorf("the stability result must be printed:\n%s", out)
	}
}

func TestProbeCommand(t *testing.T) {
	app, out, _ := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)

	if err := runErr(app, "probe"); err == nil || !strings.Contains(err.Error(), "no outbounds") {
		t.Errorf("probe with an empty store: %v", err)
	}
	if err := app.store.Save("good", testutil.VLESSOutbound("good.example"), false); err != nil {
		t.Fatal(err)
	}
	if err := app.store.Save("dead", testutil.VLESSOutbound("broken"), false); err != nil {
		t.Fatal(err)
	}

	app.mustRun(t, "probe", "--url", srv.URL, "good", "good", "dead")
	// The duplicate argument is probed once: one table row per outbound.
	if rows := tableRows(out.String(), "good"); rows != 1 {
		t.Errorf("good appears in %d rows, want 1:\n%s", rows, out)
	}
	if !strings.Contains(out.String(), "bad outbound") {
		t.Errorf("the failure reason must be shown:\n%s", out)
	}

	err := runErr(app, "probe", "--url", srv.URL, "dead")
	if err == nil || !strings.Contains(err.Error(), "no outbound is reachable") {
		t.Errorf("probe of only dead outbounds: %v", err)
	}
	var usage usageError
	if err := runErr(app, "probe", "--url", "ftp://x"); !errors.As(err, &usage) {
		t.Errorf("invalid url: %v", err)
	}
	if err := runErr(app, "probe", "--url", srv.URL, "ghost"); err == nil || !strings.Contains(err.Error(), "unknown outbound") {
		t.Errorf("probe ghost: %v", err)
	}
}

func TestStabilityDefaultsToSequential(t *testing.T) {
	newOptions := func(t *testing.T, args ...string) probeOptions {
		t.Helper()
		var opts probeOptions
		flags := flag.NewFlagSet("probe", flag.ContinueOnError)
		opts.register(flags)
		if err := flags.Parse(args); err != nil {
			t.Fatal(err)
		}
		opts.stabilityDefaults(flags)
		return opts
	}

	if opts := newOptions(t, "--stability"); opts.parallel != 1 {
		t.Errorf("parallel = %d, want 1 for a stability run", opts.parallel)
	}
	if opts := newOptions(t, "--stability", "--parallel", "3"); opts.parallel != 3 {
		t.Errorf("parallel = %d, want the explicit 3", opts.parallel)
	}
	if opts := newOptions(t); opts.parallel != defaultParallel {
		t.Errorf("parallel = %d, want %d without stability", opts.parallel, defaultParallel)
	}
}

func TestProbeStability(t *testing.T) {
	app, out, _ := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	const size = 1 << 20
	srv, uploaded := testutil.NewStabilityTarget(t, size)
	if err := app.store.Save("good", testutil.VLESSOutbound("good.example"), false); err != nil {
		t.Fatal(err)
	}

	app.mustRun(t, "probe", "--stability", "--stability-bytes", "1MiB",
		"--stability-time", "5s", "--stability-samples", "2",
		"--stability-url", srv.URL+"/down", "--stability-upload-url", srv.URL+"/up",
		"--url", srv.URL+"/generate_204", "good")

	for _, want := range []string{"good", "ok", "DOWN", "UP", "JITTER", "stable"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stability table lacks %q:\n%s", want, out)
		}
	}
	if got := uploaded.Load(); got != size {
		t.Errorf("uploaded = %d, want %d", got, size)
	}

	var usage usageError
	for _, args := range [][]string{
		{"--stability-mode", "sideways"},
		{"--stability-bytes", "0"},
		{"--stability-time", "0s"},
		{"--stability-samples", "-1"},
		{"--stability-mode", "down", "--stability-url", "ftp://x"},
		{"--stability-mode", "up", "--stability-upload-url", "ftp://x"},
	} {
		if err := runErr(app, "probe", append([]string{"--stability"}, append(args, "good")...)...); !errors.As(err, &usage) {
			t.Errorf("probe %v: %v, want a usage error", args, err)
		}
	}
}

func TestProbeJSON(t *testing.T) {
	app, out, _ := newTestApp(t)
	app.errOut = &bytes.Buffer{}
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)
	if err := app.store.Save("good", testutil.VLESSOutbound("good.example"), false); err != nil {
		t.Fatal(err)
	}

	app.mustRun(t, "probe", "--json", "--url", srv.URL, "good")
	var report struct {
		Outbounds []struct {
			Name      string `json:"name"`
			OK        bool   `json:"ok"`
			State     string `json:"state"`
			LatencyMS int64  `json:"latency_ms"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(report.Outbounds) != 1 {
		t.Fatalf("outbounds = %+v", report.Outbounds)
	}
	got := report.Outbounds[0]
	if got.Name != "good" || !got.OK || got.State != "stable" || got.LatencyMS < 0 {
		t.Errorf("outbound = %+v", got)
	}
}

func TestRemoveActive(t *testing.T) {
	app, _, _ := newTestApp(t)
	if err := app.store.SaveBase(map[string]any{"inbounds": []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := app.store.Save("good", testutil.VLESSOutbound("good.example"), false); err != nil {
		t.Fatal(err)
	}
	app.mustRun(t, "use", "good")

	err := runErr(app, "rm", "good")
	if err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("rm active: %v", err)
	}
	if _, err := app.store.Load("good"); err != nil {
		t.Error("the active outbound must not be removed without --force")
	}
	app.mustRun(t, "rm", "--force", "good")
	if _, err := app.store.Load("good"); err == nil {
		t.Error("--force must remove the active outbound")
	}
}

func TestDoctor(t *testing.T) {
	app, out, _ := newTestApp(t)
	if err := app.store.SaveBase(map[string]any{"inbounds": []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := app.store.Save("good", testutil.VLESSOutbound("good.example"), false); err != nil {
		t.Fatal(err)
	}
	app.mustRun(t, "doctor")
	for _, want := range []string{"base.json parsed", "1 outbound(s) readable", "xray binary", "service is active"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
}

func TestVerifyService(t *testing.T) {
	app, _, _ := newTestApp(t)
	writeProxyConfig := func(t *testing.T, backend *httptest.Server) {
		t.Helper()
		_, port, err := net.SplitHostPort(strings.TrimPrefix(backend.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		data, err := jsonx.Encode(map[string]any{
			"inbounds": []any{map[string]any{
				"protocol": "http", "listen": "127.0.0.1", "port": port,
			}},
			"outbounds": []any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(app.store.ConfigPath(), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app.verifyURL = "http://example.com/"

	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ok.Close()
	writeProxyConfig(t, ok)
	if err := app.verifyService(); err != nil {
		t.Errorf("verify through a working proxy: %v", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer broken.Close()
	writeProxyConfig(t, broken)
	if err := app.verifyService(); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("verify through a broken proxy: %v", err)
	}
}

func TestPartialNames(t *testing.T) {
	app, out, _ := newTestApp(t)
	if err := app.store.SaveBase(map[string]any{"inbounds": []any{}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"germany-vmess", "zardasht-155-xhttp", "zardasht-155-reality"} {
		if err := app.store.Save(name, testutil.VLESSOutbound(name+".example"), false); err != nil {
			t.Fatal(err)
		}
	}

	app.mustRun(t, "use", "155-xhttp")
	if got := app.store.Active(); got != "zardasht-155-xhttp" {
		t.Errorf("Active = %q after a partial use", got)
	}
	if !strings.Contains(out.String(), "now using zardasht-155-xhttp") {
		t.Errorf("output:\n%s", out)
	}

	err := runErr(app, "use", "155")
	if err == nil || !strings.Contains(err.Error(), "matches more than one outbound") ||
		!strings.Contains(err.Error(), "zardasht-155-reality") || !strings.Contains(err.Error(), "zardasht-155-xhttp") {
		t.Errorf("ambiguous use error = %v", err)
	}
	if got := app.store.Active(); got != "zardasht-155-xhttp" {
		t.Errorf("Active = %q after an ambiguous use", got)
	}

	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)
	out.Reset()
	app.mustRun(t, "probe", "--url", srv.URL, "155-xhttp")
	if rows := tableRows(out.String(), "zardasht-155-xhttp"); rows != 1 {
		t.Errorf("probe row count = %d, want 1:\n%s", rows, out)
	}
	if rows := tableRows(out.String(), "zardasht-155-reality"); rows != 0 {
		t.Errorf("the unselected outbound must not be probed:\n%s", out)
	}
	if err := runErr(app, "probe", "--url", srv.URL, "155"); err == nil || !strings.Contains(err.Error(), "matches more than one") {
		t.Errorf("ambiguous probe error = %v", err)
	}

	app.mustRun(t, "rm", "germany")
	if names, _ := app.store.List(); !reflect.DeepEqual(names, []string{"zardasht-155-reality", "zardasht-155-xhttp"}) {
		t.Errorf("outbounds = %v", names)
	}
	if !strings.Contains(out.String(), "removed germany-vmess") {
		t.Errorf("output:\n%s", out)
	}
	if err := runErr(app, "rm", "zardasht"); err == nil || !strings.Contains(err.Error(), "matches more than one") {
		t.Errorf("ambiguous rm error = %v", err)
	}
	if names, _ := app.store.List(); len(names) != 2 {
		t.Errorf("an ambiguous rm must not remove anything: %v", names)
	}
}

func TestRunExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	dir := t.TempDir()
	cases := []struct {
		args []string
		want int
	}{
		{[]string{"--dir", dir, "ls"}, 0},
		{[]string{"help"}, 0},
		{[]string{"-h"}, 0},
		{[]string{"version"}, 0},
		{[]string{"--version"}, 0},
		{[]string{}, 2},
		{[]string{"--bogus"}, 2},
		{[]string{"--dir", dir, "nope"}, 2},
		{[]string{"--dir", dir, "use"}, 2},
		{[]string{"--dir", dir, "use", "ghost"}, 1},
		{[]string{"--dir", dir, "add", "-h"}, 0},
		{[]string{"--dir", dir, "add", "--bogus"}, 2},
		{[]string{"--verify-url", "ftp://x", "--dir", dir, "ls"}, 2},
		{[]string{"--settle", "0s", "--dir", dir, "ls"}, 2},
	}
	for _, c := range cases {
		stdout.Reset()
		stderr.Reset()
		if got := Main(context.Background(), c.args, &stdout, &stderr); got != c.want {
			t.Errorf("Main(%v) = %d, want %d\nstdout: %s\nstderr: %s", c.args, got, c.want, &stdout, &stderr)
		}
	}

	stdout.Reset()
	Main(context.Background(), []string{"version"}, &stdout, &stderr)
	if !strings.HasPrefix(stdout.String(), "xs ") {
		t.Errorf("version output = %q", stdout.String())
	}
}

func TestExpandHome(t *testing.T) {
	t.Setenv("HOME", "/home/tester")
	for in, want := range map[string]string{
		"~":          "/home/tester",
		"~/x/y.json": "/home/tester/x/y.json",
		"/abs/x":     "/abs/x",
		"rel/x":      "rel/x",
		"~other/x":   "~other/x",
	} {
		if got := expandHome(in); got != want {
			t.Errorf("expandHome(%q) = %q, want %q", in, got, want)
		}
	}
}
