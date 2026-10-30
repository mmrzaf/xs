package outbound

import (
	"regexp"
	"strings"
)

var (
	validNameRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	unsafeNameRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// ValidName reports whether name can be used as an outbound name.
func ValidName(name string) bool { return validNameRE.MatchString(name) }

// SanitizeName turns arbitrary text (a link label, a file name) into a valid
// outbound name. The result is empty when nothing usable is left.
func SanitizeName(s string) string {
	s = unsafeNameRE.ReplaceAllString(strings.TrimSpace(s), "-")
	s = strings.Trim(s, "-._")
	if len(s) > 64 {
		s = strings.Trim(s[:64], "-._")
	}
	return s
}
