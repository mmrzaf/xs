package outbound_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"xs/internal/jsonx"
	"xs/internal/outbound"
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

	cfg := outbound.Merge(base, outbound.Single(ob))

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
	cfg := outbound.Merge(map[string]any{"log": map[string]any{}}, outbound.Single(testutil.VLESSOutbound("x")))
	if outs := cfg["outbounds"].([]any); len(outs) != 1 {
		t.Errorf("outbounds = %d, want 1", len(outs))
	}
}

func TestReadProfile(t *testing.T) {
	cases := map[string]struct {
		doc  string
		want []string // protocols, nil when there is no proxy outbound
	}{
		"first non-local outbound": {`{"outbounds": [
			{"tag": "direct", "protocol": "freedom"},
			{"tag": "my-vless", "protocol": "vless"},
			{"tag": "block", "protocol": "blackhole"}]}`, []string{"vless"}},
		"proxy tag preferred": {`{"outbounds": [
			{"tag": "other", "protocol": "trojan"},
			{"tag": "proxy", "protocol": "vless"}]}`, []string{"vless"}},
		"with what it dials through": {`{"outbounds": [
			{"tag": "proxy", "protocol": "vless", "streamSettings": {"xhttpSettings": {"extra": {"downloadSettings": {"sockopt": {"dialerProxy": "hop"}}}}}},
			{"tag": "unrelated", "protocol": "trojan"},
			{"tag": "hop", "protocol": "masque", "proxySettings": {"tag": "last"}},
			{"tag": "last", "protocol": "freedom"}]}`, []string{"vless", "masque", "freedom"}},
		"bare outbound":  {`{"protocol": "vless", "settings": {}}`, []string{"vless"}},
		"chain":          {`{"chain": [{"protocol": "vless"}, {"tag": "hop", "protocol": "masque"}]}`, []string{"vless", "masque"}},
		"only local":     {`{"outbounds": [{"tag": "direct", "protocol": "freedom"}]}`, nil},
		"no outbounds":   {`{"inbounds": []}`, nil},
		"empty outbound": {`{"outbounds": []}`, nil},
	}
	for name, c := range cases {
		p, err := outbound.ReadProfile(parseDoc(t, c.doc))
		if c.want == nil {
			if !errors.Is(err, outbound.ErrNoProxy) {
				t.Errorf("%s: error = %v, want ErrNoProxy", name, err)
			}
			continue
		}
		var got []string
		for _, ob := range p.Outbounds {
			got = append(got, jsonx.Str(ob["protocol"]))
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, %v, want %v", name, got, err, c.want)
		}
	}
}

func TestReadProfileMissingDialer(t *testing.T) {
	_, err := outbound.ReadProfile(parseDoc(t, `{"outbounds": [
		{"tag": "proxy", "protocol": "vless", "streamSettings": {"sockopt": {"dialerProxy": "gone"}}}]}`))
	if err == nil || !strings.Contains(err.Error(), `"gone"`) {
		t.Errorf("error = %v, want the missing tag", err)
	}
}

func TestDeriveBaseLeavesSupportToTheProfile(t *testing.T) {
	cfg := parseDoc(t, `{
		"outbounds": [
			{"tag": "exit", "protocol": "vless", "streamSettings": {"sockopt": {"dialerProxy": "hop"}}},
			{"tag": "hop", "protocol": "masque", "streamSettings": {"sockopt": {"dialerProxy": "direct"}}},
			{"tag": "direct", "protocol": "freedom"}
		],
		"routing": {"rules": [{"outboundTag": "direct", "ip": ["geoip:private"]}]}
	}`)
	base, _ := outbound.DeriveBase(cfg)
	if got := outbound.Outbounds(base); len(got) != 1 || jsonx.At(got, 0, "tag") != "direct" {
		t.Errorf("base outbounds = %v, want only the one a rule uses", got)
	}

	// Together they generate what was imported, without a duplicate tag.
	p, err := outbound.ReadProfile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, ob := range outbound.Outbounds(outbound.Merge(base, p)) {
		tags = append(tags, jsonx.Str(jsonx.At(ob, "tag")))
	}
	if want := []string{"proxy", "hop", "direct"}; !reflect.DeepEqual(tags, want) {
		t.Errorf("merged tags = %v, want %v", tags, want)
	}
}

func TestUndefinedRoutes(t *testing.T) {
	base := parseDoc(t, `{
		"outbounds": [{"tag": "direct", "protocol": "freedom"}],
		"routing": {"rules": [{"outboundTag": "direct"}, {"outboundTag": "proxy"}, {"outboundTag": "blok"}, {"balancerTag": "b"}]}
	}`)
	if got := outbound.UndefinedRoutes(base); !reflect.DeepEqual(got, []string{"blok"}) {
		t.Errorf("UndefinedRoutes = %v", got)
	}
	if got := outbound.UndefinedRoutes(nil); got != nil {
		t.Errorf("UndefinedRoutes(nil) = %v", got)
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
	base, retargeted := outbound.DeriveBase(cfg)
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
	base, retargeted = outbound.DeriveBase(only)
	if _, has := base["outbounds"]; has || retargeted != 0 {
		t.Errorf("base = %v, retargeted = %d", base, retargeted)
	}
}
