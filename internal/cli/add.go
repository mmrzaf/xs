package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"xs/internal/jsonx"
	"xs/internal/link"
	"xs/internal/outbound"
	"xs/internal/xray"
)

func (a *app) cmdAdd(ctx context.Context, args []string) error {
	flags := newFlags("add")
	force := flags.Bool("force", false, "replace an existing outbound with the same name")
	flags.BoolVar(force, "f", false, "shorthand for --force")
	pos, err := a.parse(flags, args)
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
		return usagef("expected [name] and one link, file or -")
	}

	profile, suggested, err := a.readSource(source)
	if err != nil {
		return err
	}
	if name == "" {
		name = suggested
	}
	if !outbound.ValidName(name) {
		return errors.New("cannot derive a valid name; pass one explicitly (letters, digits, '.', '_' and '-')")
	}
	unlock, err := a.store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	active := a.store.Active()
	if err := a.save(ctx, name, profile, *force); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "added %s\n", name)
	if name == active {
		fmt.Fprintf(a.out, "%s is in use; run 'xs use %s' to apply the change\n", name, name)
	}
	return nil
}

// save checks a profile with xray and stores it. Without an xray binary the
// check is left to the switch, which never skips it.
func (a *app) save(ctx context.Context, name string, profile outbound.Profile, force bool) error {
	config, err := jsonx.Encode(outbound.Merge(nil, profile))
	if err != nil {
		return err
	}
	staged, err := a.store.Stage(config)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	err = a.ctl.Test(ctx, staged)
	if errors.Is(err, xray.ErrNoBinary) {
		fmt.Fprintf(a.errOut, "%s was not checked: %v\n", name, err)
	} else if err != nil {
		return err
	}
	return a.store.Save(name, profile, force)
}

// readSource reads a profile from a share link, a JSON file, or standard input
// holding either. The second return value is a suggested name.
func (a *app) readSource(source string) (outbound.Profile, string, error) {
	stem := fileStem(source)
	var doc map[string]any
	var err error
	if source == "-" {
		var data []byte
		if data, err = io.ReadAll(a.in); err != nil {
			return outbound.Profile{}, "", err
		}
		// JSON may contain "://" too, but a link never starts with a brace.
		if text := strings.TrimSpace(string(data)); link.Is(text) && !strings.HasPrefix(text, "{") {
			return a.readLink(text)
		}
		stem = ""
		if err = jsonx.Decode(data, &doc); err != nil {
			err = fmt.Errorf("standard input is neither a share link nor a JSON object: %w", err)
		}
	} else if link.Is(source) {
		return a.readLink(source)
	} else {
		doc, err = jsonx.ReadObject(expandHome(source))
	}
	if err != nil {
		return outbound.Profile{}, "", err
	}
	profile, err := outbound.ReadProfile(doc)
	if err != nil {
		return outbound.Profile{}, "", fmt.Errorf("%s: %w", source, err)
	}
	return profile, outbound.SanitizeName(stem), nil
}

func (a *app) readLink(text string) (outbound.Profile, string, error) {
	parsed, err := link.Parse(text)
	if err != nil {
		return outbound.Profile{}, "", err
	}
	if len(parsed.Unknown) > 0 {
		fmt.Fprintf(a.errOut, "xs does not know these link parameters and ignored them: %s\n",
			strings.Join(parsed.Unknown, ", "))
	}
	return outbound.Single(parsed.Outbound), parsed.Name, nil
}
