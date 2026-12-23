package xray

import (
	"cmp"
	"regexp"
	"strings"
)

// Xray reports an error as a chain of "package/path: message" segments joined
// by " > ", with the cause last.
var packagePrefix = regexp.MustCompile(`^(?:[a-z0-9_]+(?:/[a-z0-9_]+)+|main): `)

// startFailure starts the line on which xray says why it does not start.
const startFailure = "Failed to start: "

// StartError condenses the output of an xray process that refused to start
// into its reason, or "" when the output is empty.
func StartError(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	last := strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), startFailure)
	var reasons []string
	for _, segment := range strings.Split(last, " > ") {
		// This one only repeats the path of the file xs has just written.
		if segment = trimPackage(segment); !strings.HasPrefix(segment, "failed to load config files") {
			reasons = append(reasons, segment)
		}
	}
	return cmp.Or(strings.Join(reasons, ": "), last)
}

// DialError finds the reason an outbound failed to connect in xray's log, or ""
// when the log has none. The log is not a stable interface: callers must have
// an error of their own to fall back on.
func DialError(log string) string {
	lines := strings.Split(log, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], "failed to process outbound traffic") {
			continue
		}
		// The retry helper wraps the errors of its attempts in brackets and
		// adds a line of its own after them.
		text := lines[i]
		if _, attempts, ok := strings.Cut(text, "common/retry: ["); ok {
			if end := strings.LastIndex(attempts, "]"); end >= 0 {
				text = attempts[:end]
			}
		}
		segments := strings.Split(text, " > ")
		return trimPackage(segments[len(segments)-1])
	}
	return ""
}

func trimPackage(segment string) string {
	return strings.TrimSpace(packagePrefix.ReplaceAllString(strings.TrimSpace(segment), ""))
}
