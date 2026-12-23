package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// newFlags returns the flag set of a command. The name must have an entry in
// synopses.
func newFlags(command string) *flag.FlagSet {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return flags
}

// parse parses a command's flags. Flags may appear before, between and after
// positional arguments. It returns the positional arguments.
func (a *app) parse(flags *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprintf(a.out, "usage: xs %s\n", synopses[flags.Name()])
				flags.SetOutput(a.out)
				flags.PrintDefaults()
				return nil, errHelpShown
			}
			return nil, usagef("%v", err)
		}
		args = flags.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

// parseNone parses the flags of a command that takes no arguments.
func (a *app) parseNone(flags *flag.FlagSet, args []string) error {
	positional, err := a.parse(flags, args)
	if err == nil && len(positional) > 0 {
		return usagef("%s takes no arguments", flags.Name())
	}
	return err
}

// givenOf returns the first flag that was set on the command line and belongs
// to group, or "" when there is none.
func givenOf(flags, group *flag.FlagSet) string {
	given := ""
	flags.Visit(func(f *flag.Flag) {
		if given == "" && group.Lookup(f.Name) != nil {
			given = f.Name
		}
	})
	return given
}
