package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"xs/internal/jsonx"
	"xs/internal/outbound"
	"xs/internal/store"
)

func (a *app) cmdImport(ctx context.Context, args []string) error {
	flags := newFlags("import")
	force := flags.Bool("force", false, "replace outbounds that already exist")
	files, err := a.parse(flags, args)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return usagef("expected at least one config file")
	}
	unlock, err := a.store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	im := importer{app: a, force: *force, active: a.store.Active(), known: map[string]string{}}
	names, err := a.store.List()
	if err != nil {
		return err
	}
	for _, name := range names {
		if p, err := a.store.Load(name); err == nil {
			im.known[p.Key()] = name
		}
	}
	if _, err := os.Stat(a.store.BasePath()); err == nil {
		im.haveBase = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	failed := 0
	for _, file := range a.generatedLast(files) {
		if err := im.add(ctx, file); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(a.errOut, "%s: %v\n", filepath.Base(file), err)
			failed++
		}
	}
	fmt.Fprintf(a.out, "imported %s\n", plural(im.imported, "outbound"))
	if !im.haveBase {
		fmt.Fprintln(a.out, "base.json does not exist; import a complete Xray config to create it")
	}
	if failed > 0 {
		return fmt.Errorf("%s could not be imported", plural(failed, "file"))
	}
	return nil
}

// importer is the state of one import run.
type importer struct {
	*app
	force    bool
	active   string            // name of the outbound in use
	known    map[string]string // profile key to stored name
	haveBase bool
	imported int
}

// add imports one file. Files that hold nothing new are reported and skipped.
func (im *importer) add(ctx context.Context, file string) error {
	label := filepath.Base(file)
	doc, err := jsonx.ReadObject(expandHome(file))
	if err != nil {
		return err
	}
	profile, err := outbound.ReadProfile(doc)
	if errors.Is(err, outbound.ErrNoProxy) {
		fmt.Fprintf(im.out, "%s: no proxy outbound, skipped\n", label)
		return nil
	}
	if err != nil {
		return err
	}

	if !im.haveBase && outbound.IsConfig(doc) {
		base, retargeted := outbound.DeriveBase(doc)
		if err := im.store.SaveBase(base); err != nil {
			return fmt.Errorf("cannot create base.json: %w", err)
		}
		im.haveBase = true
		fmt.Fprintf(im.out, "base.json: created from %s", label)
		if retargeted > 0 {
			fmt.Fprintf(im.out, " (%s now sent to %q)", plural(retargeted, "routing rule"), outbound.Tag)
		}
		fmt.Fprintln(im.out)
	}

	name := outbound.SanitizeName(fileStem(file))
	if name == "" {
		return fmt.Errorf("cannot derive a name; add it with: xs add <name> %s", file)
	}
	if other, dup := im.known[profile.Key()]; dup {
		fmt.Fprintf(im.out, "%s: same outbound as %q, skipped\n", label, other)
		return nil
	}
	if err := im.save(ctx, name, profile, im.force); errors.Is(err, store.ErrExists) {
		fmt.Fprintf(im.out, "%s: %v\n", label, err)
		return nil
	} else if err != nil {
		return err
	}
	im.known[profile.Key()] = name
	im.imported++
	fmt.Fprintf(im.out, "%s: imported as %s\n", label, name)
	if name == im.active {
		fmt.Fprintf(im.out, "%s is in use; run 'xs use %s' to apply the change\n", name, name)
	}
	return nil
}

// generatedLast moves the store's own config.json to the end of the list, so
// a hand-copied config.json is recognized as a duplicate of the file it was
// copied from instead of claiming its name.
func (a *app) generatedLast(files []string) []string {
	generated, err := os.Stat(a.store.ConfigPath())
	if err != nil {
		return files
	}
	var ordered, last []string
	for _, f := range files {
		if info, err := os.Stat(expandHome(f)); err == nil && os.SameFile(info, generated) {
			last = append(last, f)
			continue
		}
		ordered = append(ordered, f)
	}
	return append(ordered, last...)
}
