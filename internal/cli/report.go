package cli

import (
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"xs/internal/probe"
)

// printResults prints the results as a table, best outbound first.
func (a *app) printResults(results []probe.Result) {
	probe.Sort(results)
	active := a.store.Active()
	stability := slices.ContainsFunc(results, probe.Result.Tested)
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	if stability {
		fmt.Fprintln(tw, "\tNAME\tSTATUS\tLATENCY\tDOWN\tUP\tJITTER\tVERDICT\tDETAIL")
	} else {
		fmt.Fprintln(tw, "\tNAME\tSTATUS\tLATENCY\tDETAIL")
	}
	for _, r := range results {
		status, latency := "ok", formatLatency(r)
		if !r.OK {
			status, latency = "fail", "-"
		}
		cells := []string{activeMark(r.Name, active), r.Name, status, latency}
		if stability {
			cells = append(cells, formatSpeed(r.Down), formatSpeed(r.Up), formatJitter(r.Jitter), string(r.State()))
		}
		fmt.Fprintln(tw, strings.Join(append(cells, resultDetail(r)), "\t"))
	}
	tw.Flush()
}

func (a *app) printBaseline(b probe.Baseline) {
	fmt.Fprintf(a.errOut, "baseline (direct): down %s, up %s\n", baselineSpeed(b.Down), baselineSpeed(b.Up))
}

func baselineSpeed(t *probe.Transfer) string {
	if t != nil && t.Err != "" {
		return "unavailable (" + t.Err + ")"
	}
	return formatSpeed(t)
}

func formatLatency(r probe.Result) string { return fmt.Sprintf("%dms", r.Latency.Milliseconds()) }

func formatSpeed(t *probe.Transfer) string {
	if t.Rate() == 0 {
		return "-"
	}
	return formatRate(t.Rate())
}

func formatRate(bytesPerSecond float64) string {
	switch {
	case bytesPerSecond >= 1e6:
		return fmt.Sprintf("%.1f MB/s", bytesPerSecond/1e6)
	case bytesPerSecond >= 1e3:
		return fmt.Sprintf("%.0f KB/s", bytesPerSecond/1e3)
	default:
		return fmt.Sprintf("%.0f B/s", bytesPerSecond)
	}
}

// formatJitter shows the latency spread, which takes at least two answers.
func formatJitter(j *probe.Jitter) string {
	if j == nil || j.Samples-j.Failures < 2 {
		return "-"
	}
	return fmt.Sprintf("%dms", (j.Max - j.Min).Milliseconds())
}

// resultDetail explains whatever keeps a result from being perfect.
func resultDetail(r probe.Result) string {
	if !r.OK {
		return r.Err
	}
	var parts []string
	if r.Failures > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d requests failed", r.Failures, r.Attempts))
	}
	for _, t := range []struct {
		direction string
		*probe.Transfer
	}{{"down", r.Down}, {"up", r.Up}} {
		switch {
		case t.Transfer == nil:
		case t.Err != "":
			parts = append(parts, transferFailure(t.direction, t.Transfer))
		case t.TimedOut:
			parts = append(parts, fmt.Sprintf("%s not finished in %s", t.direction, t.Elapsed.Round(time.Second)))
		}
	}
	if r.Down.Throttled() {
		parts = append(parts, fmt.Sprintf("down %s -> %s", formatRate(r.Down.Burst), formatRate(r.Down.Sustained)))
	}
	if r.Jitter != nil && r.Jitter.Failures > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d samples lost", r.Jitter.Failures, r.Jitter.Samples))
	}
	return strings.Join(parts, ", ")
}

// transferFailure describes a failed transfer and how far it got.
func transferFailure(direction string, t *probe.Transfer) string {
	if t.Bytes == 0 || strings.HasPrefix(t.Err, "HTTP ") {
		return direction + ": " + t.Err
	}
	return fmt.Sprintf("%s: %s after %s", direction, t.Err, formatBytes(t.Bytes))
}
