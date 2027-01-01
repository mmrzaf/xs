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
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"xs/internal/jsonx"
	"xs/internal/store"
	"xs/internal/testutil"
	"xs/internal/xray"
)

const testID = "11111111-2222-3333-4444-555555555555"

func newTestApp(t *testing.T) (*app, *bytes.Buffer, *testutil.FakeController) {
	t.Helper()
	var out bytes.Buffer
	ctl := &testutil.FakeController{}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := &app{
		store:   store.Store{Dir: t.TempDir()},
		ctl:     ctl,
		binPath: func() (string, error) { return exe, nil },
		in:      strings.NewReader(""),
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

// mustSave stores an outbound to the given server address.
func (a *app) mustSave(t *testing.T, name, address string) {
	t.Helper()
	if err := a.store.Save(name, testutil.Server(address), false); err != nil {
		t.Fatal(err)
	}
}

func (a *app) mustSaveBase(t *testing.T, base map[string]any) {
	t.Helper()
	if err := a.store.SaveBase(base); err != nil {
		t.Fatal(err)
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
	testutil.Expect(t, generated, "a.example", "outbounds", 0, "settings", "address")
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
	if err == nil || !strings.Contains(err.Error(), "1 file could not") {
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
	if !strings.Contains(out.String(), "imported 0 outbounds") {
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
	p, _ := app.store.Load("NL-1")
	testutil.Expect(t, p.Primary(), "other.example.com", "settings", "address")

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

func TestRename(t *testing.T) {
	app, out, _ := newTestApp(t)
	app.mustSaveBase(t, map[string]any{})
	for _, name := range []string{"nl-reality", "de-ws"} {
		app.mustSave(t, name, name+".example")
	}
	app.mustRun(t, "use", "nl-reality")
	app.mustRun(t, "mv", "real", "amsterdam")
	if active := app.store.Active(); active != "amsterdam" {
		t.Errorf("active = %q, want the outbound under its new name", active)
	}
	if err := runErr(app, "mv", "amsterdam", "de-ws"); !errors.Is(err, store.ErrExists) {
		t.Errorf("mv onto another outbound: %v", err)
	}
	if err := runErr(app, "mv", "amsterdam", "../x"); err == nil {
		t.Error("mv accepted a name that leaves the directory")
	}
	out.Reset()
	app.mustRun(t, "ls", "--names")
	if out.String() != "amsterdam\nde-ws\n" {
		t.Errorf("ls --names = %q", out)
	}
}

func TestCompletion(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	app, out, _ := newTestApp(t)
	app.mustRun(t, "completion")
	// Stands in for the installed xs.
	const stub = `xs() {
  case "$*" in
  "ls --names") echo nl-reality; echo de-ws ;;
  "--dir /other ls --names") echo elsewhere ;;
  "help probe") printf 'usage: xs probe\n  -json\n    \tprint JSON\n  -stability\n' ;;
  esac
}
`
	for line, want := range map[string]string{
		"xs pr":                  "probe",
		"xs use ":                "nl-reality de-ws",
		"xs probe --stability n": "nl-reality",
		"xs probe --s":           "--stability",
		"xs --dir /other use ":   "elsewhere",
		"xs doctor ":             "",
	} {
		words := strings.Split(line, " ")
		script := stub + out.String() + fmt.Sprintf("COMP_WORDS=(%s%s); COMP_CWORD=%d; _xs; echo ${COMPREPLY[*]}",
			line, map[bool]string{true: "''"}[strings.HasSuffix(line, " ")], len(words)-1)
		got, err := exec.Command(bash, "--norc", "-c", script).CombinedOutput()
		if err != nil || strings.TrimSpace(string(got)) != want {
			t.Errorf("%q completes to %q (%v), want %q", line, got, err, want)
		}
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
	app, out, ctl := newTestApp(t)
	app.mustSaveBase(t, map[string]any{})
	for _, name := range []string{"a", "b"} {
		app.mustSave(t, name, name+".example")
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
	if !strings.Contains(out.String(), "traffic was not checked") {
		t.Errorf("a config without an inbound to check through must be reported:\n%s", out)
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

	app.mustSaveBase(t, map[string]any{})
	for name, address := range map[string]string{"good": "good.example", "dead": "broken", "hole": "blackhole"} {
		app.mustSave(t, name, address)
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
	app.mustSave(t, "good", "good.example")
	app.mustSave(t, "dead", "broken")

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

func TestStabilityMeasuresOneAtATime(t *testing.T) {
	newOptions := func(t *testing.T, args ...string) probeOptions {
		t.Helper()
		var opts probeOptions
		flags := flag.NewFlagSet("probe", flag.ContinueOnError)
		opts.register(flags)
		if err := flags.Parse(args); err != nil {
			t.Fatal(err)
		}
		return opts.withDefaults(flags)
	}

	if opts := newOptions(t, "--stability"); opts.parallel != defaultParallel || opts.measured != 1 {
		t.Errorf("checks %d, measurements %d at a time, want %d and 1", opts.parallel, opts.measured, defaultParallel)
	}
	if opts := newOptions(t, "--stability", "--parallel", "3"); opts.parallel != 3 || opts.measured != 3 {
		t.Errorf("checks %d, measurements %d at a time, want the explicit 3", opts.parallel, opts.measured)
	}
}

func TestProbeStability(t *testing.T) {
	app, out, _ := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	const size = 1 << 20
	srv, uploaded := testutil.NewStabilityTarget(t, size)
	app.mustSave(t, "good", "good.example")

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

func TestProbeSuggestsAWorkingOutbound(t *testing.T) {
	app, _, _ := newTestApp(t)
	var notes bytes.Buffer
	app.errOut = &notes
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)
	app.mustSaveBase(t, map[string]any{})
	for name, address := range map[string]string{"good": "good.example", "dead": "blackhole"} {
		app.mustSave(t, name, address)
	}
	const hint = "switch with: xs use good"

	app.mustRun(t, "use", "dead")
	app.mustRun(t, "probe", "--url", srv.URL)
	if !strings.Contains(notes.String(), "dead is in use but unreachable; "+hint) {
		t.Errorf("no hint for a dead active outbound:\n%s", &notes)
	}
	app.mustRun(t, "use", "good")
	notes.Reset()
	app.mustRun(t, "probe", "--url", srv.URL)
	if strings.Contains(notes.String(), hint) {
		t.Errorf("hint although the active outbound works:\n%s", &notes)
	}
}

func TestProbeJSON(t *testing.T) {
	app, out, _ := newTestApp(t)
	app.errOut = &bytes.Buffer{}
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)
	app.mustSave(t, "good", "good.example")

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
	if got.Name != "good" || !got.OK || got.State != "reachable" || got.LatencyMS < 0 {
		t.Errorf("outbound = %+v", got)
	}
}

func TestRemoveActive(t *testing.T) {
	app, _, _ := newTestApp(t)
	app.mustSaveBase(t, map[string]any{})
	app.mustSave(t, "good", "good.example")
	app.mustRun(t, "use", "good")

	err := runErr(app, "rm", "good")
	if err == nil || !strings.Contains(err.Error(), "is in use") {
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
	app, out, ctl := newTestApp(t)
	doctor := func(want ...string) error {
		t.Helper()
		out.Reset()
		err := runErr(app, "doctor")
		for _, w := range want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("doctor output lacks %q:\n%s", w, out)
			}
		}
		return err
	}
	if err := doctor("[FAIL] base.json", "no outbounds yet"); err == nil {
		t.Error("a missing base.json must fail")
	}

	app.mustSaveBase(t, map[string]any{})
	app.mustSave(t, "good", "good.example")
	app.mustRun(t, "use", "good")
	ctl.Command = "/opt/xray run -c " + app.store.ConfigPath()
	err := doctor("base.json is readable", "1 outbound readable", "xray binary", "active outbound good", "the service is active")
	if err != nil || strings.Contains(out.String(), "warn") {
		t.Errorf("a healthy installation: %v\n%s", err, out)
	}

	// The unit may reach the same file through a link.
	link := filepath.Join(t.TempDir(), "xray")
	if err := os.Symlink(app.store.Dir, link); err != nil {
		t.Fatal(err)
	}
	ctl.Command = "/opt/xray run -c " + filepath.Join(link, "config.json")
	if err := doctor(); err != nil || strings.Contains(out.String(), "warn") {
		t.Errorf("a unit that names the config through a link: %v\n%s", err, out)
	}

	// Things that work but deserve a look.
	if err := app.store.SaveBase(map[string]any{
		"routing": map[string]any{"rules": []any{map[string]any{"outboundTag": "blok"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(app.store.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(app.store.BasePath(), 0o644); err != nil {
		t.Fatal(err)
	}
	ctl.Down = true
	if err := doctor(`rule for "blok"`, "chmod 600", "apply it with: xs use good", "the service is inactive"); err != nil {
		t.Errorf("warnings must not fail: %v", err)
	}

	// Things that do not work.
	hop := testutil.Server("far.example")
	hop.Primary()["proxySettings"] = map[string]any{"tag": "gone"}
	if err := app.store.Save("far", hop, false); err != nil {
		t.Fatal(err)
	}
	ctl.Command = "/opt/xray run -c /etc/xray/other.json"
	if err := doctor(`far dials through "gone"`, "switching may have no effect"); err == nil || !strings.Contains(err.Error(), "1 check failed") {
		t.Errorf("doctor = %v\n%s", err, out)
	}
}

func TestVerify(t *testing.T) {
	app, out, _ := newTestApp(t)
	var requests, failures atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if failures.Add(-1) >= 0 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer proxy.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, app.store.Dir, "config.json",
		fmt.Sprintf(`{"inbounds": [{"protocol": "http", "listen": "127.0.0.1", "port": %s}]}`, port))

	for _, c := range []struct {
		failures, requests int32
		want               string
	}{{0, 1, ""}, {1, 2, ""}, {2, 2, "HTTP 502"}} {
		failures.Store(c.failures)
		requests.Store(0)
		err := app.verify(context.Background(), "http://example.com/")
		if (err == nil) != (c.want == "") || (err != nil && err.Error() != c.want) {
			t.Errorf("%d failures: verify = %v, want %q", c.failures, err, c.want)
		}
		if got := requests.Load(); got != c.requests {
			t.Errorf("%d failures: %d requests, want %d", c.failures, got, c.requests)
		}
	}
	if out.Len() > 0 {
		t.Errorf("output:\n%s", out)
	}
}

func TestLocalProxy(t *testing.T) {
	for in, want := range map[string]string{
		`{"protocol": "http", "port": 1080}`:                                                      "http://127.0.0.1:1080",
		`{"protocol": "socks", "listen": "0.0.0.0", "port": "1080"}`:                              "socks5://127.0.0.1:1080",
		`{"protocol": "mixed", "listen": "::1", "port": 1080}`:                                    "socks5://[::1]:1080",
		`{"protocol": "socks", "listen": "192.0.2.1", "port": 1080}`:                              "",
		`{"protocol": "vless", "listen": "127.0.0.1", "port": 1080}`:                              "",
		`{"protocol": "http", "port": 1, "settings": {"accounts": [{"user": "u", "pass": "p"}]}}`: "http://u:p@127.0.0.1:1",
	} {
		var cfg map[string]any
		if err := jsonx.Decode([]byte(`{"inbounds": [`+in+`]}`), &cfg); err != nil {
			t.Fatal(err)
		}
		got := ""
		if proxy := localProxy(cfg); proxy != nil {
			got = proxy.String()
		}
		if got != want {
			t.Errorf("localProxy(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestPartialNames(t *testing.T) {
	app, out, _ := newTestApp(t)
	app.mustSaveBase(t, map[string]any{})
	for _, name := range []string{"amber-ws", "harbor-42-xhttp", "harbor-42-reality"} {
		app.mustSave(t, name, name+".example")
	}

	app.mustRun(t, "use", "42-xhttp")
	if got := app.store.Active(); got != "harbor-42-xhttp" {
		t.Errorf("Active = %q after a partial use", got)
	}
	if !strings.Contains(out.String(), "now using harbor-42-xhttp") {
		t.Errorf("output:\n%s", out)
	}

	err := runErr(app, "use", "42")
	if err == nil || !strings.Contains(err.Error(), "matches more than one outbound") ||
		!strings.Contains(err.Error(), "harbor-42-reality") || !strings.Contains(err.Error(), "harbor-42-xhttp") {
		t.Errorf("ambiguous use error = %v", err)
	}
	if got := app.store.Active(); got != "harbor-42-xhttp" {
		t.Errorf("Active = %q after an ambiguous use", got)
	}

	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)
	out.Reset()
	app.mustRun(t, "probe", "--url", srv.URL, "42-xhttp")
	if rows := tableRows(out.String(), "harbor-42-xhttp"); rows != 1 {
		t.Errorf("probe row count = %d, want 1:\n%s", rows, out)
	}
	if rows := tableRows(out.String(), "harbor-42-reality"); rows != 0 {
		t.Errorf("the unselected outbound must not be probed:\n%s", out)
	}
	if err := runErr(app, "probe", "--url", srv.URL, "42"); err == nil || !strings.Contains(err.Error(), "matches more than one") {
		t.Errorf("ambiguous probe error = %v", err)
	}

	// rm deletes for good, so it wants the whole name.
	if err := runErr(app, "rm", "amber"); err == nil || !strings.Contains(err.Error(), "xs rm amber-ws") {
		t.Errorf("abbreviated rm error = %v", err)
	}
	app.mustRun(t, "rm", "Amber-WS")
	if names, _ := app.store.List(); !reflect.DeepEqual(names, []string{"harbor-42-reality", "harbor-42-xhttp"}) {
		t.Errorf("outbounds = %v", names)
	}
	if !strings.Contains(out.String(), "removed amber-ws") {
		t.Errorf("output:\n%s", out)
	}
	if err := runErr(app, "rm", "harbor"); err == nil || !strings.Contains(err.Error(), "matches more than one") {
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
		{[]string{"help", "use"}, 0},
		{[]string{"help", "nope"}, 2},
		{[]string{"--dir", dir, "back", "--check", "--verify-url", "ftp://x"}, 2},
		{[]string{"--dir", dir, "back", "--check", "--settle", "0s"}, 2},
		{[]string{"--dir", dir, "back", "--settle", "1s"}, 2},
		{[]string{"--dir", dir, "use", "--stability", "x"}, 2},
		{[]string{"--dir", dir, "probe", "--baseline"}, 2},
		{[]string{"--dir", dir, "probe", "--parallel", "0"}, 2},
	}
	for _, c := range cases {
		stdout.Reset()
		stderr.Reset()
		if got := Main(context.Background(), c.args, strings.NewReader(""), &stdout, &stderr); got != c.want {
			t.Errorf("Main(%v) = %d, want %d\nstdout: %s\nstderr: %s", c.args, got, c.want, &stdout, &stderr)
		}
	}

	// A wrong invocation is answered with the usage of that command.
	stderr.Reset()
	Main(context.Background(), []string{"--dir", dir, "rm"}, strings.NewReader(""), &stdout, &stderr)
	if !strings.Contains(stderr.String(), "usage: xs rm [--force] <name>...") {
		t.Errorf("stderr = %q", stderr.String())
	}

	stdout.Reset()
	Main(context.Background(), []string{"version"}, strings.NewReader(""), &stdout, &stderr)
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

// A second outbound must not be chosen from the half of the results that an
// interrupted probe had collected.
func TestUseFastestInterrupted(t *testing.T) {
	app, _, ctl := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	ctx, cancel := context.WithCancel(context.Background())
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		if requests.Add(1) == 2 {
			cancel()
		}
	}))
	defer srv.Close()
	app.mustSaveBase(t, map[string]any{})
	for _, name := range []string{"a", "b", "c"} {
		app.mustSave(t, name, name+".example")
	}
	err := app.Run(ctx, "use", []string{"--fastest", "--attempts", "1", "--parallel", "1", "--url", srv.URL})
	if got := app.exitCode(err); got != exitInterrupted {
		t.Errorf("exit code = %d for %v", got, err)
	}
	if _, err := os.Stat(app.store.ConfigPath()); err == nil || ctl.Restarts != 0 {
		t.Errorf("an interrupted probe switched the config (%d restarts)", ctl.Restarts)
	}
}

func TestUseFastestStaysOnNoise(t *testing.T) {
	app, out, ctl := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)
	app.mustSaveBase(t, map[string]any{})
	for _, name := range []string{"a", "b", "c"} {
		app.mustSave(t, name, name+".example")
	}
	app.mustRun(t, "use", "b")
	// Three local tunnels differ by well under the margin, in any order.
	for range 3 {
		app.mustRun(t, "use", "--fastest", "--url", srv.URL)
	}
	if got := app.store.Active(); got != "b" || ctl.Restarts != 1 {
		t.Errorf("Active = %q after %d restarts, want to stay with b\n%s", got, ctl.Restarts, out)
	}
}

func TestProbeKeepsGoingPastBrokenProfiles(t *testing.T) {
	app, out, _ := newTestApp(t)
	t.Setenv(testutil.FakeXrayEnv, "1")
	srv := testutil.NewTarget(t, http.StatusNoContent)
	for _, name := range []string{"good", "bad"} {
		app.mustSave(t, name, name+".example")
	}
	writeTestFile(t, filepath.Join(app.store.Dir, "outbounds"), "bad.json", `{"protocol": `)
	app.mustRun(t, "probe", "--url", srv.URL)
	if tableRows(out.String(), "good") != 1 || tableRows(out.String(), "bad") != 1 {
		t.Errorf("output:\n%s", out)
	}
	out.Reset()
	if err := runErr(app, "ls"); err == nil || !strings.Contains(out.String(), "good.example:443") {
		t.Errorf("ls = %v, want the readable outbound and an error\n%s", err, out)
	}
}

func TestAddFromStandardInput(t *testing.T) {
	app, out, _ := newTestApp(t)
	app.in = strings.NewReader("vless://" + testID + "@in.example.com:443?security=tls&novel=1#From Stdin\n")
	app.mustRun(t, "add", "-")
	if !strings.Contains(out.String(), "added From-Stdin") || !strings.Contains(out.String(), "ignored them: novel") {
		t.Errorf("output:\n%s", out)
	}
	app.in = strings.NewReader(sampleConfig("proxy", "json.example"))
	app.mustRun(t, "add", "from-json", "-")

	app.in = strings.NewReader("hello")
	if err := runErr(app, "add", "x", "-"); err == nil || !strings.Contains(err.Error(), "neither a share link nor") {
		t.Errorf("add of plain text: %v", err)
	}
	app.in = strings.NewReader(sampleConfig("proxy", "json.example"))
	if err := runErr(app, "add", "-"); err == nil || !strings.Contains(err.Error(), "valid name") {
		t.Errorf("JSON from standard input has no name to derive: %v", err)
	}
}

func TestAddChecksWithXray(t *testing.T) {
	app, out, ctl := newTestApp(t)
	link := "vless://" + testID + "@a.example.com:443#a"
	ctl.TestErr = errors.New("xray rejected the config: no TLS")
	if err := runErr(app, "add", link); !errors.Is(err, ctl.TestErr) {
		t.Errorf("add = %v", err)
	}
	if names, _ := app.store.List(); len(names) != 0 {
		t.Errorf("a rejected outbound was stored: %v", names)
	}
	ctl.TestErr = xray.ErrNoBinary
	app.mustRun(t, "add", link)
	if !strings.Contains(out.String(), "a was not checked") {
		t.Errorf("output:\n%s", out)
	}

	// Replacing the outbound in use does not change the running config.
	ctl.TestErr = nil
	app.mustSaveBase(t, map[string]any{})
	app.mustRun(t, "use", "a")
	app.mustRun(t, "add", "--force", "a", "vless://"+testID+"@b.example.com:443")
	if !strings.Contains(out.String(), "run 'xs use a' to apply") {
		t.Errorf("output:\n%s", out)
	}
}

func TestImportKeepsTheFirstHop(t *testing.T) {
	app, _, _ := newTestApp(t)
	config := writeTestFile(t, app.store.Dir, "far.json", `{"outbounds": [
		{"tag": "exit", "protocol": "vless", "settings": {"address": "exit.example", "port": 443},
		 "streamSettings": {"sockopt": {"dialerProxy": "hop"}}},
		{"tag": "hop", "protocol": "masque", "settings": {"address": "hop.example", "port": 443}},
		{"tag": "direct", "protocol": "freedom"}]}`)
	app.mustRun(t, "import", config)
	app.mustRun(t, "use", "far")
	cfg, err := jsonx.ReadObject(app.store.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	for i, tag := range []string{"proxy", "hop", "direct"} {
		testutil.Expect(t, cfg, tag, "outbounds", i, "tag")
	}
}

func TestBackToTheSameConfig(t *testing.T) {
	app, out, ctl := newTestApp(t)
	app.mustSaveBase(t, map[string]any{})
	app.mustSave(t, "a", "a.example")
	app.mustRun(t, "use", "a")
	writeTestFile(t, app.store.Dir, "config.json.prev", readFile(t, app.store.ConfigPath()))
	app.mustRun(t, "back")
	if ctl.Restarts != 1 || !strings.Contains(out.String(), "same as the current one") {
		t.Errorf("%d restarts, output:\n%s", ctl.Restarts, out)
	}
}
