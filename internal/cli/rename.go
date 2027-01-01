package cli

import (
	"context"
	"fmt"
)

// cmdRename renames a stored outbound. The running service is not involved: the
// active outbound is recognized by its content, not by its name.
func (a *app) cmdRename(ctx context.Context, args []string) error {
	names, err := a.parse(newFlags("mv"), args)
	if err != nil {
		return err
	}
	if len(names) != 2 {
		return usagef("expected the outbound and its new name")
	}
	unlock, err := a.store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	from, err := a.store.Resolve(names[0])
	if err != nil {
		return err
	}
	if err := a.store.Rename(from, names[1]); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "renamed %s to %s\n", from, names[1])
	return nil
}
