package xray

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubDir creates a directory holding stand-ins for xray, systemctl and
// journalctl, puts it alone on PATH, and returns it. The stubs read their
// behavior from files in the directory:
//
//	reject         xray -test fails
//	restart_fails  systemctl restart fails
//	state          the text `systemctl is-active` prints (default: active)
func stubDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	scripts := map[string]string{
		"xray": `#!/bin/sh
if [ -f "$STUB_DIR/reject" ]; then echo "infra/conf: bad field" >&2; exit 1; fi
echo "Configuration OK."
`,
		"systemctl": `#!/bin/sh
case "$2" in
  restart)
    if [ -f "$STUB_DIR/restart_fails" ]; then echo "Unit xray.service not found." >&2; exit 5; fi
    exit 0 ;;
  is-active)
    state=active
    [ -f "$STUB_DIR/state" ] && read state < "$STUB_DIR/state"
    echo "$state"
    [ "$state" = active ] && exit 0
    exit 3 ;;
esac
`,
		"journalctl": `#!/bin/sh
echo "xray[1]: simulated crash"
`,
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("STUB_DIR", dir)
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
	return dir
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServiceTest(t *testing.T) {
	dir := stubDir(t)
	x := New("xray", "")
	cfg := filepath.Join(dir, "candidate.json")
	touch(t, cfg)

	if err := x.Test(cfg); err != nil {
		t.Fatalf("Test = %v", err)
	}

	touch(t, filepath.Join(dir, "reject"))
	err := x.Test(cfg)
	if err == nil || err.Error() != "xray rejected the config: infra/conf: bad field" {
		t.Errorf("Test = %v", err)
	}
}

func TestServiceTestMissingBinary(t *testing.T) {
	stubDir(t)
	t.Setenv("PATH", t.TempDir()) // an empty directory: no xray anywhere
	err := New("xray", "").Test("config.json")
	if err == nil || !strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "rejected") {
		t.Errorf("Test = %v; a missing binary must not be reported as a rejected config", err)
	}
}

func TestFindXray(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	empty := t.TempDir()
	t.Setenv("PATH", empty)

	if _, err := findXray(""); err == nil {
		t.Error("expected an error when xray is nowhere")
	}

	local := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	fallback := filepath.Join(local, "xray")
	if err := os.WriteFile(fallback, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := findXray(""); err != nil || got != fallback {
		t.Errorf("fallback: %q, %v", got, err)
	}

	onPath := filepath.Join(empty, "xray")
	if err := os.WriteFile(onPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := findXray(""); err != nil || got != onPath {
		t.Errorf("PATH must win over the fallback: %q, %v", got, err)
	}

	explicit := filepath.Join(t.TempDir(), "custom-xray")
	if err := os.WriteFile(explicit, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := findXray(explicit); err != nil || got != explicit {
		t.Errorf("explicit path must win: %q, %v", got, err)
	}
	if _, err := findXray(filepath.Join(home, "missing")); err == nil {
		t.Error("a missing explicit path must fail instead of falling back")
	}
}

func TestService(t *testing.T) {
	dir := stubDir(t)
	x := New("xray", "")
	x.settle = 100 * time.Millisecond

	if err := x.Restart(); err != nil {
		t.Fatalf("Restart = %v", err)
	}
	if !x.IsActive() {
		t.Error("IsActive = false for an active unit")
	}
	if err := x.Settle(); err != nil {
		t.Errorf("Settle = %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("failed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if x.IsActive() {
		t.Error("IsActive = true for a failed unit")
	}
	err := x.Settle()
	if err == nil || !strings.Contains(err.Error(), "failed") || !strings.Contains(err.Error(), "simulated crash") {
		t.Errorf("Settle = %v; want the state and the journal lines", err)
	}

	touch(t, filepath.Join(dir, "restart_fails"))
	err = x.Restart()
	if err == nil || !strings.Contains(err.Error(), "Unit xray.service not found.") {
		t.Errorf("Restart = %v", err)
	}
}
