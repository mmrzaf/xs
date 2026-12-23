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
	Timeout   time.Duration // per latency request
	Attempts  int           // latency requests, at least one
	Parallel  int           // outbounds tested at the same time, at least one
	Stability *Stability    // nil disables the stability test
	OnResult  func(Result)  // called as each outbound finishes, may be nil
}

// ProbeAll probes the targets. Results keep their order; when ctx is
// cancelled, the ones without a verdict are marked as cancelled.
func (p Prober) ProbeAll(ctx context.Context, targets []Target) []Result {
	results := make([]Result, len(targets))
	slots := make(chan struct{}, max(p.Parallel, 1))
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i, target := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			r := p.probe(ctx, target)
			results[i] = r
			if p.OnResult != nil && !r.Cancelled {
				mu.Lock()
				defer mu.Unlock()
				p.OnResult(r)
			}
		}()
	}
	wg.Wait()
	return results
}

// probe tests one outbound. A test that ctx cut short says nothing about the
// outbound, whatever it had measured until then.
func (p Prober) probe(ctx context.Context, target Target) Result {
	if ctx.Err() == nil {
		if r := p.measure(ctx, target); ctx.Err() == nil {
			return r
		}
	}
	return Result{Name: target.Name, Cancelled: true, Err: "cancelled"}
}

func (p Prober) measure(ctx context.Context, target Target) Result {
	r := Result{Name: target.Name}
	if target.Err != nil {
		r.Err = target.Err.Error()
		return r
	}
	in, err := startInstance(ctx, p.Bin, target.Profile)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	stop := sync.OnceFunc(in.stop)
	defer stop()

	// Latency requests are cold on purpose: each one pays for its handshake.
	tr := in.transport()
	tr.DisableKeepAlives = true
	client := newClient(tr, p.Timeout)
	var lastErr error
	for r.Attempts < max(p.Attempts, 1) {
		if r.Attempts > 0 && !sleep(ctx, 100*time.Millisecond) {
			break
		}
		r.Attempts++
		latency, err := fetch(ctx, client, p.URL)
		if err != nil {
			r.Failures++
			lastErr = err
			continue
		}
		if r.Latency == 0 || latency < r.Latency {
			r.Latency = latency
		}
	}
	if r.Failures == r.Attempts {
		// The client only sees a connection that closed or stalled. Xray's log,
		// complete once the process is gone, may say why.
		stop()
		r.Err = requestError(lastErr)
		if reason := xray.DialError(in.output.String()); reason != "" {
			r.Err = shorten(reason, 160)
		}
		return r
	}
	r.OK = true
	if s := p.Stability; s != nil {
		r.Down, r.Up = s.transfer(ctx, in.transport())
		if s.Samples > 0 {
			r.Jitter = measureJitter(ctx, client, cmp.Or(s.JitterURL, p.URL), s.Samples)
		}
	}
	return r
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

// requestError condenses an HTTP client error into a short message.
func requestError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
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
