package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// parse parses a command's flags. Flags may appear before, between and after
// positional arguments. It returns the positional arguments.
func (a *app) parse(synopsis string, flags *flag.FlagSet, args []string) ([]string, error) {
	flags.SetOutput(io.Discard)
	var positional []string
	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprintf(a.out, "Usage: xs %s\n", synopsis)
				flags.SetOutput(a.out)
				flags.PrintDefaults()
				return nil, errDone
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
