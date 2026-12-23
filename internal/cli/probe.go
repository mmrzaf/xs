package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"xs/internal/outbound"
	"xs/internal/probe"
)

const (
	defaultProbeURL         = "https://www.gstatic.com/generate_204"
	defaultProbeTimeout     = 5 * time.Second
	defaultParallel         = 8
	defaultAttempts         = 2
	defaultStabilityBytes   = 2 << 20
	defaultStabilityTime    = 20 * time.Second
	defaultStabilitySamples = 5
	defaultStabilityDownURL = "https://speed.cloudflare.com/__down"
	defaultStabilityUpURL   = "https://speed.cloudflare.com/__up"
)

// probeOptions are the settings shared by `probe` and `use --fastest`.
type probeOptions struct {
	url      string
	timeout  time.Duration
	parallel int
	attempts int

	stability        bool
	stabilityMode    string
	stabilityBytes   byteSize
	stabilityTime    time.Duration
	stabilitySamples int
	stabilityURL     string
	stabilityUpURL   string
	jitterURL        string
	baseline         bool
}

func (o *probeOptions) register(flags *flag.FlagSet) {
	o.stabilityBytes = byteSize(defaultStabilityBytes)
	flags.StringVar(&o.url, "url", defaultProbeURL, "URL fetched through each outbound")
	flags.DurationVar(&o.timeout, "timeout", defaultProbeTimeout, "request timeout per outbound")
	flags.IntVar(&o.parallel, "parallel", defaultParallel, "number of outbounds probed at the same time")
	flags.IntVar(&o.attempts, "attempts", defaultAttempts, "latency attempts per outbound")
	flags.BoolVar(&o.stability, "stability", false, "also test throughput and jitter")
	flags.StringVar(&o.stabilityMode, "stability-mode", "both", "directions of the stability test: down, up or both")
	flags.Var(&o.stabilityBytes, "stability-bytes", "bytes transferred per direction, e.g. 2MiB")
	flags.DurationVar(&o.stabilityTime, "stability-time", defaultStabilityTime, "time limit per bulk transfer")
	flags.IntVar(&o.stabilitySamples, "stability-samples", defaultStabilitySamples, "latency samples after the bulk transfers")
	flags.StringVar(&o.stabilityURL, "stability-url", "", "download URL (default: Cloudflare speed test, sized to --stability-bytes)")
	flags.StringVar(&o.stabilityUpURL, "stability-upload-url", "", "upload URL (default: Cloudflare speed test)")
	flags.StringVar(&o.jitterURL, "jitter-url", "", "URL for the latency samples (default: --url)")
	flags.BoolVar(&o.baseline, "baseline", false, "also measure the bulk endpoints directly, without a proxy")
}

func (a *app) cmdProbe(ctx context.Context, args []string) error {
	var opts probeOptions
	flags := flag.NewFlagSet("probe", flag.ContinueOnError)
	opts.register(flags)
	asJSON := flags.Bool("json", false, "print the results as JSON")
	names, err := a.parse("probe [--url URL] [--timeout D] [--parallel N] [--stability] [name...]", flags, args)
	if err != nil {
		return err
	}
	opts.stabilityDefaults(flags)
	stability, err := opts.stabilitySettings()
	if err != nil {
		return err
	}
	if opts.baseline && stability == nil {
		return usagef("--baseline requires --stability")
	}
	results, err := a.probeNames(ctx, names, opts, stability, !*asJSON)
	if err != nil {
		return err
	}
	var baseline *probe.Baseline
	if opts.baseline {
		b := probe.MeasureBaseline(ctx, stability)
		baseline = &b
	}
	if *asJSON {
		if err := a.printJSON(results, baseline); err != nil {
			return err
		}
	} else {
		if baseline != nil {
			a.printBaseline(*baseline)
		}
		a.printResults(results)
	}
	if _, ok := probe.Fastest(results); !ok {
		return errors.New("no outbound is reachable")
	}
	return nil
}

// stabilityDefaults makes a stability run sequential unless --parallel was
// given explicitly: parallel bulk transfers share the local uplink and distort
// the measured rates.
func (o *probeOptions) stabilityDefaults(flags *flag.FlagSet) {
	if !o.stability {
		return
	}
	given := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "parallel" {
			given = true
		}
	})
	if !given {
		o.parallel = 1
	}
}

// probeNames probes the named outbounds, or all of them when names is empty.
func (a *app) probeNames(ctx context.Context, names []string, opts probeOptions, stability *probe.Stability, showProgress bool) ([]probe.Result, error) {
	if !isHTTPURL(opts.url) {
		return nil, usagef("invalid --url %q (expected an http:// or https:// URL)", opts.url)
	}
	if opts.timeout <= 0 {
		return nil, usagef("--timeout must be positive")
	}
	if opts.attempts < 1 {
		return nil, usagef("--attempts must be at least 1")
	}

	if len(names) > 0 {
		resolved, err := a.resolveNames(names)
		if err != nil {
			return nil, err
		}
		names = resolved
	}
	if len(names) == 0 {
		all, err := a.store.List()
		if err != nil {
			return nil, err
		}
		names = all
	}
	if len(names) == 0 {
		return nil, errors.New("no outbounds to probe; add one with: xs add <vless-link>")
	}

	var unique []string
	var profiles []outbound.Profile
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		profile, err := a.store.LoadProfile(name)
		if err != nil {
			return nil, err
		}
		unique = append(unique, name)
		profiles = append(profiles, profile)
	}

	bin, err := a.binPath()
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(a.errOut, "probing %d outbound(s) ...\n", len(unique))
	if stability != nil {
		mode := opts.stabilityMode
		if mode == "" || mode == "both" {
			mode = "down+up"
		}
		fmt.Fprintf(a.errOut, "stability: %s, %s per direction, %d samples, parallel %d\n",
			mode, formatBytes(int64(opts.stabilityBytes)), opts.stabilitySamples, opts.parallel)
	}
	p := probe.Prober{
		Bin:       bin,
		URL:       opts.url,
		Timeout:   opts.timeout,
		Attempts:  opts.attempts,
		Stability: stability,
	}
	// On a terminal, show one line that is overwritten as outbounds finish;
	// the sorted table is the only place results are actually printed. When
	// stderr is not a terminal, stay quiet until the table.
	progress := showProgress && isTerminal(a.errOut)
	done := 0
	p.OnResult = func(r probe.Result) {
		if !progress {
			return
		}
		done++
		fmt.Fprintf(a.errOut, "\rprobing %d/%d: %s %s\x1b[K", done, len(unique), r.Name, r.State())
	}
	results := p.ProbeAll(ctx, unique, profiles, opts.parallel)
	if progress {
		fmt.Fprint(a.errOut, "\r\x1b[K")
	}
	return results, nil
}

// isTerminal reports whether w is a character device.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// stabilitySettings validates the stability flags and builds the test
// settings. It returns nil when --stability is not set.
func (o probeOptions) stabilitySettings() (*probe.Stability, error) {
	if !o.stability {
		return nil, nil
	}
	down, up := false, false
	switch o.stabilityMode {
	case "down":
		down = true
	case "up":
		up = true
	case "", "both":
		down, up = true, true
	default:
		return nil, usagef("invalid --stability-mode %q (expected down, up or both)", o.stabilityMode)
	}
	if o.stabilityBytes <= 0 {
		return nil, usagef("--stability-bytes must be positive")
	}
	if o.stabilityTime <= 0 {
		return nil, usagef("--stability-time must be positive")
	}
	if o.stabilitySamples < 0 {
		return nil, usagef("--stability-samples must not be negative")
	}
	s := &probe.Stability{Bytes: int64(o.stabilityBytes), Timeout: o.stabilityTime, Samples: o.stabilitySamples}
	if down {
		s.DownURL = o.stabilityURL
		if s.DownURL == "" {
			// The default endpoint refuses a bytes parameter above this.
			n := min(int64(o.stabilityBytes), int64(probe.MaxDownloadChunk))
			s.DownURL = fmt.Sprintf("%s?bytes=%d", defaultStabilityDownURL, n)
		}
		if !isHTTPURL(s.DownURL) {
			return nil, usagef("invalid --stability-url %q (expected an http:// or https:// URL)", s.DownURL)
		}
	}
	if up {
		s.UpURL = o.stabilityUpURL
		if s.UpURL == "" {
			s.UpURL = defaultStabilityUpURL
		}
		if !isHTTPURL(s.UpURL) {
			return nil, usagef("invalid --stability-upload-url %q (expected an http:// or https:// URL)", s.UpURL)
		}
	}
	if o.jitterURL != "" {
		if !isHTTPURL(o.jitterURL) {
			return nil, usagef("invalid --jitter-url %q (expected an http:// or https:// URL)", o.jitterURL)
		}
		s.JitterURL = o.jitterURL
	}
	return s, nil
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (a *app) printResults(results []probe.Result) {
	probe.Sort(results)
	active := a.store.Active()
	withStability := false
	for _, r := range results {
		if r.Down != nil || r.Up != nil || r.Jitter != nil {
			withStability = true
			break
		}
	}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	if withStability {
		fmt.Fprintln(tw, "\tNAME\tSTATUS\tLATENCY\tDOWN\tUP\tJITTER\tVERDICT\tDETAIL")
	} else {
		fmt.Fprintln(tw, "\tNAME\tSTATUS\tLATENCY\tDETAIL")
	}
	for _, r := range results {
		mark := ""
		if r.Name == active {
			mark = "*"
		}
		if !r.OK {
			if withStability {
				fmt.Fprintf(tw, "%s\t%s\tfail\t-\t-\t-\t-\t%s\t%s\n", mark, r.Name, r.State(), r.Err)
			} else {
				fmt.Fprintf(tw, "%s\t%s\tfail\t-\t%s\n", mark, r.Name, r.Err)
			}
			continue
		}
		if !withStability {
			fmt.Fprintf(tw, "%s\t%s\tok\t%s\t\n", mark, r.Name, formatLatency(r))
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\tok\t%s\t%s\t%s\t%s\t%s\t%s\n",
			mark, r.Name, formatLatency(r),
			formatSpeed(r.Down), formatSpeed(r.Up), formatJitter(r.Jitter), r.State(), resultDetail(r))
	}
	tw.Flush()
}

func (a *app) printBaseline(b probe.Baseline) {
	fmt.Fprintf(a.errOut, "baseline (direct): down %s, up %s\n", baselineSpeed(b.Down), baselineSpeed(b.Up))
}

func baselineSpeed(t *probe.Transfer) string {
	if t == nil {
		return "-"
	}
	if t.Err != "" {
		return "unavailable (" + t.Err + ")"
	}
	return formatSpeed(t)
}

// formatLatency shows the best latency and, when an attempt failed, how many.
func formatLatency(r probe.Result) string {
	s := fmt.Sprintf("%dms", r.Latency.Milliseconds())
	if r.Failures > 0 {
		s += fmt.Sprintf(" (%d/%d)", r.Failures, r.Attempts)
	}
	return s
}

// formatSpeed shows the sustained rate of a transfer, falling back to the
// burst rate when the transfer was too short for a sustained window.
func formatSpeed(t *probe.Transfer) string {
	if t == nil || t.Bytes == 0 || t.Err != "" {
		return "-"
	}
	rate := t.Sustained
	if rate == 0 {
		rate = t.Burst
	}
	return formatRate(rate)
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

func formatJitter(j *probe.Jitter) string {
	if j == nil || j.Samples == 0 {
		return "-"
	}
	spread := j.Max - j.Min
	if j.Failures > 0 {
		return fmt.Sprintf("%dms, %d/%d lost", spread.Milliseconds(), j.Failures, j.Samples)
	}
	return fmt.Sprintf("%dms", spread.Milliseconds())
}

func resultDetail(r probe.Result) string {
	var parts []string
	if r.Down != nil && r.Down.Err != "" {
		parts = append(parts, transferFailure("down", r.Down))
	}
	if r.Up != nil && r.Up.Err != "" {
		parts = append(parts, transferFailure("up", r.Up))
	}
	if r.Down.Throttled() {
		parts = append(parts, fmt.Sprintf("down %s -> %s", formatRate(r.Down.Burst), formatRate(r.Down.Sustained)))
	}
	if r.Up.Throttled() {
		parts = append(parts, fmt.Sprintf("up %s -> %s", formatRate(r.Up.Burst), formatRate(r.Up.Sustained)))
	}
	if r.Jitter != nil && r.Jitter.Failures > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d probes failed", r.Jitter.Failures, r.Jitter.Samples))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// transferFailure describes a failed transfer and how far it got.
func transferFailure(direction string, t *probe.Transfer) string {
	if strings.HasPrefix(t.Err, "HTTP ") {
		return direction + ": " + t.Err
	}
	if t.Bytes == 0 {
		return direction + ": " + t.Err
	}
	s := fmt.Sprintf("%s: %s after %s", direction, t.Err, formatBytes(t.Bytes))
	if t.Elapsed > 0 {
		s += fmt.Sprintf(" (%s)", formatRate(float64(t.Bytes)/t.Elapsed.Seconds()))
	}
	return s
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.3g MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

type jsonReport struct {
	Baseline  *jsonBaseline `json:"baseline,omitempty"`
	Outbounds []jsonResult  `json:"outbounds"`
}

type jsonBaseline struct {
	Down *jsonTransfer `json:"down,omitempty"`
	Up   *jsonTransfer `json:"up,omitempty"`
}

type jsonResult struct {
	Name      string        `json:"name"`
	OK        bool          `json:"ok"`
	State     string        `json:"state"`
	LatencyMS int64         `json:"latency_ms"`
	Attempts  int           `json:"attempts"`
	Failures  int           `json:"failures"`
	Down      *jsonTransfer `json:"down,omitempty"`
	Up        *jsonTransfer `json:"up,omitempty"`
	Jitter    *jsonJitter   `json:"jitter,omitempty"`
	Error     string        `json:"error,omitempty"`
}

type jsonTransfer struct {
	Bytes     int64   `json:"bytes"`
	Burst     float64 `json:"burst_bytes_per_second"`
	Sustained float64 `json:"sustained_bytes_per_second"`
	ElapsedMS int64   `json:"elapsed_ms"`
	Error     string  `json:"error,omitempty"`
}

type jsonJitter struct {
	Samples  int   `json:"samples"`
	Failures int   `json:"failures"`
	MinMS    int64 `json:"min_ms"`
	MaxMS    int64 `json:"max_ms"`
}

func (a *app) printJSON(results []probe.Result, baseline *probe.Baseline) error {
	probe.Sort(results)
	report := jsonReport{Outbounds: make([]jsonResult, 0, len(results))}
	if baseline != nil {
		report.Baseline = &jsonBaseline{Down: jsonTransferOf(baseline.Down), Up: jsonTransferOf(baseline.Up)}
	}
	for _, r := range results {
		report.Outbounds = append(report.Outbounds, jsonResult{
			Name:      r.Name,
			OK:        r.OK,
			State:     string(r.State()),
			LatencyMS: r.Latency.Milliseconds(),
			Attempts:  r.Attempts,
			Failures:  r.Failures,
			Down:      jsonTransferOf(r.Down),
			Up:        jsonTransferOf(r.Up),
			Jitter:    jsonJitterOf(r.Jitter),
			Error:     r.Err,
		})
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, string(data))
	return nil
}

func jsonTransferOf(t *probe.Transfer) *jsonTransfer {
	if t == nil {
		return nil
	}
	return &jsonTransfer{
		Bytes:     t.Bytes,
		Burst:     t.Burst,
		Sustained: t.Sustained,
		ElapsedMS: t.Elapsed.Milliseconds(),
		Error:     t.Err,
	}
}

func jsonJitterOf(j *probe.Jitter) *jsonJitter {
	if j == nil {
		return nil
	}
	return &jsonJitter{
		Samples:  j.Samples,
		Failures: j.Failures,
		MinMS:    j.Min.Milliseconds(),
		MaxMS:    j.Max.Milliseconds(),
	}
}
