package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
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
	measured int // outbounds under load at the same time
	attempts int

	stability        bool
	stabilityMode    string
	stabilityBytes   byteSize
	stabilityTime    time.Duration
	stabilitySamples int
	stabilityURL     string
	stabilityUpURL   string
	jitterURL        string
}

func (o *probeOptions) register(flags *flag.FlagSet) {
	o.stabilityBytes = defaultStabilityBytes
	flags.StringVar(&o.url, "url", defaultProbeURL, "URL fetched through each outbound")
	flags.DurationVar(&o.timeout, "timeout", defaultProbeTimeout, "time limit per latency request, and how long a transfer may stand still")
	flags.IntVar(&o.parallel, "parallel", defaultParallel, "outbounds probed at the same time; --stability measures one at a time unless this is given")
	flags.IntVar(&o.attempts, "attempts", defaultAttempts, "latency requests per outbound; the best one counts")
	flags.BoolVar(&o.stability, "stability", false, "also test throughput and jitter")
	flags.StringVar(&o.stabilityMode, "stability-mode", "both", "directions of the stability test: down, up or both")
	flags.Var(&o.stabilityBytes, "stability-bytes", "bytes transferred per direction, e.g. 2MiB")
	flags.DurationVar(&o.stabilityTime, "stability-time", defaultStabilityTime, "time limit per bulk transfer")
	flags.IntVar(&o.stabilitySamples, "stability-samples", defaultStabilitySamples, "latency samples after the bulk transfers")
	flags.StringVar(&o.stabilityURL, "stability-url", "", "download URL (default: Cloudflare speed test)")
	flags.StringVar(&o.stabilityUpURL, "stability-upload-url", "", "upload URL (default: Cloudflare speed test)")
	flags.StringVar(&o.jitterURL, "jitter-url", "", "URL for the latency samples (default: --url)")
}

// withDefaults makes the bulk transfers sequential unless --parallel was given:
// together they share the local uplink and distort the rates. The checks before
// them always run side by side.
func (o probeOptions) withDefaults(flags *flag.FlagSet) probeOptions {
	group := flag.NewFlagSet("", flag.ContinueOnError)
	group.Int("parallel", 0, "")
	o.measured = 1
	if givenOf(flags, group) != "" {
		o.measured = o.parallel
	}
	return o
}

func (o probeOptions) validate() error {
	switch {
	case o.timeout <= 0:
		return usagef("--timeout must be positive")
	case o.attempts < 1:
		return usagef("--attempts must be at least 1")
	case o.parallel < 1:
		return usagef("--parallel must be at least 1")
	default:
		return checkURL("url", o.url)
	}
}

// stabilityTest validates the stability flags and builds the test settings. It
// returns nil when --stability is not set.
func (o probeOptions) stabilityTest() (*probe.Stability, error) {
	if !o.stability {
		return nil, nil
	}
	switch {
	case !slices.Contains([]string{"down", "up", "both"}, o.stabilityMode):
		return nil, usagef("invalid --stability-mode %q (expected down, up or both)", o.stabilityMode)
	case o.stabilityBytes <= 0:
		return nil, usagef("--stability-bytes must be positive")
	case o.stabilityTime <= 0:
		return nil, usagef("--stability-time must be positive")
	case o.stabilitySamples < 0:
		return nil, usagef("--stability-samples must not be negative")
	}
	s := &probe.Stability{
		JitterURL: o.jitterURL,
		Bytes:     int64(o.stabilityBytes),
		Timeout:   o.stabilityTime,
		Samples:   o.stabilitySamples,
		Parallel:  o.measured,
	}
	if o.stabilityMode != "up" {
		// The default endpoint refuses a bytes parameter above the chunk size.
		s.DownURL = cmp.Or(o.stabilityURL,
			fmt.Sprintf("%s?bytes=%d", defaultStabilityDownURL, min(s.Bytes, probe.MaxDownloadChunk)))
		if err := checkURL("stability-url", s.DownURL); err != nil {
			return nil, err
		}
	}
	if o.stabilityMode != "down" {
		s.UpURL = cmp.Or(o.stabilityUpURL, defaultStabilityUpURL)
		if err := checkURL("stability-upload-url", s.UpURL); err != nil {
			return nil, err
		}
	}
	if s.JitterURL != "" {
		return s, checkURL("jitter-url", s.JitterURL)
	}
	return s, nil
}

// checkURL returns a usage error unless the value of a flag is an HTTP URL.
func checkURL(flagName, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return usagef("invalid --%s %q (expected an http:// or https:// URL)", flagName, raw)
	}
	return nil
}

func (a *app) cmdProbe(ctx context.Context, args []string) error {
	var opts probeOptions
	flags := newFlags("probe")
	opts.register(flags)
	asJSON := flags.Bool("json", false, "print the results as JSON")
	withBaseline := flags.Bool("baseline", false, "with --stability, also measure the bulk endpoints directly, without a proxy")
	names, err := a.parse(flags, args)
	if err != nil {
		return err
	}
	if *withBaseline && !opts.stability {
		return usagef("--baseline only applies with --stability")
	}
	opts = opts.withDefaults(flags)
	results, err := a.probe(ctx, names, opts, !*asJSON)
	if err != nil {
		return err
	}
	var baseline *probe.Baseline
	if *withBaseline && ctx.Err() == nil {
		stability, err := opts.stabilityTest()
		if err != nil {
			return err
		}
		b := probe.MeasureBaseline(ctx, stability, opts.timeout)
		baseline = &b
	}

	// An interrupted run still shows the outbounds it finished.
	results = slices.DeleteFunc(results, func(r probe.Result) bool { return r.Cancelled })
	if *asJSON {
		if err := a.printJSON(results, baseline); err != nil {
			return err
		}
	} else if len(results) > 0 {
		if baseline != nil {
			a.printBaseline(*baseline)
		}
		a.printResults(results)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	best, ok := probe.Fastest(results)
	if !ok {
		return errors.New("no outbound is reachable")
	}
	if !*asJSON {
		a.suggest(results, best)
	}
	return nil
}

// probe tests the named outbounds, or all of them when names is empty.
func (a *app) probe(ctx context.Context, names []string, opts probeOptions, showProgress bool) ([]probe.Result, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	stability, err := opts.stabilityTest()
	if err != nil {
		return nil, err
	}
	targets, err := a.probeTargets(names)
	if err != nil {
		return nil, err
	}
	bin, err := a.binPath()
	if err != nil {
		return nil, err
	}
	p := probe.Prober{
		Bin:       bin,
		URL:       opts.url,
		Timeout:   opts.timeout,
		Attempts:  opts.attempts,
		Parallel:  opts.parallel,
		Stability: stability,
	}
	if !showProgress {
		return p.ProbeAll(ctx, targets), nil
	}

	fmt.Fprintf(a.errOut, "probing %s ...\n", plural(len(targets), "outbound"))
	if stability != nil {
		mode := opts.stabilityMode
		if mode == "both" {
			mode = "down+up"
		}
		fmt.Fprintf(a.errOut, "stability: %s, %s per direction, %s, %d at a time\n",
			mode, formatBytes(stability.Bytes), plural(stability.Samples, "sample"), stability.Parallel)
	}
	if !isTerminal(a.errOut) {
		return p.ProbeAll(ctx, targets), nil
	}
	// One line that is overwritten as outbounds finish; the sorted table is
	// the only place results are printed.
	done := 0
	line := func(format string, args ...any) {
		fmt.Fprintf(a.errOut, "\r%d/%d done, %s\x1b[K", done, len(targets), fmt.Sprintf(format, args...))
	}
	p.OnMeasure = func(name string) { line("measuring %s", name) }
	p.OnResult = func(r probe.Result) {
		done++
		line("%s is %s", r.Name, r.State())
	}
	results := p.ProbeAll(ctx, targets)
	fmt.Fprint(a.errOut, "\r\x1b[K")
	return results, nil
}

// suggest names the best outbound when the active one failed the probe and
// another one did not.
func (a *app) suggest(results []probe.Result, best probe.Result) {
	active := a.store.Active()
	for _, r := range results {
		if r.Name == active && !r.Usable() && best.Usable() {
			fmt.Fprintf(a.errOut, "%s is in use but %s; switch with: xs use %s\n", active, r.State(), best.Name)
		}
	}
}

// probeTargets loads the named outbounds, or all of them when names is empty.
// Each is completed with the outbounds of base.json it dials through, as in
// the generated config. One that cannot be loaded becomes a failed result
// instead of keeping the others from being probed.
func (a *app) probeTargets(names []string) ([]probe.Target, error) {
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
	// Without a base.json the outbounds can still be probed on their own.
	base, _ := a.store.LoadBase()
	var targets []probe.Target
	seen := map[string]bool{}
	for _, query := range names {
		name, err := a.store.Resolve(query)
		if err != nil {
			return nil, err
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		target := probe.Target{Name: name}
		profile, err := a.store.Load(name)
		if err != nil {
			target.Err = err
		} else if full, missing := profile.WithDialers(outbound.Outbounds(base)); len(missing) > 0 {
			target.Err = fmt.Errorf("dials through %q, which neither it nor base.json defines", missing[0])
		} else {
			target.Profile = full
		}
		targets = append(targets, target)
	}
	return targets, nil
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
