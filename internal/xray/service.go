// Package xray manages the xray binary and the systemd user unit that runs it.
package xray

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrNoBinary means there is no xray binary to run.
var ErrNoBinary = errors.New("xray binary not found; use --xray-bin or set XS_XRAY_BIN")

// commandTimeout bounds one run of xray -test or systemctl.
const commandTimeout = 30 * time.Second

// Service runs the xray binary and the systemd user unit that hosts it.
type Service struct {
	unit    string // systemd user unit name
	binPath string // explicit binary path, may be empty
}

// New returns a Service for the given systemd user unit and xray binary. An
// empty binPath searches PATH and then ~/.local/bin/xray.
func New(unit, binPath string) *Service {
	return &Service{unit: unit, binPath: binPath}
}

// Status is what systemd knows about the unit.
type Status struct {
	State   string    // ActiveState, or the error when systemd cannot be asked
	Started time.Time // when the running process started, zero when unknown
	Command string    // the ExecStart command, empty when the unit is missing
}

// Active reports whether the service is running.
func (s Status) Active() bool { return s.State == "active" }

// Bin returns the path of the xray binary: the explicit path, then PATH, then
// ~/.local/bin/xray (PATH is minimal when xs runs from a systemd timer).
func (s *Service) Bin() (string, error) {
	if s.binPath != "" {
		if _, err := os.Stat(s.binPath); err != nil {
			return "", fmt.Errorf("xray binary: %w", err)
		}
		return s.binPath, nil
	}
	if path, err := exec.LookPath("xray"); err == nil {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		path := filepath.Join(home, ".local", "bin", "xray")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", ErrNoBinary
}

// Test runs `xray run -test` on a config file.
func (s *Service) Test(ctx context.Context, configPath string) error {
	bin, err := s.Bin()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := command(ctx, bin, "run", "-test", "-c", configPath).CombinedOutput()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("checking the config with xray: %w", ctx.Err())
	default:
		return fmt.Errorf("xray rejected the config: %s", cmp.Or(StartError(string(out)), err.Error()))
	}
}

// Restart restarts the systemd user unit.
func (s *Service) Restart(ctx context.Context) error {
	// Systemd refuses to start a unit that was started too often, which is the
	// state a config that crashes leaves behind. Clearing the count lets the
	// config that replaces it start. A unit that is not loaded has no count, so
	// a failure here means nothing; the restart reports what is wrong.
	_, _ = systemctl(ctx, "reset-failed", s.unit)
	if out, err := systemctl(ctx, "restart", s.unit); err != nil {
		return fmt.Errorf("systemctl --user restart %s failed: %s", s.unit, cmp.Or(out, err.Error()))
	}
	return nil
}

// Settle watches the unit for the given time and fails as soon as its process
// is gone. A process that systemd has already replaced counts as gone, so a
// crash between two looks is not missed.
func (s *Service) Settle(ctx context.Context, window time.Duration) error {
	first := s.Status(ctx)
	deadline := time.Now().Add(window)
	for status := first; ; status = s.Status(ctx) {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case !status.Active():
			return fmt.Errorf("service %s did not stay up (%s)%s", s.unit, status.State, s.crashReason(ctx))
		case !status.Started.Equal(first.Started):
			return fmt.Errorf("service %s did not stay up (crashed)%s", s.unit, s.crashReason(ctx))
		case !time.Now().Before(deadline):
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Status asks systemd about the unit.
func (s *Service) Status(ctx context.Context) Status {
	out, err := systemctl(ctx, "show", "--timestamp=us+utc",
		"--property=LoadState,ActiveState,ExecMainStartTimestamp,ExecStart", s.unit)
	if err != nil {
		return Status{State: cmp.Or(out, err.Error())}
	}
	properties := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(line, "=")
		properties[key] = value
	}
	if properties["LoadState"] == "not-found" {
		return Status{State: "not installed"}
	}
	status := Status{State: cmp.Or(properties["ActiveState"], "unknown"), Command: properties["ExecStart"]}
	if _, argv, ok := strings.Cut(status.Command, "argv[]="); ok {
		status.Command, _, _ = strings.Cut(argv, " ;")
	}
	if t, err := time.Parse("Mon 2006-01-02 15:04:05.999999 MST", properties["ExecMainStartTimestamp"]); err == nil {
		status.Started = t
	}
	return status
}

// command prepares a program that only ctx can interrupt. A terminal sends
// Ctrl-C to the whole process group of xs; in a group of its own the program is
// spared, so a restart that has begun is finished rather than cut off.
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func systemctl(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := command(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// crashReason returns why xray exited according to the unit's journal: its own
// error, otherwise the last lines, or "" when they cannot be read.
func (s *Service) crashReason(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := command(ctx, "journalctl", "--user", "-u", s.unit,
		"-n", "8", "--no-pager", "-o", "cat").CombinedOutput()
	log := strings.TrimSpace(string(out))
	if err != nil || log == "" {
		return ""
	}
	if i := strings.LastIndex(log, startFailure); i >= 0 {
		line, _, _ := strings.Cut(log[i:], "\n")
		return ": " + StartError(line)
	}
	return "\n" + log
}
