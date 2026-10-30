// Package xray manages the xray binary and the systemd user unit that runs it.
package xray

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// settleWindow is how long the service must stay active after a restart for
// the restart to count as successful.
const settleWindow = 5 * time.Second

// Service runs the xray binary and the systemd user unit that hosts it.
type Service struct {
	unit     string        // systemd user unit name
	binPath  string        // explicit binary path, may be empty
	resolved string        // binary path after the first lookup
	settle   time.Duration // replaces settleWindow when non-zero
}

// New returns a Service for the given systemd user unit and xray binary. An
// empty binPath searches PATH and then ~/.local/bin/xray.
func New(unit, binPath string) *Service {
	return &Service{unit: unit, binPath: binPath}
}

// SetSettle changes how long a restart must stay active. Non-positive values
// keep the default.
func (s *Service) SetSettle(d time.Duration) {
	if d > 0 {
		s.settle = d
	}
}

// Bin returns the path of the xray binary.
func (s *Service) Bin() (string, error) {
	if s.resolved != "" {
		return s.resolved, nil
	}
	path, err := findXray(s.binPath)
	if err != nil {
		return "", err
	}
	s.resolved = path
	return path, nil
}

// findXray resolves the xray binary: the explicit path, then PATH, then
// ~/.local/bin/xray (PATH is minimal when xs runs from a systemd timer).
func findXray(explicit string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("xray binary: %w", err)
		}
		return explicit, nil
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
	return "", errors.New("xray binary not found; use --xray-bin or set XS_XRAY_BIN")
}

// Test runs `xray run -test` on a config file.
func (s *Service) Test(configPath string) error {
	bin, err := s.Bin()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "run", "-test", "-c", configPath).CombinedOutput()
	if err != nil {
		if msg := tail(string(out), 8); msg != "" {
			return fmt.Errorf("xray rejected the config: %s", msg)
		}
		return fmt.Errorf("xray rejected the config: %w", err)
	}
	return nil
}

// Restart restarts the systemd user unit.
func (s *Service) Restart() error {
	out, err := s.systemctl("restart", s.unit)
	if err != nil {
		return fmt.Errorf("systemctl --user restart %s failed: %s", s.unit, cmp.Or(out, err.Error()))
	}
	return nil
}

// Settle polls the unit for settleWindow and fails as soon as it is not active.
func (s *Service) Settle() error {
	window := settleWindow
	if s.settle > 0 {
		window = s.settle
	}
	deadline := time.Now().Add(window)
	for {
		if state := s.state(); state != "active" {
			return fmt.Errorf("service %s is %s after the restart%s", s.unit, state, s.logTail())
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// IsActive reports whether the unit is active.
func (s *Service) IsActive() bool { return s.state() == "active" }

func (s *Service) state() string {
	out, _ := s.systemctl("is-active", s.unit)
	return cmp.Or(out, "unknown")
}

func (s *Service) systemctl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// logTail returns the last journal lines of the unit, prefixed by a newline,
// or "" when they cannot be read.
func (s *Service) logTail() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", "--user", "-u", s.unit,
		"-n", "8", "--no-pager", "-o", "cat").CombinedOutput()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return ""
	}
	return "\n" + tail(string(out), 8)
}

// tail returns the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
