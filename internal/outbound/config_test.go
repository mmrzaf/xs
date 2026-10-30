package outbound

import (
	"testing"

	"xs/internal/jsonx"
	"xs/internal/testutil"
)

// parseDoc decodes a JSON object for use in tests.
func parseDoc(t *testing.T, src string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := jsonx.Decode([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestMergeConfig(t *testing.T) {
	base := parseDoc(t, `{
		"inbounds": [{"tag": "in", "port": 1080, "protocol": "socks"}],
		"outbounds": [
			{"tag": "direct", "protocol": "freedom"},
			{"tag": "proxy", "protocol": "vless"},
			{"tag": "block", "protocol": "blackhole"}
		]
	}`)
	before := jsonx.Canonical(base)
	ob := testutil.VLESSOutbound("new.example")

	cfg := Merge(base, ob)

	if jsonx.Canonical(base) != before {
		t.Error("Merge modified the base")
	}
	if _, tagged := ob["tag"]; tagged {
		t.Error("Merge modified the outbound")
	}
	outs := cfg["outbounds"].([]any)
	if len(outs) != 3 {
		t.Fatalf("outbounds = %d, want 3", len(outs))
	}
	testutil.Expect(t, cfg, "proxy", "outbounds", 0, "tag")
	testutil.Expect(t, cfg, "new.example", "outbounds", 0, "settings", "vnext", 0, "address")
	testutil.Expect(t, cfg, "direct", "outbounds", 1, "tag")
	testutil.Expect(t, cfg, "block", "outbounds", 2, "tag")
	testutil.Expect(t, cfg, 1080, "inbounds", 0, "port")
}

func TestMergeConfigWithoutBaseOutbounds(t *testing.T) {
	cfg := Merge(map[string]any{"log": map[string]any{}}, testutil.VLESSOutbound("x"))
	if outs := cfg["outbounds"].([]any); len(outs) != 1 {
		t.Errorf("outbounds = %d, want 1", len(outs))
	}
}

func TestExtractOutbound(t *testing.T) {
	full := parseDoc(t, `{"outbounds": [
		{"tag": "direct", "protocol": "freedom"},
		{"tag": "my-vless", "protocol": "vless"},
		{"tag": "block", "protocol": "blackhole"}
	]}`)
	ob, idx, ok := Extract(full)
	if !ok || idx != 1 || ob["tag"] != "my-vless" {
		t.Errorf("first non-local outbound: %v %d %v", ob, idx, ok)
	}

	tagged := parseDoc(t, `{"outbounds": [
		{"tag": "other", "protocol": "trojan"},
		{"tag": "proxy", "protocol": "vless"}
	]}`)
	if ob, idx, ok := Extract(tagged); !ok || idx != 1 || ob["protocol"] != "vless" {
		t.Errorf("proxy tag preferred: %v %d %v", ob, idx, ok)
	}

	bare := parseDoc(t, `{"protocol": "vless", "settings": {}}`)
	if _, idx, ok := Extract(bare); !ok || idx != -1 {
		t.Errorf("bare outbound: %d %v", idx, ok)
	}

	onlyLocal := parseDoc(t, `{"outbounds": [{"tag": "direct", "protocol": "freedom"}]}`)
	if _, _, ok := Extract(onlyLocal); ok {
		t.Error("a config with only local outbounds has no proxy outbound")
	}
	if _, _, ok := Extract(parseDoc(t, `{"inbounds": []}`)); ok {
		t.Error("a config without outbounds has no proxy outbound")
	}
}

func TestDeriveBase(t *testing.T) {
	cfg := parseDoc(t, `{
		"inbounds": [{"tag": "in"}],
		"outbounds": [
			{"tag": "vless-out", "protocol": "vless"},
			{"tag": "direct", "protocol": "freedom"}
		],
		"routing": {"rules": [
			{"outboundTag": "direct", "ip": ["geoip:private"]},
			{"outboundTag": "vless-out", "network": "tcp,udp"},
			{"outboundTag": "vless-out", "domain": ["geosite:google"]}
		]}
	}`)
	before := jsonx.Canonical(cfg)
	base, retargeted := DeriveBase(cfg, 0)
	if jsonx.Canonical(cfg) != before {
		t.Error("DeriveBase modified its input")
	}

	if retargeted != 2 {
		t.Errorf("retargeted = %d, want 2", retargeted)
	}
	outs := base["outbounds"].([]any)
	if len(outs) != 1 || jsonx.At(outs, 0, "tag") != "direct" {
		t.Errorf("base outbounds = %v", outs)
	}
	testutil.Expect(t, base, "direct", "routing", "rules", 0, "outboundTag")
	testutil.Expect(t, base, "proxy", "routing", "rules", 1, "outboundTag")
	testutil.Expect(t, base, "proxy", "routing", "rules", 2, "outboundTag")
	testutil.Expect(t, base, "in", "inbounds", 0, "tag")

	only := parseDoc(t, `{"outbounds": [{"tag": "proxy", "protocol": "vless"}]}`)
	base, retargeted = DeriveBase(only, 0)
	if _, has := base["outbounds"]; has || retargeted != 0 {
		t.Errorf("base = %v, retargeted = %d", base, retargeted)
	}
}
