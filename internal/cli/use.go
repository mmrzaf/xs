package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"xs/internal/jsonx"
	"xs/internal/outbound"
	"xs/internal/probe"
)

func (a *app) cmdUse(ctx context.Context, args []string) error {
	var opts probeOptions
	flags := flag.NewFlagSet("use", flag.ContinueOnError)
	fastestFlag := flags.Bool("fastest", false, "probe the outbounds and switch to the fastest reachable one")
	opts.register(flags)
	pos, err := a.parse("use <name>\n       xs use --fastest [--url URL] [--timeout D] [--parallel N] [--stability] [name...]", flags, args)
	if err != nil {
		return err
	}
	opts.stabilityDefaults(flags)
	if opts.baseline {
		return usagef("--baseline is only supported by xs probe")
	}

	var name string
	if *fastestFlag {
		stability, err := opts.stabilitySettings()
		if err != nil {
			return err
		}
		results, err := a.probeNames(ctx, pos, opts, stability, true)
		if err != nil {
			return err
		}
		a.printResults(results)
		best, ok := probe.Fastest(results)
		if !ok {
			return errors.New("no outbound is reachable; the config was not changed")
		}
		name = best.Name
	} else {
		if len(pos) != 1 {
			return usagef("use: expected exactly one outbound name (or --fastest)")
		}
		name, err = a.store.Resolve(pos[0])
		if err != nil {
			return err
		}
	}
	return a.switchTo(name)
}

func (a *app) switchTo(name string) error {
	ob, err := a.store.Load(name)
	if err != nil {
		return err
	}
	base, err := a.store.LoadBase()
	if err != nil {
		return err
	}
	data, err := jsonx.Encode(outbound.Merge(base, ob))
	if err != nil {
		return err
	}
	changed, err := a.newSwitcher().Apply(data)
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintf(a.out, "now using %s\n", name)
	} else {
		fmt.Fprintf(a.out, "already using %s\n", name)
	}
	return nil
}
