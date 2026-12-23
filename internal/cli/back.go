package cli

import (
	"context"
	"errors"
	"fmt"
)

func (a *app) cmdBack(ctx context.Context, args []string) error {
	var check checkOptions
	flags := newFlags("back")
	check.register(flags)
	if err := a.parseNone(flags, args); err != nil {
		return err
	}
	if err := check.validate(flags); err != nil {
		return err
	}
	restarted, err := a.newSwitcher(check).Apply(ctx, func() ([]byte, error) {
		prev, err := a.store.ReadPrev()
		if err == nil && prev == nil {
			err = errors.New("there is no previous config to go back to")
		}
		return prev, err
	})
	if err != nil {
		return err
	}
	message := "restored the previous config"
	if !restarted {
		message = "the previous config is the same as the current one"
	}
	if name := a.store.Active(); name != "" {
		message += fmt.Sprintf(" (using %s)", name)
	}
	fmt.Fprintln(a.out, message)
	return nil
}
