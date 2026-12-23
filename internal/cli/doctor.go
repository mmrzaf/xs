package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"xs/internal/jsonx"
	"xs/internal/outbound"
)

// cmdDoctor checks the local installation and configuration without changing
// anything. A warning is a state that may be intended; a failure is not.
func (a *app) cmdDoctor(ctx context.Context, args []string) error {
	if err := a.parseNone(newFlags("doctor"), args); err != nil {
		return err
	}
	d := &doctor{app: a}
	d.files()
	base := d.base()
	d.outbounds(base)
	if bin, err := a.binPath(); err != nil {
		d.fail("xray binary: %v", err)
	} else {
		d.ok("xray binary %s", bin)
	}
	d.config(ctx, base)
	d.service(ctx)
	if d.failures > 0 {
		return fmt.Errorf("%s failed", plural(d.failures, "check"))
	}
	return nil
}

type doctor struct {
	*app
	failures int
}

func (d *doctor) ok(format string, args ...any)   { d.report("ok", format, args) }
func (d *doctor) warn(format string, args ...any) { d.report("warn", format, args) }
func (d *doctor) fail(format string, args ...any) {
	d.failures++
	d.report("FAIL", format, args)
}

func (d *doctor) report(level, format string, args []any) {
	fmt.Fprintf(d.out, "[%-4s] %s\n", level, fmt.Sprintf(format, args...))
}

// files checks the directory and who can read the credentials in it.
func (d *doctor) files() {
	dir := d.store.Dir
	info, err := os.Stat(dir)
	if err != nil {
		d.fail("config directory: %v", err)
		return
	}
	if !info.IsDir() {
		d.fail("config directory %s is not a directory", dir)
		return
	}
	d.ok("config directory %s", dir)
	if info.Mode().Perm()&0o077 == 0 {
		return // Nobody else gets as far as the files.
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "outbounds", "*.json"))
	for _, path := range append(paths, d.store.BasePath(), d.store.ConfigPath(), d.store.PrevPath()) {
		if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
			d.warn("other users can read %s; fix with: chmod 600 %s", filepath.Base(path), path)
		}
	}
}

func (d *doctor) base() map[string]any {
	base, err := d.store.LoadBase()
	if err != nil {
		d.fail("base.json: %v", err)
		return nil
	}
	d.ok("base.json is readable")
	for _, tag := range outbound.UndefinedRoutes(base) {
		d.warn("base.json has a routing rule for %q, but no outbound with that tag", tag)
	}
	return base
}

func (d *doctor) outbounds(base map[string]any) {
	names, err := d.store.List()
	if err != nil {
		d.fail("outbounds: %v", err)
		return
	}
	readable := 0
	for _, name := range names {
		p, err := d.store.Load(name)
		if err != nil {
			d.fail("%v", err)
			continue
		}
		readable++
		if _, missing := p.WithDialers(outbound.Outbounds(base)); len(missing) > 0 {
			d.fail("outbound %s dials through %q, which neither it nor base.json defines", name, missing[0])
		}
	}
	if len(names) == 0 {
		d.warn("no outbounds yet; add one with: xs add <vless-link>")
		return
	}
	d.ok("%s readable", plural(readable, "outbound"))
}

// config checks config.json and whether it still matches what it was made from.
func (d *doctor) config(ctx context.Context, base map[string]any) {
	cfg, err := jsonx.ReadObject(d.store.ConfigPath())
	if errors.Is(err, fs.ErrNotExist) {
		d.warn("there is no config.json yet; create it with: xs use <name>")
		return
	}
	if err != nil {
		d.fail("config.json: %v", err)
		return
	}
	if err := d.ctl.Test(ctx, d.store.ConfigPath()); err != nil {
		d.fail("config.json: %v", err)
	} else {
		d.ok("config.json is accepted by xray")
	}
	active := d.store.Active()
	if active == "" {
		d.warn("config.json uses none of the stored outbounds")
		return
	}
	d.ok("active outbound %s", active)
	if p, err := d.store.Load(active); err == nil && base != nil &&
		jsonx.Canonical(outbound.Merge(base, p)) != jsonx.Canonical(cfg) {
		d.warn("base.json has changed since the last switch; apply it with: xs use %s", active)
	}
}

// service checks that the unit runs, and that it runs this config.json.
func (d *doctor) service(ctx context.Context) {
	status := d.ctl.Status(ctx)
	if !status.Active() {
		d.warn("the service is %s; xs use starts it", status.State)
	} else {
		d.ok("the service is active")
	}
	info, err := os.Stat(d.store.ConfigPath())
	if err != nil {
		return // Reported by config.
	}
	if status.Command != "" && !namesFile(status.Command, info) {
		d.warn("the service's command does not name %s, so switching may have no effect; it runs: %s",
			d.store.ConfigPath(), status.Command)
	}
	if status.Active() && status.Started.Before(info.ModTime()) {
		d.warn("the service started before config.json was last written; xs use restarts it")
	}
}

// namesFile reports whether an argument of command is a path to file, directly
// or through links.
func namesFile(command string, file os.FileInfo) bool {
	return slices.ContainsFunc(strings.Fields(command), func(arg string) bool {
		info, err := os.Stat(arg)
		return err == nil && os.SameFile(info, file)
	})
}
