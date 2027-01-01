// Package store manages the on-disk layout of an xs-managed Xray directory.
package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"xs/internal/jsonx"
	"xs/internal/outbound"
)

// ErrExists marks a Save that would replace an existing outbound.
var ErrExists = errors.New("already exists")

// Store is the on-disk layout of an xs-managed Xray directory:
//
//	base.json            config without the proxy outbound
//	outbounds/<name>.json one outbound object per file
//	config.json          generated config read by the xray service
//	config.json.prev     the config that was active before the last switch
type Store struct {
	Dir string
}

func (s Store) BasePath() string   { return filepath.Join(s.Dir, "base.json") }
func (s Store) ConfigPath() string { return filepath.Join(s.Dir, "config.json") }
func (s Store) PrevPath() string   { return filepath.Join(s.Dir, "config.json.prev") }

func (s Store) outboundsDir() string { return filepath.Join(s.Dir, "outbounds") }

// Lock takes an exclusive lock on the config directory so two xs processes
// cannot change it at the same time, and waits for the other one until ctx is
// cancelled. The returned function releases the lock. The directory itself
// carries the lock, so no extra file is left in it.
func (s Store) Lock(ctx context.Context) (func(), error) {
	if err := s.ensureDir(); err != nil {
		return nil, err
	}
	f, err := os.Open(s.Dir)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("cannot lock %s: %w", s.Dir, err)
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf("waiting for another xs to finish: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (s Store) outboundPath(name string) string {
	return filepath.Join(s.outboundsDir(), name+".json")
}

// List returns the names of all stored outbounds in alphabetical order.
func (s Store) List() ([]string, error) {
	entries, err := os.ReadDir(s.outboundsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && !e.IsDir() && outbound.ValidName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// Resolve returns the stored outbound name matching query. An exact name wins,
// then a unique case-insensitive exact match, then a unique case-insensitive
// substring match. Ambiguous matches are an error that lists the candidates.
func (s Store) Resolve(query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("empty outbound name")
	}
	names, err := s.List()
	if err != nil {
		return "", err
	}
	for _, name := range names {
		if name == query {
			return name, nil
		}
	}
	folded := strings.ToLower(query)
	var exact, partial []string
	for _, name := range names {
		lower := strings.ToLower(name)
		switch {
		case lower == folded:
			exact = append(exact, name)
		case strings.Contains(lower, folded):
			partial = append(partial, name)
		}
	}
	switch {
	case len(exact) == 1:
		return exact[0], nil
	case len(exact) > 1:
		return "", ambiguousName(query, exact)
	case len(partial) == 1:
		return partial[0], nil
	case len(partial) > 1:
		return "", ambiguousName(query, partial)
	default:
		return "", fmt.Errorf("unknown outbound %q (no stored name matches; see: xs ls)", query)
	}
}

func ambiguousName(query string, names []string) error {
	return fmt.Errorf("%q matches more than one outbound:\n  %s\nuse a longer name",
		query, strings.Join(names, "\n  "))
}

// Load reads a stored profile.
func (s Store) Load(name string) (outbound.Profile, error) {
	if !outbound.ValidName(name) {
		return outbound.Profile{}, fmt.Errorf("invalid outbound name %q", name)
	}
	doc, err := jsonx.ReadObject(s.outboundPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return outbound.Profile{}, fmt.Errorf("unknown outbound %q (see: xs ls)", name)
	}
	if err != nil {
		return outbound.Profile{}, err
	}
	if outbound.IsConfig(doc) {
		return outbound.Profile{}, fmt.Errorf("outbound %q is a complete Xray config; add it with: xs add", name)
	}
	p, err := outbound.ReadProfile(doc)
	if err != nil {
		return outbound.Profile{}, fmt.Errorf("outbound %q: %w", name, err)
	}
	return p, nil
}

// Save stores a profile under name. An existing one is only replaced when
// overwrite is set; the caller holds the lock.
func (s Store) Save(name string, p outbound.Profile, overwrite bool) error {
	if !outbound.ValidName(name) {
		return fmt.Errorf("invalid outbound name %q (use letters, digits, '.', '_' and '-')", name)
	}
	if err := p.Validate(); err != nil {
		return err
	}
	path := s.outboundPath(name)
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("outbound %q %w (use --force to replace it)", name, ErrExists)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	data, err := jsonx.Encode(p.Doc())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.outboundsDir(), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// Remove deletes a stored outbound.
func (s Store) Remove(name string) error {
	if !outbound.ValidName(name) {
		return fmt.Errorf("invalid outbound name %q", name)
	}
	err := os.Remove(s.outboundPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("unknown outbound %q", name)
	}
	return err
}

// Rename gives a stored outbound another name, which must be free.
func (s Store) Rename(from, to string) error {
	if !outbound.ValidName(to) {
		return fmt.Errorf("invalid outbound name %q (use letters, digits, '.', '_' and '-')", to)
	}
	if _, err := os.Stat(s.outboundPath(to)); err == nil {
		return fmt.Errorf("outbound %q %w", to, ErrExists)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(s.outboundPath(from), s.outboundPath(to))
}

// LoadBase reads base.json.
func (s Store) LoadBase() (map[string]any, error) {
	base, err := jsonx.ReadObject(s.BasePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s not found; create it with: xs import <config.json>", s.BasePath())
	}
	return base, err
}

// SaveBase writes base.json.
func (s Store) SaveBase(base map[string]any) error {
	data, err := jsonx.Encode(base)
	if err != nil {
		return err
	}
	if err := s.ensureDir(); err != nil {
		return err
	}
	return writeFileAtomic(s.BasePath(), data)
}

// ReadConfig returns config.json, or nil when it does not exist.
func (s Store) ReadConfig() ([]byte, error) { return readOptional(s.ConfigPath()) }

// ReadPrev returns config.json.prev, or nil when it does not exist.
func (s Store) ReadPrev() ([]byte, error) { return readOptional(s.PrevPath()) }

// WriteConfig replaces config.json, or removes it when data is nil.
func (s Store) WriteConfig(data []byte) error { return s.writeOptional(s.ConfigPath(), data) }

// WritePrev replaces config.json.prev, or removes it when data is nil.
func (s Store) WritePrev(data []byte) error { return s.writeOptional(s.PrevPath(), data) }

// Stage writes data to a temporary file in the config directory and returns
// its path. The caller must remove it when done.
func (s Store) Stage(data []byte) (string, error) {
	if err := s.ensureDir(); err != nil {
		return "", err
	}
	return writeTemp(s.Dir, ".xs-*.json", data)
}

func (s Store) writeOptional(path string, data []byte) error {
	if data == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := s.ensureDir(); err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

func (s Store) ensureDir() error {
	return os.MkdirAll(s.Dir, 0o700)
}

// Active returns the name of the stored outbound that config.json currently
// uses, or "" when there is no config.json or it matches no stored outbound.
// Only the outbounds are compared: an edited base.json does not change which
// server is in use. When a profile is the beginning of a chain that matches
// too, the chain is the one in use.
func (s Store) Active() string {
	cfg, err := jsonx.ReadObject(s.ConfigPath())
	if err != nil {
		return ""
	}
	current := slices.Clone(outbound.Outbounds(cfg))
	for i, ob := range current {
		if ob, ok := ob.(map[string]any); ok {
			current[i] = outbound.Flat(ob)
		}
	}
	names, _ := s.List()
	active, longest := "", 0
	for _, name := range names {
		p, err := s.Load(name)
		if err != nil {
			continue
		}
		list := p.Tagged()
		if len(list) > longest && len(list) <= len(current) &&
			jsonx.Canonical(list) == jsonx.Canonical(current[:len(list)]) {
			active, longest = name, len(list)
		}
	}
	return active
}

// Generate returns the config.json for a stored outbound.
func (s Store) Generate(name string) ([]byte, error) {
	p, err := s.Load(name)
	if err != nil {
		return nil, err
	}
	base, err := s.LoadBase()
	if err != nil {
		return nil, err
	}
	if _, missing := p.WithDialers(outbound.Outbounds(base)); len(missing) > 0 {
		return nil, fmt.Errorf("outbound %q dials through %q, which neither it nor base.json defines", name, missing[0])
	}
	return jsonx.Encode(outbound.Merge(base, p))
}

// readOptional returns the file's content, or nil when it does not exist.
func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// writeTemp writes data to a temporary file in dir, readable by the owner only,
// and returns its path. The file is left in place for the caller to rename or
// remove.
func writeTemp(dir, pattern string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	fail := func(err error) (string, error) {
		tmp.Close()
		os.Remove(name)
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// writeFileAtomic writes data to a temporary file next to path and renames it
// into place, so readers never see a partial file.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := writeTemp(filepath.Dir(path), ".xs-*.tmp", data)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
