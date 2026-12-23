package cli

import "testing"

func TestParseSize(t *testing.T) {
	cases := map[string]int64{
		"0":       0,
		"4096":    4096,
		"8B":      8,
		"8KB":     8000,
		"8KiB":    8192,
		"8MB":     8000000,
		"8MiB":    8388608,
		"1.5MiB":  1572864,
		"2gib":    2 << 30,
		" 16MiB ": 16777216,
		"2 MiB":   2 << 20, // as formatBytes prints it
	}
	for input, want := range cases {
		got, err := parseSize(input)
		if err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v, want %d", input, got, err, want)
		}
	}
}

func TestParseSizeRejects(t *testing.T) {
	for _, input := range []string{"", "MiB", "-1", "1XB", "1.2.3MiB", "999999999999999999999999"} {
		if _, err := parseSize(input); err == nil {
			t.Errorf("parseSize(%q) accepted an invalid size", input)
		}
	}
}

func TestByteSizeFlag(t *testing.T) {
	var size byteSize
	if got := size.String(); got != "0 B" {
		t.Errorf("zero String = %q", got)
	}
	if err := size.Set("2MiB"); err != nil || int64(size) != 2<<20 {
		t.Errorf("Set(2MiB) = %d, %v", size, err)
	}
	if got := size.String(); got != "2 MiB" {
		t.Errorf("String = %q", got)
	}
}
