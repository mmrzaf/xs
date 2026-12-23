package xray

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// stubDir creates a directory holding stand-ins for xray, systemctl and
// journalctl, puts it alone on PATH, and returns it. The stubs read their
// behavior from files in the directory:
//
//	reject         xray -test fails
//	restart_fails  systemctl restart fails
//	show           the text `systemctl show` prints
func stubDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	scripts := map[string]string{
		"xray": `if [ -f "$STUB_DIR/reject" ]; then
  echo "Failed to start: main: failed to load config files: [$4] > infra/conf: bad field" >&2; exit 23
fi
echo "Configuration OK."`,
		"systemctl": `echo "$2" >> "$STUB_DIR/calls"
case "$2" in
  restart)
    if [ -f "$STUB_DIR/restart_fails" ]; then echo "Unit xray.service not found." >&2; exit 5; fi ;;
  show)
    while read -r line; do echo "$line"; done < "$STUB_DIR/show" ;;
esac`,
		"journalctl": `echo "Xray started"
[ -f "$STUB_DIR/no_reason" ] || echo "Failed to start: app/proxyman/inbound: failed to listen > listen tcp: simulated crash"
echo "Main process exited"`,
	}
	for name, body := range scripts {
		write(t, filepath.Join(dir, name), "#!/bin/sh\n"+body+"\n")
	}
	t.Setenv("STUB_DIR", dir)
	t.Setenv("PATH", dir)
	t.Setenv("HOME", t.TempDir())
	show(t, dir, "active", "Thu 2026-01-01 10:00:00.250000 UTC")
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// show sets what systemd reports about the unit. The file is replaced in one
// step because Settle may be reading it.
func show(t *testing.T, dir, state, started string) {
	t.Helper()
	tmp := filepath.Join(dir, "show.new")
	write(t, tmp, "ExecMainStartTimestamp="+started+"\n"+
		"ExecStart={ path=/opt/xray ; argv[]=/opt/xray run -c /etc/x.json ; ignore_errors=no }\n"+
		"LoadState=loaded\nActiveState="+state+"\n")
	if err := os.Rename(tmp, filepath.Join(dir, "show")); err != nil {
		t.Fatal(err)
	}
}

func TestServiceTest(t *testing.T) {
	dir := stubDir(t)
	x := New("xray", "")
	if err := x.Test(context.Background(), "candidate.json"); err != nil {
		t.Fatalf("Test = %v", err)
	}
	write(t, filepath.Join(dir, "reject"), "")
	err := x.Test(context.Background(), "candidate.json")
	if err == nil || err.Error() != "xray rejected the config: bad field" {
		t.Errorf("Test = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := x.Test(ctx, "candidate.json"); !errors.Is(err, context.Canceled) {
		t.Errorf("Test = %v; an interrupted check must not count as a rejection", err)
	}

	t.Setenv("PATH", t.TempDir()) // an empty directory: no xray anywhere
	if err := x.Test(context.Background(), "candidate.json"); !errors.Is(err, ErrNoBinary) {
		t.Errorf("Test = %v, want ErrNoBinary", err)
	}
}

func TestBin(t *testing.T) {
	home, onPath := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", onPath)
	if _, err := New("xray", "").Bin(); !errors.Is(err, ErrNoBinary) {
		t.Errorf("Bin = %v when xray is nowhere", err)
	}

	local := filepath.Join(home, ".local", "bin", "xray")
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatal(err)
	}
	explicit := filepath.Join(t.TempDir(), "custom-xray")
	for _, c := range []struct{ create, binPath string }{
		{local, ""},
		{filepath.Join(onPath, "xray"), ""}, // PATH wins over the fallback
		{explicit, explicit},
	} {
		write(t, c.create, "#!/bin/sh\n")
		if got, err := New("xray", c.binPath).Bin(); err != nil || got != c.create {
			t.Errorf("Bin = %q, %v, want %q", got, err, c.create)
		}
	}
	if _, err := New("xray", filepath.Join(home, "missing")).Bin(); err == nil {
		t.Error("a missing explicit path must fail instead of falling back")
	}
}

func TestStatus(t *testing.T) {
	dir := stubDir(t)
	x := New("xray", "")
	got := x.Status(context.Background())
	want := time.Date(2026, 1, 1, 10, 0, 0, 250_000_000, time.UTC)
	if !got.Active() || !got.Started.Equal(want) || got.Command != "/opt/xray run -c /etc/x.json" {
		t.Errorf("Status = %+v", got)
	}

	show(t, dir, "inactive", "")
	if got := x.Status(context.Background()); got.Active() || got.State != "inactive" || !got.Started.IsZero() {
		t.Errorf("Status = %+v for a stopped unit", got)
	}

	write(t, filepath.Join(dir, "show"), "ExecMainStartTimestamp=\nLoadState=not-found\nActiveState=inactive\n")
	if got := x.Status(context.Background()); got.State != "not installed" || got.Command != "" {
		t.Errorf("Status = %+v for a missing unit", got)
	}
}

func TestRestart(t *testing.T) {
	dir := stubDir(t)
	x := New("xray", "")
	if err := x.Restart(context.Background()); err != nil {
		t.Fatalf("Restart = %v", err)
	}
	// Without the reset, systemd refuses to start a unit that has just crashed
	// a few times, and a rollback leaves the service down.
	if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(calls) != "reset-failed\nrestart\n" {
		t.Errorf("systemctl calls = %q, %v", calls, err)
	}
	write(t, filepath.Join(dir, "restart_fails"), "")
	if err := x.Restart(context.Background()); err == nil || !strings.Contains(err.Error(), "Unit xray.service not found.") {
		t.Errorf("Restart = %v", err)
	}
}

// A terminal sends Ctrl-C to the process group, not to xs alone.
func TestCommandRunsInItsOwnProcessGroup(t *testing.T) {
	cmd := command(context.Background(), "/bin/sleep", "10")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	if group, err := syscall.Getpgid(cmd.Process.Pid); err != nil || group == syscall.Getpgrp() {
		t.Errorf("process group = %d, %v, want one apart from %d", group, err, syscall.Getpgrp())
	}
}

func TestSettle(t *testing.T) {
	dir := stubDir(t)
	x := New("xray", "")
	if err := x.Settle(context.Background(), 50*time.Millisecond); err != nil {
		t.Errorf("Settle = %v", err)
	}

	// Systemd restarts a crashed service so fast that it always looks active;
	// only the start time gives it away.
	time.AfterFunc(100*time.Millisecond, func() { show(t, dir, "active", "Thu 2026-01-01 10:00:01.000000 UTC") })
	err := x.Settle(context.Background(), 10*time.Second)
	if want := "service xray did not stay up (crashed): failed to listen: listen tcp: simulated crash"; err == nil || err.Error() != want {
		t.Errorf("Settle = %v, want %q", err, want)
	}

	show(t, dir, "failed", "")
	write(t, filepath.Join(dir, "no_reason"), "")
	if err := x.Settle(context.Background(), 10*time.Second); err == nil || !strings.Contains(err.Error(), "(failed)\nXray started\nMain process exited") {
		t.Errorf("Settle = %v", err)
	}

	show(t, dir, "active", "")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if err := x.Settle(ctx, 10*time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("Settle = %v, want it to stop when interrupted", err)
	}
}
