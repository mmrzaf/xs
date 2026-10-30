package outbound

import "testing"

func TestDescribe(t *testing.T) {
	ob := parseDoc(t, `{
		"protocol": "vless",
		"settings": {"vnext": [{"address": "nl.example.com", "port": 443}]},
		"streamSettings": {"network": "ws", "security": "tls"}
	}`)
	info := Describe(ob)
	if info.Protocol != "vless" || info.Server != "nl.example.com:443" || info.Transport != "ws+tls" {
		t.Errorf("Describe = %+v", info)
	}

	trojan := parseDoc(t, `{"protocol": "trojan", "settings": {"servers": [{"address": "t.example", "port": 8443}]}}`)
	if info := Describe(trojan); info.Server != "t.example:8443" || info.Transport != "tcp" {
		t.Errorf("Describe(trojan) = %+v", info)
	}

	flat := parseDoc(t, `{"protocol": "vless", "settings": {"address": "f.example", "port": 1}}`)
	if info := Describe(flat); info.Server != "f.example:1" {
		t.Errorf("Describe(flat) = %+v", info)
	}
}
