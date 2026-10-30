package cli

import (
	"errors"
	"flag"
	"fmt"
)

func (a *app) cmdRemove(args []string) error {
	flags := flag.NewFlagSet("rm", flag.ContinueOnError)
	force := flags.Bool("force", false, "remove the active outbound too")
	names, err := a.parse("rm [--force] <name>...", flags, args)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return usagef("rm: expected at least one outbound name")
	}
	active := a.store.Active()
	var errs []error
	seen := map[string]bool{}
	for _, query := range names {
		name, err := a.store.Resolve(query)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		if name == active && !*force {
			errs = append(errs, fmt.Errorf("refusing to remove the active outbound %q (use --force)", name))
			continue
		}
		if err := a.store.Remove(name); err != nil {
			errs = append(errs, err)
			continue
		}
		fmt.Fprintf(a.out, "removed %s\n", name)
		if name == active {
			fmt.Fprintln(a.out, "note: xray keeps running with its current config; the removed outbound is no longer stored")
		}
	}
	return errors.Join(errs...)
}
