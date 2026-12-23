package cli

import (
	"cmp"
	"flag"
	"fmt"
	"text/tabwriter"

	"xs/internal/outbound"
)

func (a *app) cmdList(args []string) error {
	flags := flag.NewFlagSet("ls", flag.ContinueOnError)
	pos, err := a.parse("ls", flags, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("ls takes no arguments")
	}
	names, err := a.store.List()
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Fprintln(a.out, "no outbounds yet; add one with: xs add <vless-link>")
		return nil
	}
	active := a.store.Active()
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\tNAME\tPROTOCOL\tSERVER\tTRANSPORT")
	for _, name := range names {
		profile, err := a.store.LoadProfile(name)
		if err != nil {
			fmt.Fprintf(a.errOut, "xs: %v\n", err)
			continue
		}
		info := outbound.Describe(profile.Primary())
		if profile.ChainLen() > 1 {
			info.Transport += " +chain"
		}
		mark := ""
		if name == active {
			mark = "*"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", mark, name,
			cmp.Or(info.Protocol, "-"), cmp.Or(info.Server, "-"), info.Transport)
	}
	return tw.Flush()
}
