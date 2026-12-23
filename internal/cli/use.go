package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"xs/internal/probe"
)

func (a *app) cmdUse(ctx context.Context, args []string) error {
	var probing probeOptions
	var check checkOptions
	flags := newFlags("use")
	fastest := flags.Bool("fastest", false, "probe the outbounds and switch when one is clearly faster than the active one")
	probing.register(flags)
	check.register(flags)
	pos, err := a.parse(flags, args)
	if err != nil {
		return err
	}
	if err := check.validate(flags); err != nil {
		return err
	}

	var name, unchanged string
	if *fastest {
		if name, unchanged, err = a.fastest(ctx, pos, probing.withDefaults(flags)); err != nil {
			return err
		}
	} else {
		group := newFlags("probe")
		new(probeOptions).register(group)
		if given := givenOf(flags, group); given != "" {
			return usagef("--%s only applies with --fastest", given)
		}
		if len(pos) != 1 {
			return usagef("expected exactly one outbound name (or --fastest)")
		}
		if name, err = a.store.Resolve(pos[0]); err != nil {
			return err
		}
	}

	restarted, err := a.newSwitcher(check).Apply(ctx, func() ([]byte, error) { return a.store.Generate(name) })
	if err != nil {
		return err
	}
	if restarted {
		fmt.Fprintf(a.out, "now using %s\n", name)
	} else {
		fmt.Fprintln(a.out, cmp.Or(unchanged, "already using "+name))
	}
	return nil
}

// fastest probes the named outbounds, or all of them, and returns the one to
// use. That is the active one unless another is clearly better; the second
// value then explains why nothing changes.
func (a *app) fastest(ctx context.Context, names []string, opts probeOptions) (name, unchanged string, err error) {
	results, err := a.probe(ctx, names, opts, true)
	if err != nil {
		return "", "", err
	}
	if ctx.Err() != nil {
		return "", "", fmt.Errorf("%w; the config was not changed", ctx.Err())
	}
	a.printResults(results)
	best, ok := probe.Fastest(results)
	if !ok {
		return "", "", errors.New("no outbound is reachable; the config was not changed")
	}
	active := a.store.Active()
	for _, r := range results {
		if r.Name == active && best.Name != active && !probe.WorthSwitching(r, best) {
			return active, fmt.Sprintf("staying with %s: %s is not clearly faster", active, best.Name), nil
		}
	}
	return best.Name, "", nil
}
