// Package probe tests outbounds with temporary Xray instances.
package probe

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"syscall"
	"time"

	"xs/internal/outbound"
	"xs/internal/xray"
)

// Target is an outbound to test.
type Target struct {
	Name    string
	Profile outbound.Profile
	Err     error // why there is no usable profile, nil when there is one
}

// Prober tests outbounds by running a temporary xray instance per outbound and
// fetching a URL through it. The running service is never touched.
type Prober struct {
	Bin       string
	URL       string
	Timeout   time.Duration     // per latency request, and how long a transfer may stand still
	Attempts  int               // latency requests, at least one
	Parallel  int               // outbounds checked at the same time, at least one
	Stability *Stability        // nil disables the stability test
	OnMeasure func(name string) // called before an outbound is measured under load, may be nil
	OnResult  func(Result)      // called as each outbound finishes, may be nil
}

// ProbeAll probes the targets. Results keep their order; when ctx is
// cancelled, the ones without a verdict are marked as cancelled.
//
// The stability test measures rates, so it needs the local link for itself. To
// keep broken outbounds from holding up the others, every outbound first has to
// pass a check, and the checks run side by side. Measuring starts when they are
// done, or after checkPhase: what is still being checked then hardly answers
// and takes no bandwidth worth mentioning.
func (p Prober) ProbeAll(ctx context.Context, targets []Target) []Result {
	results := make([]Result, len(targets))
	type candidate struct {
		index int
		*session
	}
	passed := make(chan candidate, len(targets))
	var mu sync.Mutex
	finish := func(i int, r Result) {
		if ctx.Err() != nil {
			// A test that was cut short says nothing about the outbound,
			// whatever it had measured until then.
			r = Result{Name: targets[i].Name, Cancelled: true, Err: "cancelled"}
		}
		mu.Lock()
		defer mu.Unlock()
		results[i] = r
		if p.OnResult != nil && !r.Cancelled {
			p.OnResult(r)
		}
	}

	checked := make(chan struct{})
	go func() {
		defer close(checked)
		defer close(passed)
		inParallel(len(targets), p.Parallel, func(i int) {
			s := p.check(ctx, targets[i])
			if s.passed() && p.Stability != nil {
				passed <- candidate{i, s}
				return
			}
			s.close()
			finish(i, s.result)
		})
	}()
	if p.Stability == nil {
		<-checked
		return results
	}
	select {
	case <-checked:
	case <-time.After(checkPhase):
	}
	workers := max(p.Stability.Parallel, 1)
	inParallel(workers, workers, func(int) {
		for s := range passed {
			if ctx.Err() == nil {
				if p.OnMeasure != nil {
					mu.Lock()
					p.OnMeasure(s.result.Name)
					mu.Unlock()
				}
				p.measure(ctx, s.session)
			}
			s.close()
			finish(s.index, s.result)
		}
	})
	return results
}

// checkPhase is how long the checks have the local link for themselves.
const checkPhase = 2 * time.Second

// inParallel calls do for 0 to n-1, at most limit at a time, in that order.
func inParallel(n, limit int, do func(i int)) {
	slots := make(chan struct{}, max(limit, 1))
	var wg sync.WaitGroup
	for i := range n {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			do(i)
		}()
	}
	wg.Wait()
}

// session is the test of one outbound. Its instance keeps running between the
// check and the measurement.
type session struct {
	result Result
	in     *instance // nil when it could not be started
	client *http.Client
	// uploadRate is the rate of the trial upload, without the handshake.
	uploadRate float64
}

func (s *session) passed() bool {
	return s.result.OK && !s.result.Down.failed() && !s.result.Up.failed()
}

func (s *session) close() {
	if s.in != nil {
		s.in.stop()
	}
}

// check finds out whether an outbound works: it answers small requests and,
// for a stability test, lets a small transfer through in each direction.
func (p Prober) check(ctx context.Context, target Target) *session {
	s := &session{result: Result{Name: target.Name}}
	r := &s.result
	if target.Err != nil {
		r.Err = target.Err.Error()
		return s
	}
	if ctx.Err() != nil {
		return s
	}
	var err error
	if s.in, err = startInstance(ctx, p.Bin, target.Profile); err != nil {
		r.Err = err.Error()
		return s
	}
	// Latency requests are cold on purpose: each one pays for its handshake.
	tr := s.in.transport()
	tr.DisableKeepAlives = true
	s.client = newClient(tr, p.Timeout)
	if err := p.latency(ctx, s.client, r); r.Failures == r.Attempts {
		// The client only sees a connection that closed or stalled. Xray's log,
		// complete once the process is gone, may say why.
		s.in.stop()
		r.Err = requestError(err)
		if reason := xray.DialError(s.in.output.String()); reason != "" {
			r.Err = shorten(reason, 160)
		}
		return s
	}
	r.OK = true
	if p.Stability != nil {
		p.try(ctx, s)
	}
	return s
}

const (
	// attemptPause separates a latency request from the answer before it.
	attemptPause = 100 * time.Millisecond
	// attemptStagger is how long the next latency request waits for one that
	// does not answer. Waiting for its timeout instead would make a dead
	// outbound take the timeout once per attempt.
	attemptStagger = time.Second
)

// latency makes the latency requests and records the best one in r. It returns
// the last error.
func (p Prober) latency(ctx context.Context, client *http.Client, r *Result) error {
	type answer struct {
		latency time.Duration
		err     error
	}
	attempts := max(p.Attempts, 1)
	answers := make(chan answer, attempts)
	request := func() {
		r.Attempts++
		go func() {
			latency, err := fetch(ctx, client, p.URL)
			answers <- answer{latency, err}
		}()
	}
	request()
	var lastErr error
	for answered := 0; answered < attempts; {
		var next <-chan time.Time
		if r.Attempts < attempts {
			wait := attemptStagger
			if answered == r.Attempts {
				wait = attemptPause
			}
			next = time.After(wait)
		}
		select {
		case <-next:
			request()
		case a := <-answers:
			answered++
			if a.err != nil {
				r.Failures++
				lastErr = a.err
			} else if r.Latency == 0 || a.latency < r.Latency {
				r.Latency = a.latency
			}
		}
	}
	return lastErr
}

// try sends a little data in each direction. Filters and broken servers often
// let small requests pass and then stop the connection after some kilobytes.
// Only a failure is recorded: the amounts are too small to call a rate.
func (p Prober) try(ctx context.Context, s *session) {
	test := p.Stability
	tr := s.in.transport()
	defer tr.CloseIdleConnections()
	client := newClient(tr, 0)
	if test.DownURL != "" {
		size := min(test.Bytes, trialDownload)
		if down := measureDownload(ctx, client, test.trialURL(), size, p.Timeout, test.Timeout); down.failed() {
			s.result.Down = down
			return
		}
	}
	if test.UpURL != "" {
		up := measureUpload(ctx, client, test.UpURL, min(test.Bytes, trialUpload), min(p.Timeout, test.Timeout))
		if up.failed() {
			s.result.Up = up
			return
		}
		moving := max(up.Elapsed-s.result.Latency, 10*time.Millisecond)
		s.uploadRate = float64(up.Bytes) / moving.Seconds()
	}
}

// measure transfers bulk data and samples the connection after it. It stops at
// the first failure: the verdict is clear then.
func (p Prober) measure(ctx context.Context, s *session) {
	r, test := &s.result, p.Stability
	if r.Down, r.Up = test.transfer(ctx, s.in.transport(), p.Timeout, s.uploadRate); r.Down.failed() || r.Up.failed() {
		return
	}
	if test.Samples > 0 {
		r.Jitter = measureJitter(ctx, s.client, cmp.Or(test.JitterURL, p.URL), test.Samples)
	}
}

// newClient returns a client that does not follow redirects: the redirect
// itself proves the connection, and its target may be anywhere.
func newClient(tr *http.Transport, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// fetch makes one small request and returns how long it took.
func fetch(ctx context.Context, client *http.Client, url string) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20)); err != nil {
		return 0, err
	}
	return time.Since(start), nil
}

// Fetch requests url through the proxy at proxyURL and fails unless it answers
// with a status below 400.
func Fetch(ctx context.Context, proxyURL *url.URL, url string, timeout time.Duration) error {
	tr := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}
	if _, err := fetch(ctx, newClient(tr, timeout), url); err != nil {
		return errors.New(requestError(err))
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// errTimeout is how requestError reports a time limit.
const errTimeout = "timeout"

// requestError condenses an HTTP client error into a short message.
func requestError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var netErr net.Error
	switch {
	case errors.Is(err, errStalled):
		return errStalled.Error()
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return errTimeout
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF),
		errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "connection closed"
	default:
		return shorten(err.Error(), 120)
	}
}

func shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-3]) + "..."
	}
	return s
}
