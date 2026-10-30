package cli

import (
	"flag"
	"fmt"
	"strings"

	"xs/internal/jsonx"
	"xs/internal/link"
	"xs/internal/outbound"
)

func (a *app) cmdAdd(args []string) error {
	flags := flag.NewFlagSet("add", flag.ContinueOnError)
	force := flags.Bool("force", false, "replace an existing outbound with the same name")
	flags.BoolVar(force, "f", false, "shorthand for --force")
	pos, err := a.parse("add [--force] [name] <vless-link|file>", flags, args)
	if err != nil {
		return err
	}

	var name, source string
	switch len(pos) {
	case 1:
		source = pos[0]
	case 2:
		name, source = pos[0], pos[1]
	default:
		return usagef("add: expected [name] <vless-link|file>")
	}

	ob, suggested, err := loadOutboundSource(source)
	if err != nil {
		return err
	}
	if name == "" {
		name = suggested
	}
	if !outbound.ValidName(name) {
		return fmt.Errorf("cannot derive a valid name; pass one explicitly (letters, digits, '.', '_' and '-')")
	}
	if err := a.store.Save(name, ob, *force); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "added %s\n", name)
	return nil
}

// loadOutboundSource reads an outbound from a share link or a JSON file (a
// complete Xray config or a bare outbound object). The second return value is
// a suggested name.
func loadOutboundSource(source string) (map[string]any, string, error) {
	if strings.Contains(source, "://") {
		return link.Parse(source)
	}
	doc, err := jsonx.ReadObject(expandHome(source))
	if err != nil {
		return nil, "", err
	}
	ob, _, ok := outbound.Extract(doc)
	if !ok {
		return nil, "", fmt.Errorf("%s: no proxy outbound found", source)
	}
	return ob, outbound.SanitizeName(fileStem(source)), nil
}
