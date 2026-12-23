// Package store manages the on-disk layout of an xs-managed Xray directory.
package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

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
// cannot rewrite config.json and config.json.prev at the same time. The
// returned function releases the lock. The directory itself carries the lock,
// so no extra file is left in the config directory.
func (s Store) Lock() (func(), error) {
	if err := s.ensureDir(); err != nil {
		return nil, err
	}
	f, err := os.Open(s.Dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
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
	sort.Strings(names)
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

// Load reads the traffic-carrying outbound of a stored profile.
func (s Store) Load(name string) (map[string]any, error) {
	p, err := s.LoadProfile(name)
	if err != nil {
		return nil, err
	}
	if p.Primary() == nil {
		return nil, fmt.Errorf("outbound %q is empty", name)
	}
	return p.Primary(), nil
}

// LoadProfile reads a stored profile, including any support outbounds.
func (s Store) LoadProfile(name string) (outbound.Profile, error) {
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
	p, ok := outbound.ProfileFromDoc(doc)
	if !ok {
		return outbound.Profile{}, fmt.Errorf("outbound %q has no valid outbounds", name)
	}
	if err := p.Validate(); err != nil {
		return outbound.Profile{}, fmt.Errorf("outbound %q: %w", name, err)
	}
	return p, nil
}

// Save stores a single outbound under name, tagged with outbound.Tag.
func (s Store) Save(name string, ob map[string]any, overwrite bool) error {
	return s.SaveProfile(name, outbound.Profile{Outbounds: []map[string]any{ob}}, overwrite)
}

// SaveProfile stores one profile. A single outbound keeps the legacy bare
// object format; a chain is stored as {"chain": [...]}. The first outbound is
// tagged proxy, and support outbounds keep their tags.
func (s Store) SaveProfile(name string, p outbound.Profile, overwrite bool) error {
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
	var doc any
	if len(p.Outbounds) == 1 {
		doc = outbound.WithTag(p.Outbounds[0])
	} else {
		chain := make([]any, 0, len(p.Outbounds))
		chain = append(chain, outbound.WithTag(p.Outbounds[0]))
		for _, ob := range p.Outbounds[1:] {
			chain = append(chain, ob)
		}
		doc = map[string]any{"chain": chain}
	}
	data, err := jsonx.Encode(doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.outboundsDir(), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o600)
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
	return writeFileAtomic(s.BasePath(), data, 0o600)
}

// ReadConfig returns config.json, or nil when it does not exist.
func (s Store) ReadConfig() ([]byte, error) { return readOptional(s.ConfigPath()) }

// ReadPrev returns config.json.prev, or nil when it does not exist.
func (s Store) ReadPrev() ([]byte, error) { return readOptional(s.PrevPath()) }

// WriteConfig replaces config.json atomically.
func (s Store) WriteConfig(data []byte) error { return s.writeAtomic(s.ConfigPath(), data) }

// WritePrev replaces config.json.prev atomically.
func (s Store) WritePrev(data []byte) error { return s.writeAtomic(s.PrevPath(), data) }

// ClearPrev removes config.json.prev, ignoring a missing file.
func (s Store) ClearPrev() error {
	err := os.Remove(s.PrevPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Stage writes data to a temporary file in the config directory and returns
// its path. The caller must remove it when done.
func (s Store) Stage(data []byte) (string, error) {
	if err := s.ensureDir(); err != nil {
		return "", err
	}
	return writeTemp(s.Dir, ".xs-*.json", data, 0o600)
}

func (s Store) writeAtomic(path string, data []byte) error {
	if err := s.ensureDir(); err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o600)
}

func (s Store) ensureDir() error {
	return os.MkdirAll(s.Dir, 0o700)
}

// Active returns the name of the stored outbound that config.json currently
// uses, or "" when there is no config.json or it matches no stored outbound.
// Nothing besides the files themselves is consulted.
func (s Store) Active() string {
	cfg, err := jsonx.ReadObject(s.ConfigPath())
	if err != nil {
		return ""
	}
	base, err := s.LoadBase()
	if err != nil {
		return ""
	}
	current := jsonx.Canonical(cfg)
	names, _ := s.List()
	for _, name := range names {
		if p, err := s.LoadProfile(name); err == nil && jsonx.Canonical(outbound.MergeProfile(base, p)) == current {
			return name
		}
	}
	return ""
}

// readOptional returns the file's content, or nil when it does not exist.
func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// writeTemp writes data to a temporary file in dir and returns its path. The
// file is left in place for the caller to rename or remove.
func writeTemp(dir, pattern string, data []byte, perm os.FileMode) (string, error) {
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
	if err := tmp.Chmod(perm); err != nil {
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
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := writeTemp(filepath.Dir(path), ".xs-*.tmp", data, perm)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
