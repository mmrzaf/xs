package outbound

import (
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for _, name := range []string{"a", "nl-1", "de_ws.cdn", "A1", strings.Repeat("a", 64)} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false", name)
		}
	}
	for _, name := range []string{"", "-a", ".a", "a b", "a/b", "../x", strings.Repeat("a", 65), "é"} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true", name)
		}
	}

	tests := map[string]string{
		"NL Reality 1":   "NL-Reality-1",
		"  --x--  ":      "x",
		"a/b\\c":         "a-b-c",
		"🇩🇪":             "",
		".hidden":        "hidden",
		"ok.name_1-2":    "ok.name_1-2",
		"nl.example.com": "nl.example.com",
	}
	for in, want := range tests {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SanitizeName(strings.Repeat("a", 100)); len(got) != 64 || !ValidName(got) {
		t.Errorf("long name not truncated: %q", got)
	}
}
