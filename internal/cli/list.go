package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"text/tabwriter"

	"xs/internal/outbound"
)

func (a *app) cmdList(_ context.Context, args []string) error {
	flags := newFlags("ls")
	bare := flags.Bool("names", false, "print only the names, one per line")
	if err := a.parseNone(flags, args); err != nil {
		return err
	}
	names, err := a.store.List()
	if err != nil {
		return err
	}
	if *bare {
		for _, name := range names {
			fmt.Fprintln(a.out, name)
		}
		return nil
	}
	if len(names) == 0 {
		fmt.Fprintln(a.out, "no outbounds yet; add one with: xs add <vless-link>")
		return nil
	}
	active := a.store.Active()
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\tNAME\tPROTOCOL\tSERVER\tTRANSPORT")
	var errs []error
	for _, name := range names {
		profile, err := a.store.Load(name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		info := outbound.Describe(profile.Primary())
		if len(profile.Outbounds) > 1 {
			info.Transport += " +chain"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", activeMark(name, active), name,
			cmp.Or(info.Protocol, "-"), cmp.Or(info.Server, "-"), info.Transport)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	return errors.Join(errs...)
}

func activeMark(name, active string) string {
	if name == active {
		return "*"
	}
	return ""
}
