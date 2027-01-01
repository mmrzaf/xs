package outbound_test

import (
	"testing"

	"xs/internal/outbound"
)

func TestDescribe(t *testing.T) {
	ob := parseDoc(t, `{
		"protocol": "vless",
		"settings": {"vnext": [{"address": "nl.example.com", "port": 443}]},
		"streamSettings": {"network": "ws", "security": "tls"}
	}`)
	info := outbound.Describe(ob)
	if info.Protocol != "vless" || info.Server != "nl.example.com:443" || info.Transport != "ws+tls" {
		t.Errorf("Describe = %+v", info)
	}

	trojan := parseDoc(t, `{"protocol": "trojan", "settings": {"servers": [{"address": "t.example", "port": 8443}]}}`)
	if info := outbound.Describe(trojan); info.Server != "t.example:8443" || info.Transport != "tcp" {
		t.Errorf("Describe(trojan) = %+v", info)
	}

	flat := parseDoc(t, `{"protocol": "vless", "settings": {"address": "f.example", "port": 1}}`)
	if info := outbound.Describe(flat); info.Server != "f.example:1" {
		t.Errorf("Describe(flat) = %+v", info)
	}

	wireguard := parseDoc(t, `{"protocol": "wireguard", "settings": {
		"address": ["10.0.0.2/32"], "peers": [{"endpoint": "wg.example:51820"}]}}`)
	if info := outbound.Describe(wireguard); info.Server != "wg.example:51820" || info.Transport != "udp" {
		t.Errorf("Describe(wireguard) = %+v, want the peer and not its own address", info)
	}

	for doc, want := range map[string]string{
		`{"protocol": "vless", "streamSettings": {"network": "raw", "security": "reality"}}`: "tcp+reality",
		`{"protocol": "masque", "streamSettings": {"method": "masque", "security": "tls"}}`:  "masque+tls",
		`{"protocol": "wireguard"}`: "udp",
	} {
		if got := outbound.Describe(parseDoc(t, doc)).Transport; got != want {
			t.Errorf("transport of %s = %q, want %q", doc, got, want)
		}
	}
}
