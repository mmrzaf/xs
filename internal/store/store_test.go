package store

import (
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
	unlock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		unlock2, err := s.Lock()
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

func TestStoreRoundTrip(t *testing.T) {
	s := Store{Dir: t.TempDir()}

	if names, err := s.List(); err != nil || len(names) != 0 {
		t.Fatalf("empty store: %v %v", names, err)
	}
	if err := s.Save("b", testutil.VLESSOutbound("b.example"), false); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("a", testutil.VLESSOutbound("a.example"), false); err != nil {
		t.Fatal(err)
	}
	if names, _ := s.List(); !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Errorf("List = %v", names)
	}

	// Stored outbounds always carry the proxy tag.
	ob, err := s.Load("a")
	if err != nil {
		t.Fatal(err)
	}
	testutil.Expect(t, ob, "proxy", "tag")
	testutil.Expect(t, ob, "a.example", "settings", "vnext", 0, "address")

	err = s.Save("a", testutil.VLESSOutbound("other.example"), false)
	if !errors.Is(err, ErrExists) {
		t.Errorf("duplicate Save error = %v", err)
	}
	if err := s.Save("a", testutil.VLESSOutbound("other.example"), true); err != nil {
		t.Fatal(err)
	}
	ob, _ = s.Load("a")
	testutil.Expect(t, ob, "other.example", "settings", "vnext", 0, "address")

	if err := s.Save("../evil", testutil.VLESSOutbound("x"), true); err == nil {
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
	if err := s.SaveProfile("warp-chain", chain, false); err != nil {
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

	loaded, err := s.LoadProfile("warp-chain")
	if err != nil || loaded.ChainLen() != 2 || loaded.Primary()["tag"] != "proxy" {
		t.Fatalf("LoadProfile = %+v, %v", loaded, err)
	}
	if primary, err := s.Load("warp-chain"); err != nil || primary["tag"] != "proxy" {
		t.Fatalf("Load = %+v, %v", primary, err)
	}

	base := map[string]any{"inbounds": []any{}}
	if err := s.SaveBase(base); err != nil {
		t.Fatal(err)
	}
	cfg, err := jsonx.Encode(outbound.MergeProfile(base, loaded))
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
		if err := s.Save(name, testutil.VLESSOutbound(name+".example"), false); err != nil {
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
		ob, _ := s.Load(name)
		data, err := jsonx.Encode(outbound.Merge(base, ob))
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

	// A config whose proxy outbound matches no stored outbound.
	other, _ := jsonx.Encode(outbound.Merge(base, testutil.VLESSOutbound("elsewhere.example")))
	if err := os.WriteFile(s.ConfigPath(), other, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.Active(); got != "" {
		t.Errorf("unknown outbound: Active = %q", got)
	}
}

func TestResolve(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for _, name := range []string{"Germany", "GermanyF", "drnet3-74986", "zardasht-155-reality", "zardasht-155-xhttp"} {
		if err := s.Save(name, testutil.VLESSOutbound(name+".example"), false); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		query   string
		want    string
		wantErr string
	}{
		{"Germany", "Germany", ""},
		{"germany", "Germany", ""},
		{"GERMANY", "Germany", ""},
		{"drnet", "drnet3-74986", ""},
		{"74986", "drnet3-74986", ""},
		{"155-r", "zardasht-155-reality", ""},
		{"155-x", "zardasht-155-xhttp", ""},
		{"  zardasht-155-x  ", "zardasht-155-xhttp", ""},
		{"german", "", "matches more than one outbound"},
		{"155", "", "matches more than one outbound"},
		{"zardasht", "", "matches more than one outbound"},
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
