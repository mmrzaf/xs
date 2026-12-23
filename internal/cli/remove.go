package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// cmdRemove deletes stored outbounds. A deleted outbound cannot be recovered,
// so an abbreviated name is answered with the command that spells it out.
func (a *app) cmdRemove(ctx context.Context, args []string) error {
	flags := newFlags("rm")
	force := flags.Bool("force", false, "remove the active outbound too")
	names, err := a.parse(flags, args)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return usagef("expected at least one outbound name")
	}
	unlock, err := a.store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	active := a.store.Active()
	var errs []error
	removed := map[string]bool{}
	for _, query := range names {
		name, err := a.store.Resolve(query)
		switch {
		case removed[query]:
		case err != nil:
			errs = append(errs, err)
		case !strings.EqualFold(name, query):
			errs = append(errs, fmt.Errorf("%q is not a full name; to remove %s: xs rm %s", query, name, name))
		case name == active && !*force:
			errs = append(errs, fmt.Errorf("%s is in use; to remove it anyway: xs rm --force %s", name, name))
		default:
			if err := a.store.Remove(name); err != nil {
				errs = append(errs, err)
				continue
			}
			removed[query] = true
			fmt.Fprintf(a.out, "removed %s\n", name)
			if name == active {
				fmt.Fprintln(a.out, "xray keeps running with it until the next switch")
			}
		}
	}
	return errors.Join(errs...)
}
