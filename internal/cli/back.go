package cli

import (
	"errors"
	"flag"
	"fmt"
)

func (a *app) cmdBack(args []string) error {
	flags := flag.NewFlagSet("back", flag.ContinueOnError)
	checkFlag := flags.Bool("check", false, "wait for the service and verify that it passes traffic after switching")
	pos, err := a.parse("back [--check]", flags, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("back takes no arguments")
	}
	prev, err := a.store.ReadPrev()
	if err != nil {
		return err
	}
	if prev == nil {
		return errors.New("there is no previous config to go back to")
	}
	if _, err := a.newSwitcher(*checkFlag).Apply(prev); err != nil {
		return err
	}
	if name := a.store.Active(); name != "" {
		fmt.Fprintf(a.out, "restored the previous config (now using %s)\n", name)
	} else {
		fmt.Fprintln(a.out, "restored the previous config")
	}
	return nil
}
