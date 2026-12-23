// Package switcher installs a new config and restarts the xray service,
// undoing the change when the service does not come up.
package switcher

import (
	"bytes"
	"fmt"
	"os"

	"xs/internal/store"
)

// Controller is what the switcher needs from the xray installation:
// validating a config and managing the service that runs it.
type Controller interface {
	// Test validates a config file with the xray binary. The error describes
	// either a rejected config or a binary that could not be run.
	Test(configPath string) error
	// Restart restarts the service.
	Restart() error
	// Settle waits and reports an error if the service does not stay active.
	Settle() error
	// IsActive reports whether the service is currently active.
	IsActive() bool
}

// Switcher installs a new config.json and restarts the service, undoing the
// change when the service does not come up.
type Switcher struct {
	Store store.Store
	Ctl   Controller
	// Check makes Apply wait for the service to stay active after the restart
	// and verify that it carries traffic. Without it Apply returns as soon as
	// the restart command succeeds.
	Check bool
	// Verify, when set and Check is on, checks that the restarted service
	// actually carries traffic. A failure rolls the switch back.
	Verify func() error
}

// Apply installs data as config.json. It reports whether anything changed:
// when data is identical to the current config and the service is active,
// nothing is touched and the service is not restarted.
//
// Steps: take the config lock, validate the candidate with xray, keep the
// current config as config.json.prev, move the candidate into place, and
// restart. With Check, it also waits for the service to stay active and
// verifies that it passes traffic. If the restart or a check fails, the
// previous config.json and config.json.prev are put back and the service is
// restarted again.
func (s Switcher) Apply(data []byte) (bool, error) {
	unlock, err := s.Store.Lock()
	if err != nil {
		return false, err
	}
	defer unlock()

	old, err := s.Store.ReadConfig()
	if err != nil {
		return false, err
	}
	contentChanged := old == nil || !bytes.Equal(old, data)
	wasActive := s.Ctl.IsActive()
	if !contentChanged && wasActive && !s.Check {
		return false, nil
	}
	changedConfig := contentChanged || !wasActive

	staged, err := s.Store.Stage(data)
	if err != nil {
		return false, err
	}
	defer os.Remove(staged)
	if err := s.Ctl.Test(staged); err != nil {
		return false, err
	}

	oldPrev, err := s.Store.ReadPrev()
	if err != nil {
		return false, err
	}
	if contentChanged && old != nil {
		if err := s.Store.WritePrev(old); err != nil {
			return false, err
		}
	}
	if err := s.Store.WriteConfig(data); err != nil {
		return false, err
	}

	if err := s.restart(); err != nil {
		return false, s.restore(old, oldPrev, err)
	}
	if s.Check && s.Verify != nil {
		if err := s.Verify(); err != nil {
			return false, s.restore(old, oldPrev, fmt.Errorf("the service does not pass traffic: %w", err))
		}
	}
	return changedConfig, nil
}

// restore puts the previous config back after a failed switch. Without a
// previous config there is nothing to restore.
func (s Switcher) restore(old, oldPrev []byte, cause error) error {
	if old == nil {
		return cause
	}
	if rbErr := s.rollback(old, oldPrev); rbErr != nil {
		return fmt.Errorf("%w (restoring the previous config also failed: %v)", cause, rbErr)
	}
	return fmt.Errorf("%w\nthe previous config was restored", cause)
}

func (s Switcher) restart() error {
	if err := s.Ctl.Restart(); err != nil {
		return err
	}
	if s.Check {
		return s.Ctl.Settle()
	}
	return nil
}

// rollback puts the previous config.json and config.json.prev back and
// restarts the service.
func (s Switcher) rollback(old, oldPrev []byte) error {
	if err := s.Store.WriteConfig(old); err != nil {
		return err
	}
	if oldPrev != nil {
		if err := s.Store.WritePrev(oldPrev); err != nil {
			return err
		}
	} else if err := s.Store.ClearPrev(); err != nil {
		return err
	}
	return s.restart()
}
