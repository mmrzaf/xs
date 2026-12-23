package cli

import (
	"flag"
	"fmt"
	"os"
)

// cmdDoctor checks the local installation and configuration without touching
// the service.
func (a *app) cmdDoctor(args []string) error {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	pos, err := a.parse("doctor", flags, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("doctor takes no arguments")
	}

	failures := 0
	report := func(ok bool, format string, args ...any) {
		status := "ok"
		if !ok {
			status = "FAIL"
			failures++
		}
		fmt.Fprintf(a.out, "[%-4s] %s\n", status, fmt.Sprintf(format, args...))
	}

	if info, err := os.Stat(a.store.Dir); err != nil {
		report(false, "config directory: %v", err)
	} else {
		report(info.IsDir(), "config directory %s", a.store.Dir)
	}

	if base, err := a.store.LoadBase(); err != nil {
		report(false, "base.json: %v", err)
	} else {
		report(true, "base.json parsed (%d top-level keys)", len(base))
	}

	names, err := a.store.List()
	if err != nil {
		report(false, "outbounds: %v", err)
	} else {
		bad := 0
		for _, name := range names {
			if p, err := a.store.LoadProfile(name); err != nil {
				report(false, "outbound %s: %v", name, err)
				bad++
			} else if p.ChainLen() > 1 {
				report(true, "outbound %s: chain of %d outbounds", name, p.ChainLen())
			}
		}
		report(bad == 0, "%d outbound(s) readable", len(names))
	}

	if bin, err := a.binPath(); err != nil {
		report(false, "xray binary: %v", err)
	} else {
		report(true, "xray binary %s", bin)
	}

	if active := a.store.Active(); active == "" {
		report(true, "no active outbound detected")
	} else {
		report(true, "active outbound %s", active)
	}

	if _, err := os.Stat(a.store.ConfigPath()); err == nil {
		if err := a.ctl.Test(a.store.ConfigPath()); err != nil {
			report(false, "config.json: %v", err)
		} else {
			report(true, "config.json accepted by xray")
		}
	} else {
		report(true, "no config.json yet")
	}

	if a.ctl.IsActive() {
		report(true, "service is active")
	} else {
		report(true, "service is not active")
	}

	if failures > 0 {
		return fmt.Errorf("%d check(s) failed", failures)
	}
	return nil
}
