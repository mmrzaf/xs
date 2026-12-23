// Package switcher installs a new config and restarts the xray service,
// undoing the change when the service does not come up.
package switcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"xs/internal/store"
	"xs/internal/xray"
)

// Controller is what xs needs from the xray installation: validating a config
// and managing the service that runs it.
type Controller interface {
	// Test validates a config file with the xray binary. The error describes
	// either a rejected config or a binary that could not be run.
	Test(ctx context.Context, configPath string) error
	// Restart restarts the service.
	Restart(ctx context.Context) error
	// Settle fails if the service does not stay active for the given time.
	Settle(ctx context.Context, window time.Duration) error
	// Status describes the service.
	Status(ctx context.Context) xray.Status
}

// Check is the optional confirmation that a switch worked.
type Check struct {
	// Settle is how long the restarted service must stay active.
	Settle time.Duration
	// Verify checks that the service carries traffic.
	Verify func(ctx context.Context) error
}

// Switcher installs a new config.json and restarts the service.
type Switcher struct {
	Store store.Store
	Ctl   Controller
	// Check confirms the switch and rolls it back when it did not work. When
	// nil, Apply returns as soon as the restart command succeeds.
	Check *Check
}

// Apply installs the config returned by build, which is called with the config
// directory locked. It reports whether the service was restarted: when the
// service already runs that same config, nothing is touched.
//
// Steps: validate the candidate with xray, keep the current config as
// config.json.prev, move the candidate into place, restart, and run the Check.
// If the restart or the check fails, or ctx is cancelled during the check, the
// previous files are put back and the service is restarted again. The restart
// itself and the way back ignore the cancellation, so an interrupted switch
// never leaves the service on a config that is not the installed one.
func (s Switcher) Apply(ctx context.Context, build func() ([]byte, error)) (bool, error) {
	unlock, err := s.Store.Lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()

	data, err := build()
	if err != nil {
		return false, err
	}
	old, err := s.Store.ReadConfig()
	if err != nil {
		return false, err
	}
	same := old != nil && bytes.Equal(old, data)
	if same && s.running(ctx) {
		if err := s.verify(ctx); err != nil {
			return false, fmt.Errorf("%w\nthe config was already in use and was not changed", err)
		}
		return false, nil
	}

	staged, err := s.Store.Stage(data)
	if err != nil {
		return false, err
	}
	defer os.Remove(staged)
	if err := s.Ctl.Test(ctx, staged); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	undo := func() (string, error) { return "the config was not changed", nil }
	if !same {
		oldPrev, err := s.Store.ReadPrev()
		if err != nil {
			return false, err
		}
		undo = func() (string, error) { return s.rollback(context.WithoutCancel(ctx), old, oldPrev) }
		if err := s.install(old, data); err != nil {
			return false, errors.Join(err, s.Store.WritePrev(oldPrev))
		}
	}
	if err := s.start(ctx); err != nil {
		note, undoErr := undo()
		if undoErr != nil {
			return false, fmt.Errorf("%w\nrestoring the previous config also failed: %v", err, undoErr)
		}
		return false, fmt.Errorf("%w\n%s", err, note)
	}
	return true, nil
}

// running reports whether the service is active and was started after
// config.json was written. A service that is older than the file still runs
// the config from before it, for example because xs was killed between writing
// the file and restarting.
func (s Switcher) running(ctx context.Context) bool {
	info, err := os.Stat(s.Store.ConfigPath())
	if err != nil {
		return false
	}
	status := s.Ctl.Status(ctx)
	return status.Active() && !status.Started.Before(info.ModTime())
}

// install replaces config.json, keeping the current one as config.json.prev.
func (s Switcher) install(old, data []byte) error {
	if old != nil {
		if err := s.Store.WritePrev(old); err != nil {
			return err
		}
	}
	return s.Store.WriteConfig(data)
}

// start restarts the service and confirms that it works.
func (s Switcher) start(ctx context.Context) error {
	if err := s.Ctl.Restart(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	if s.Check == nil {
		return nil
	}
	if err := s.Ctl.Settle(ctx, s.Check.Settle); err != nil {
		return err
	}
	return s.verify(ctx)
}

func (s Switcher) verify(ctx context.Context) error {
	if s.Check == nil || s.Check.Verify == nil {
		return nil
	}
	err := s.Check.Verify(ctx)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		return fmt.Errorf("the service does not pass traffic: %w", err)
	}
}

// rollback puts config.json and config.json.prev back to what they were and
// restarts the service. It returns what it did.
func (s Switcher) rollback(ctx context.Context, old, oldPrev []byte) (string, error) {
	if err := s.Store.WriteConfig(old); err != nil {
		return "", err
	}
	if err := s.Store.WritePrev(oldPrev); err != nil {
		return "", err
	}
	if old == nil {
		return "config.json was removed again; there was none before", nil
	}
	if err := s.Ctl.Restart(ctx); err != nil {
		return "", err
	}
	if s.Check != nil {
		if err := s.Ctl.Settle(ctx, s.Check.Settle); err != nil {
			return "", err
		}
	}
	return "the previous config was restored", nil
}
