package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"xs/internal/jsonx"
	"xs/internal/outbound"
	"xs/internal/testutil"
)

func TestLockIsExclusive(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	unlock, err := s.Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		unlock2, err := s.Lock(context.Background())
		if err != nil {
			t.Error(err)
			close(done)
			return
		}
		unlock2()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("a second Lock returned while the first was held")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a second Lock did not return after unlock")
	}
}

// Files written by hand or by an older xs keep their servers in a list.
func TestActiveInTheListForm(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	const old = `{"tag": "proxy", "protocol": "vless", "settings": {"vnext": [{"address": "a.example", "port": 443, "users": [{"id": "u"}]}]}}`
	if err := s.Save("other", testutil.Server("b.example"), false); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		s.outboundPath("a"): old,
		s.ConfigPath():      `{"outbounds": [` + old + `]}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if active := s.Active(); active != "a" {
		t.Errorf("Active = %q, want a", active)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	s := Store{Dir: t.TempDir()}

	if names, err := s.List(); err != nil || len(names) != 0 {
		t.Fatalf("empty store: %v %v", names, err)
	}
	if err := s.Save("b", testutil.Server("b.example"), false); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("a", testutil.Server("a.example"), false); err != nil {
		t.Fatal(err)
	}
	if names, _ := s.List(); !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Errorf("List = %v", names)
	}

	// Stored outbounds always carry the proxy tag.
	p, err := s.Load("a")
	if err != nil {
		t.Fatal(err)
	}
	testutil.Expect(t, p.Primary(), "proxy", "tag")
	testutil.Expect(t, p.Primary(), "a.example", "settings", "address")

	err = s.Save("a", testutil.Server("other.example"), false)
	if !errors.Is(err, ErrExists) {
		t.Errorf("duplicate Save error = %v", err)
	}
	if err := s.Save("a", testutil.Server("other.example"), true); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Load("a")
	testutil.Expect(t, p.Primary(), "other.example", "settings", "address")

	if err := s.Save("../evil", testutil.Server("x"), true); err == nil {
		t.Error("path traversal in a name must be rejected")
	}
	if _, err := s.Load("missing"); err == nil || !strings.Contains(err.Error(), "unknown outbound") {
		t.Errorf("Load(missing) error = %v", err)
	}

	if err := s.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("a"); err == nil {
		t.Error("removing twice must fail")
	}
	if names, _ := s.List(); !reflect.DeepEqual(names, []string{"b"}) {
		t.Errorf("List after remove = %v", names)
	}

	info, err := os.Stat(filepath.Join(s.Dir, "outbounds", "b.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("outbound file mode = %v", info.Mode().Perm())
	}
}

func TestChainProfileRoundTrip(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	chain := outbound.Profile{Outbounds: []map[string]any{
		{"tag": "exit", "protocol": "vless", "settings": map[string]any{}},
		{"tag": "warp", "protocol": "masque", "settings": map[string]any{}},
	}}
	if err := s.Save("warp-chain", chain, false); err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.ReadObject(filepath.Join(s.Dir, "outbounds", "warp-chain.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := doc["chain"].([]any)
	if !ok || len(raw) != 2 {
		t.Fatalf("stored chain = %v", doc)
	}
	testutil.Expect(t, doc, "proxy", "chain", 0, "tag")

	loaded, err := s.Load("warp-chain")
	if err != nil || len(loaded.Outbounds) != 2 || loaded.Primary()["tag"] != "proxy" {
		t.Fatalf("Load = %+v, %v", loaded, err)
	}

	base := map[string]any{"inbounds": []any{}}
	if err := s.SaveBase(base); err != nil {
		t.Fatal(err)
	}
	cfg, err := jsonx.Encode(outbound.Merge(base, loaded))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.ConfigPath(), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.Active(); got != "warp-chain" {
		t.Errorf("Active = %q, want warp-chain", got)
	}
}

func TestActive(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for _, name := range []string{"a", "b"} {
		if err := s.Save(name, testutil.Server(name+".example"), false); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Active(); got != "" {
		t.Errorf("no config.json: Active = %q", got)
	}

	base := map[string]any{"inbounds": []any{}}
	if err := s.SaveBase(base); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		data, err := s.Generate(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.ConfigPath(), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := s.Active(); got != name {
			t.Errorf("Active = %q, want %q", got, name)
		}
	}

	// Editing base.json does not change which outbound is in use.
	if err := s.SaveBase(map[string]any{"log": map[string]any{"loglevel": "info"}}); err != nil {
		t.Fatal(err)
	}
	if got := s.Active(); got != "b" {
		t.Errorf("Active = %q after base.json was edited, want b", got)
	}

	// The chain, not the profile that is its first outbound alone.
	chain := testutil.Server("b.example")
	chain.Outbounds = append(chain.Outbounds, map[string]any{"tag": "hop", "protocol": "masque"})
	if err := s.Save("z-chain", chain, false); err != nil {
		t.Fatal(err)
	}
	if got := s.Active(); got != "b" {
		t.Errorf("Active = %q, want b: the config has no hop", got)
	}
	data, err := s.Generate("z-chain")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WriteConfig(data); err != nil {
		t.Fatal(err)
	}
	if got := s.Active(); got != "z-chain" {
		t.Errorf("Active = %q, want z-chain", got)
	}

	// A config whose proxy outbound matches no stored outbound.
	other, _ := jsonx.Encode(outbound.Merge(base, testutil.Server("elsewhere.example")))
	if err := os.WriteFile(s.ConfigPath(), other, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.Active(); got != "" {
		t.Errorf("unknown outbound: Active = %q", got)
	}
}

func TestResolve(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for _, name := range []string{"Amber", "AmberX", "copper3-20417", "harbor-42-reality", "harbor-42-xhttp"} {
		if err := s.Save(name, testutil.Server(name+".example"), false); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		query   string
		want    string
		wantErr string
	}{
		{"Amber", "Amber", ""},
		{"amber", "Amber", ""},
		{"AMBER", "Amber", ""},
		{"copper", "copper3-20417", ""},
		{"20417", "copper3-20417", ""},
		{"42-r", "harbor-42-reality", ""},
		{"42-x", "harbor-42-xhttp", ""},
		{"  harbor-42-x  ", "harbor-42-xhttp", ""},
		{"ambe", "", "matches more than one outbound"},
		{"42", "", "matches more than one outbound"},
		{"harbor", "", "matches more than one outbound"},
		{"missing", "", "unknown outbound"},
		{"", "", "empty outbound name"},
	}
	for _, tt := range tests {
		got, err := s.Resolve(tt.query)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Resolve(%q) error = %v, want it to contain %q", tt.query, err, tt.wantErr)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("Resolve(%q) = %q, %v, want %q", tt.query, got, err, tt.want)
		}
	}
}

func TestLockStopsWaitingWhenInterrupted(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	unlock, err := s.Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Lock(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Lock = %v", err)
	}
}

func TestGenerateRefusesMissingDialer(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	p := testutil.Server("a.example")
	p.Primary()["streamSettings"] = map[string]any{"sockopt": map[string]any{"dialerProxy": "hop"}}
	if err := s.Save("a", p, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBase(map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Generate("a"); err == nil || !strings.Contains(err.Error(), `"hop"`) {
		t.Errorf("Generate = %v, want the missing tag", err)
	}
	// base.json may define the hop.
	if err := s.SaveBase(map[string]any{"outbounds": []any{map[string]any{"tag": "hop", "protocol": "freedom"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Generate("a"); err != nil {
		t.Errorf("Generate = %v", err)
	}
}
