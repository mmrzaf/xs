package outbound

import "testing"

func TestProfileFromDocAndMerge(t *testing.T) {
	exit := map[string]any{
		"tag":      "exit",
		"protocol": "vless",
		"streamSettings": map[string]any{
			"network": "tcp",
			"sockopt": map[string]any{"dialerProxy": "warp"},
		},
	}
	warp := map[string]any{"tag": "warp", "protocol": "masque"}
	p, ok := ProfileFromDoc(map[string]any{"chain": []any{exit, warp}})
	if !ok || p.ChainLen() != 2 || p.Primary()["tag"] != "exit" {
		t.Fatalf("profile = %+v, ok=%v", p, ok)
	}

	base := map[string]any{
		"inbounds": []any{},
		"outbounds": []any{
			map[string]any{"tag": "proxy", "protocol": "freedom"},
			map[string]any{"tag": "direct", "protocol": "freedom"},
		},
	}
	cfg := MergeProfile(base, p)
	outs := cfg["outbounds"].([]any)
	if len(outs) != 3 {
		t.Fatalf("merged outbounds = %v", outs)
	}
	if outs[0].(map[string]any)["tag"] != "proxy" || outs[0].(map[string]any)["protocol"] != "vless" {
		t.Errorf("the exit must become the default proxy: %v", outs[0])
	}
	if outs[1].(map[string]any)["tag"] != "warp" || outs[2].(map[string]any)["tag"] != "direct" {
		t.Errorf("support/base order: %v", outs)
	}
}

func TestProfileFromDocRejectsBadShapes(t *testing.T) {
	for name, doc := range map[string]map[string]any{
		"empty chain":             {"chain": []any{}},
		"not an object":           {"chain": []any{"x"}},
		"object without protocol": {"chain": []any{map[string]any{"tag": "x"}}},
		"no chain or protocol":    {"tag": "x"},
	} {
		if _, ok := ProfileFromDoc(doc); ok {
			t.Errorf("%s: accepted %v", name, doc)
		}
	}
}
