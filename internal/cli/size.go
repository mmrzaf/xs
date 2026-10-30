package cli

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// byteSize is a flag value that accepts plain bytes or a size with a suffix:
// B, KB, KiB, MB, MiB, GB and GiB. Bytes are the default unit; KB and MB are
// decimal (1e3, 1e6) while KiB and MiB are binary (1<<10, 1<<20).
type byteSize int64

func (s *byteSize) String() string { return formatSize(int64(*s)) }

func (s *byteSize) Set(text string) error {
	n, err := parseSize(text)
	if err != nil {
		return err
	}
	*s = byteSize(n)
	return nil
}

func parseSize(text string) (int64, error) {
	text = strings.TrimSpace(text)
	digits := 0
	for digits < len(text) && (text[digits] >= '0' && text[digits] <= '9' || text[digits] == '.') {
		digits++
	}
	number, suffix := text[:digits], strings.ToLower(strings.TrimSpace(text[digits:]))
	value, err := strconv.ParseFloat(number, 64)
	if number == "" || err != nil || value < 0 {
		return 0, fmt.Errorf("invalid size %q (use e.g. 512KiB, 2MiB or a raw byte count)", text)
	}
	var multiplier float64
	switch suffix {
	case "", "b":
		multiplier = 1
	case "k", "kb":
		multiplier = 1e3
	case "ki", "kib":
		multiplier = 1 << 10
	case "m", "mb":
		multiplier = 1e6
	case "mi", "mib":
		multiplier = 1 << 20
	case "g", "gb":
		multiplier = 1e9
	case "gi", "gib":
		multiplier = 1 << 30
	default:
		return 0, fmt.Errorf("invalid size %q (use B, KB, KiB, MB, MiB, GB or GiB)", text)
	}
	n := math.Round(value * multiplier)
	if n > math.MaxInt64 {
		return 0, fmt.Errorf("size %q is too large", text)
	}
	return int64(n), nil
}

// formatSize renders a byte count with the largest exact binary unit.
func formatSize(n int64) string {
	switch {
	case n > 0 && n%(1<<30) == 0:
		return fmt.Sprintf("%dGiB", n>>30)
	case n > 0 && n%(1<<20) == 0:
		return fmt.Sprintf("%dMiB", n>>20)
	case n > 0 && n%(1<<10) == 0:
		return fmt.Sprintf("%dKiB", n>>10)
	default:
		return fmt.Sprintf("%dB", n)
	}
}
