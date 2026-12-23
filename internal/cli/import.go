package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"xs/internal/jsonx"
	"xs/internal/outbound"
	"xs/internal/store"
)

func (a *app) cmdImport(args []string) error {
	flags := flag.NewFlagSet("import", flag.ContinueOnError)
	force := flags.Bool("force", false, "replace outbounds that already exist")
	files, err := a.parse("import [--force] <config.json>...", flags, args)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return usagef("import: expected at least one config file")
	}
	files = a.generatedLast(files)

	// Outbounds already stored, so identical ones are not imported twice.
	known := map[string]string{}
	existing, err := a.store.List()
	if err != nil {
		return err
	}
	for _, name := range existing {
		if p, err := a.store.LoadProfile(name); err == nil {
			known[outbound.ProfileKey(p)] = name
		}
	}
	haveBase := false
	if _, err := os.Stat(a.store.BasePath()); err == nil {
		haveBase = true
	}

	imported, failed := 0, 0
	for _, file := range files {
		label := filepath.Base(file)
		doc, err := jsonx.ReadObject(expandHome(file))
		if err != nil {
			fmt.Fprintf(a.out, "%s: failed: %v\n", label, err)
			failed++
			continue
		}
		ob, idx, ok := outbound.Extract(doc)
		if !ok {
			fmt.Fprintf(a.out, "%s: no proxy outbound, skipped\n", label)
			continue
		}

		if !haveBase && idx >= 0 {
			base, retargeted := outbound.DeriveBase(doc, idx)
			if err := a.store.SaveBase(base); err != nil {
				fmt.Fprintf(a.out, "%s: cannot create base.json: %v\n", label, err)
				failed++
				continue
			}
			haveBase = true
			note := ""
			if retargeted > 0 {
				note = fmt.Sprintf(" (%d routing rule(s) now point at %q)", retargeted, outbound.Tag)
			}
			fmt.Fprintf(a.out, "base.json: created from %s%s\n", label, note)
		}

		name := outbound.SanitizeName(fileStem(file))
		if name == "" {
			fmt.Fprintf(a.out, "%s: cannot derive a name, add it with: xs add <name> %s\n", label, file)
			failed++
			continue
		}
		profile := outbound.Profile{Outbounds: []map[string]any{ob}}
		if other, dup := known[outbound.ProfileKey(profile)]; dup {
			fmt.Fprintf(a.out, "%s: same outbound as %q, skipped\n", label, other)
			continue
		}
		if err := a.store.Save(name, ob, *force); err != nil {
			fmt.Fprintf(a.out, "%s: %v\n", label, err)
			if !errors.Is(err, store.ErrExists) {
				failed++
			}
			continue
		}
		known[outbound.ProfileKey(profile)] = name
		imported++
		fmt.Fprintf(a.out, "%s: imported as %s\n", label, name)
	}

	fmt.Fprintf(a.out, "%d outbound(s) imported\n", imported)
	if !haveBase {
		fmt.Fprintln(a.out, "note: base.json does not exist; import a complete Xray config to create it")
	}
	if failed > 0 {
		return fmt.Errorf("%d file(s) could not be imported", failed)
	}
	return nil
}

// generatedLast moves the store's own config.json to the end of the list, so
// a hand-copied config.json is recognized as a duplicate of the file it was
// copied from instead of claiming its name.
func (a *app) generatedLast(files []string) []string {
	generated, _ := os.Stat(a.store.ConfigPath())
	ordered := make([]string, 0, len(files))
	var last []string
	for _, f := range files {
		if info, err := os.Stat(expandHome(f)); err == nil && generated != nil && os.SameFile(info, generated) {
			last = append(last, f)
			continue
		}
		ordered = append(ordered, f)
	}
	return append(ordered, last...)
}
