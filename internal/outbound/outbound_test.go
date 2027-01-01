package outbound_test

import (
	"testing"

	"xs/internal/jsonx"
	"xs/internal/outbound"
)

func TestFlat(t *testing.T) {
	for in, want := range map[string]string{
		`{"protocol": "vless", "settings": {"vnext": [{"address": "a.example", "port": 443, "users": [{"id": "u", "flow": "f"}]}]}}`:   `{"protocol": "vless", "settings": {"address": "a.example", "port": 443, "id": "u", "flow": "f"}}`,
		`{"protocol": "trojan", "settings": {"servers": [{"address": "t.example", "port": 1, "password": "p"}]}}`:                      `{"protocol": "trojan", "settings": {"address": "t.example", "port": 1, "password": "p"}}`,
		`{"protocol": "socks", "settings": {"servers": [{"address": "s.example", "port": 1, "users": [{"user": "u", "pass": "p"}]}]}}`: `{"protocol": "socks", "settings": {"address": "s.example", "port": 1, "user": "u", "pass": "p"}}`,
	} {
		ob := parseDoc(t, in)
		before := jsonx.Canonical(ob)
		flat := outbound.Flat(ob)
		if got := jsonx.Canonical(flat); got != jsonx.Canonical(parseDoc(t, want)) {
			t.Errorf("Flat(%s) = %s, want %s", in, got, want)
		}
		if again := jsonx.Canonical(outbound.Flat(flat)); again != jsonx.Canonical(flat) {
			t.Errorf("Flat changes a flat outbound: %s", again)
		}
		if jsonx.Canonical(ob) != before {
			t.Errorf("Flat modified its input %s", before)
		}
	}
	for _, in := range []string{
		`{"protocol": "vless", "settings": {"vnext": [{"address": "a"}, {"address": "b"}]}}`,
		`{"protocol": "vless", "settings": {"vnext": [{"address": "a", "users": [{"id": "1"}, {"id": "2"}]}]}}`,
		`{"protocol": "dns", "settings": {"servers": [{"address": "a"}]}}`,
		`{"protocol": "freedom"}`,
	} {
		ob := parseDoc(t, in)
		if got := jsonx.Canonical(outbound.Flat(ob)); got != jsonx.Canonical(ob) {
			t.Errorf("Flat(%s) = %s, want it unchanged", in, got)
		}
	}
}
