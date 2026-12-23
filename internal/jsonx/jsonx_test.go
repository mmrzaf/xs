package jsonx

import (
	"encoding/json"
	"testing"
)

func TestStripComments(t *testing.T) {
	src := `{
  // line comment
  # another "kind"
  "url": "http://example.com/a//b#c", /* block
  comment */ "quote": "say \"//\" loudly",
  "n": 1 // trailing
}`
	var doc map[string]any
	if err := Decode([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc["url"]; got != "http://example.com/a//b#c" {
		t.Errorf("url = %v", got)
	}
	if got := doc["quote"]; got != `say "//" loudly` {
		t.Errorf("quote = %v", got)
	}
	if got := doc["n"]; got != json.Number("1") {
		t.Errorf("n = %v", got)
	}
}

func TestDecodeKeepsNumbers(t *testing.T) {
	var doc map[string]any
	if err := Decode([]byte(`{"big": 12345678901234567890, "port": 443}`), &doc); err != nil {
		t.Fatal(err)
	}
	out, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	var again map[string]any
	if err := Decode(out, &again); err != nil {
		t.Fatal(err)
	}
	if Str(again["big"]) != "12345678901234567890" || Str(again["port"]) != "443" {
		t.Errorf("numbers changed: %s", out)
	}
}

func TestDecodeRejectsTrailingData(t *testing.T) {
	var doc map[string]any
	if err := Decode([]byte(`{"a":1} {"b":2}`), &doc); err == nil {
		t.Error("expected an error for trailing data")
	}
}

func TestEncodeDoesNotEscapeHTML(t *testing.T) {
	out, err := Encode(map[string]any{"path": "/a?x=1&y=<2>"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"path\": \"/a?x=1&y=<2>\"\n}\n"; string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestAt(t *testing.T) {
	var doc map[string]any
	if err := Decode([]byte(`{"a": [{"b": "x"}]}`), &doc); err != nil {
		t.Fatal(err)
	}
	if got := At(doc, "a", 0, "b"); got != "x" {
		t.Errorf("got %v", got)
	}
	for _, path := range [][]any{{"a", 1}, {"a", "b"}, {"z"}, {"a", 0, "b", "c"}, {1.5}} {
		if got := At(doc, path...); got != nil {
			t.Errorf("At(%v) = %v, want nil", path, got)
		}
	}
}
