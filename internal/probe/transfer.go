package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"
)

// A download is split into a burst window at the start and a sustained window
// after the first sustainedFrom bytes. Comparing the two keeps a drop after an
// initially fast start visible instead of averaging it away.
const (
	burstWindow    = 256 << 10
	sustainedFrom  = 1 << 20
	minSustained   = 512 << 10
	throttleRatio  = 0.5
	throttleFloor  = 8 << 20 // below this sustained rate, compare with the burst
	jitterInterval = 200 * time.Millisecond

	// MaxDownloadChunk is the largest download request the probe issues. The
	// default Cloudflare endpoint refuses a bytes parameter above this.
	MaxDownloadChunk = 8 << 20

	// The trial transfers are large enough to run into the filters that cut a
	// connection after some kilobytes, and small enough to run side by side.
	trialDownload = 256 << 10
	trialUpload   = 128 << 10

	// stallBytes is the progress that proves a transfer is alive. A few stray
	// packets do not.
	stallBytes = 16 << 10
)

// errStalled ends a transfer that stands still.
var errStalled = errors.New("stalled")

// Stability configures the bulk transfers and the jitter series. An empty
// DownURL or UpURL skips that direction.
type Stability struct {
	DownURL   string
	UpURL     string
	JitterURL string // defaults to the probe URL when empty
	Bytes     int64
	Timeout   time.Duration // per direction
	Samples   int
	Parallel  int // outbounds measured at the same time, at least one
}

// trialURL is the download URL for a trial. An endpoint that takes the size as
// a parameter is asked for no more than the trial reads.
func (s *Stability) trialURL() string {
	u, err := url.Parse(s.DownURL)
	if err != nil {
		return s.DownURL
	}
	q := u.Query()
	size, err := strconv.ParseInt(q.Get("bytes"), 10, 64)
	if err != nil || size <= trialDownload {
		return s.DownURL
	}
	q.Set("bytes", strconv.Itoa(trialDownload))
	u.RawQuery = q.Encode()
	return u.String()
}

// Transfer is the throughput of one bulk transfer.
type Transfer struct {
	Bytes     int64   // bytes that went through
	Burst     float64 // download rate over the first burstWindow bytes
	Sustained float64 // rate over the sustained window; uploads report the average
	Elapsed   time.Duration
	TimedOut  bool   // the time limit came before the end; the rates hold for what went through
	Err       string // why the transfer failed, empty when it did not
}

// Rate is the sustained rate, or the burst rate of a transfer that was too
// short for a sustained window. It is 0 when the transfer failed or did not run.
func (t *Transfer) Rate() float64 {
	switch {
	case t == nil || t.Err != "":
		return 0
	case t.Sustained > 0:
		return t.Sustained
	default:
		return t.Burst
	}
}

// Throttled reports whether the transfer started fast and then slowed sharply.
// A high sustained rate is never throttled: loopback and very fast links can
// make the short burst window look artificially faster than the sustained one.
// An upload has no burst window and is never throttled.
func (t *Transfer) Throttled() bool {
	return t != nil && t.Err == "" && t.Burst > 0 && t.Sustained > 0 &&
		t.Sustained < throttleFloor && t.Sustained < t.Burst*throttleRatio
}

func (t *Transfer) failed() bool   { return t != nil && t.Err != "" }
func (t *Transfer) timedOut() bool { return t != nil && t.TimedOut }

// Baseline is a direct measurement of the bulk endpoints without a proxy. It
// tells the caller whether the local link, rather than an outbound, is the
// limit.
type Baseline struct {
	Down *Transfer
	Up   *Transfer
}

// MeasureBaseline transfers the same data as the stability test directly. A
// transfer that stands still for the given time has failed.
func MeasureBaseline(ctx context.Context, s *Stability, stall time.Duration) Baseline {
	var b Baseline
	b.Down, b.Up = s.transfer(ctx, &http.Transport{}, stall, 0)
	return b
}

// transfer runs the bulk transfers over tr. It keeps the connection alive
// between chunks, so they do not pay for a new handshake. A failed download
// makes the upload pointless. uploadRate is the rate to expect from the upload,
// 0 when it is not known.
func (s *Stability) transfer(ctx context.Context, tr *http.Transport, stall time.Duration, uploadRate float64) (down, up *Transfer) {
	defer tr.CloseIdleConnections()
	client := newClient(tr, 0)
	if s.DownURL != "" {
		if down = measureDownload(ctx, client, s.DownURL, s.Bytes, stall, s.Timeout); down.failed() {
			return down, nil
		}
	}
	if s.UpURL != "" {
		up = s.upload(ctx, client, stall, uploadRate)
	}
	return down, up
}

// upload measures the bulk upload. Nothing shows how far an upload is (see
// measureUpload), so one that stands still is recognized by the time it takes
// compared with what its trial promised.
func (s *Stability) upload(ctx context.Context, client *http.Client, stall time.Duration, rate float64) *Transfer {
	limit := s.Timeout
	if rate > 0 {
		expected := time.Duration(float64(s.Bytes) / rate * float64(time.Second))
		limit = min(limit, max(stall, 3*expected))
	}
	up := measureUpload(ctx, client, s.UpURL, s.Bytes, limit)
	if up.Err != errTimeout {
		return up
	}
	if limit < s.Timeout {
		up.Err = errStalled.Error()
	} else if rate > 0 {
		// The trial went through and was slow enough to explain this.
		up.Err, up.TimedOut = "", true
		up.Sustained = min(rate, float64(s.Bytes)/up.Elapsed.Seconds())
	}
	return up
}

// measureDownload fetches up to size bytes, in chunks the default endpoint
// accepts, and measures the progress across all of them. It fails when nothing
// arrives for the stall time. Data that still flows at the time limit is a
// slow download, not a failed one.
func measureDownload(ctx context.Context, client *http.Client, url string, size int64, stall, limit time.Duration) *Transfer {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	watchdog := time.AfterFunc(stall, func() { abort(errStalled) })
	defer watchdog.Stop()

	p := progress{alive: func() { watchdog.Reset(stall) }}
	for p.bytes < size {
		want := min(size-p.bytes, MaxDownloadChunk)
		n, err := p.download(ctx, client, url, want)
		if err != nil {
			t := p.transfer()
			cause := context.Cause(ctx)
			switch {
			case errors.Is(cause, context.DeadlineExceeded) && p.bytes >= stallBytes:
				t.TimedOut = true
			case cause != nil:
				t.Err = requestError(cause)
			default:
				t.Err = requestError(err)
			}
			return t
		}
		if n < want {
			// The source is shorter than requested; keep what arrived.
			break
		}
	}
	return p.transfer()
}

// progress records how far a download was at each moment.
type progress struct {
	bytes    int64
	start    time.Time
	marks    []mark
	alive    func() // called for every stallBytes that arrive
	reported int64  // bytes at the last call
}

type mark struct {
	bytes int64
	at    time.Duration
}

func (p *progress) download(ctx context.Context, client *http.Client, url string, want int64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	n, err := io.Copy(p, io.LimitReader(resp.Body, want))
	if err == nil && n == 0 {
		err = errors.New("no data")
	}
	return n, err
}

// Write counts and discards the data.
func (p *progress) Write(b []byte) (int, error) {
	if p.start.IsZero() {
		p.start = time.Now()
	}
	p.bytes += int64(len(b))
	p.marks = append(p.marks, mark{bytes: p.bytes, at: time.Since(p.start)})
	if p.bytes-p.reported >= stallBytes {
		p.reported = p.bytes
		p.alive()
	}
	return len(b), nil
}

// transfer computes the rates of what was recorded.
func (p *progress) transfer() *Transfer {
	t := &Transfer{Bytes: p.bytes}
	if len(p.marks) == 0 {
		return t
	}
	last := p.marks[len(p.marks)-1]
	t.Elapsed = last.at
	if m := p.markAt(burstWindow); m.at > 0 {
		t.Burst = float64(m.bytes) / m.at.Seconds()
	}
	// A short transfer still gets a sustained window: its second half.
	start := min(int64(sustainedFrom), last.bytes/2)
	if m := p.markAt(start); last.bytes-start >= minSustained && last.at > m.at {
		t.Sustained = float64(last.bytes-m.bytes) / (last.at - m.at).Seconds()
	}
	return t
}

// markAt returns the first mark at or after n bytes, or the last mark.
func (p *progress) markAt(n int64) mark {
	for _, m := range p.marks {
		if m.bytes >= n {
			return m
		}
	}
	return p.marks[len(p.marks)-1]
}

// measureUpload sends size bytes and times them until the server answers: the
// local proxy accepts the body into its buffers long before it is delivered.
func measureUpload(ctx context.Context, client *http.Client, url string, size int64, limit time.Duration) *Transfer {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	body := &uploadBody{left: size}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		return &Transfer{Err: requestError(err)}
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	start := time.Now()
	resp, err := client.Do(req)
	t := &Transfer{Bytes: body.sent.Load(), Elapsed: time.Since(start)}
	if err != nil {
		t.Err = requestError(err)
		return t
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		t.Err = fmt.Sprintf("HTTP %d", resp.StatusCode)
	case t.Bytes < size:
		t.Err = "the server answered before it had the data"
	default:
		t.Sustained = float64(t.Bytes) / t.Elapsed.Seconds()
	}
	return t
}

// uploadBody is a body of zeros. The transport may still be reading it when
// the response has arrived, so the count is atomic.
type uploadBody struct {
	left int64
	sent atomic.Int64
}

func (u *uploadBody) Read(b []byte) (int, error) {
	if u.left == 0 {
		return 0, io.EOF
	}
	n := int(min(int64(len(b)), u.left))
	clear(b[:n])
	u.left -= int64(n)
	u.sent.Add(int64(n))
	return n, nil
}

// Jitter is a series of small requests after the bulk transfers. It shows
// whether an outbound that transfers fine still answers reliably.
type Jitter struct {
	Samples  int
	Failures int
	Min      time.Duration
	Max      time.Duration
}

// measureJitter sends small requests and reports the spread of their latency
// and how many failed.
func measureJitter(ctx context.Context, client *http.Client, url string, samples int) *Jitter {
	j := &Jitter{}
	for j.Samples < samples {
		if j.Samples > 0 && !sleep(ctx, jitterInterval) {
			break
		}
		latency, err := fetch(ctx, client, url)
		j.Samples++
		if err != nil {
			j.Failures++
			continue
		}
		if j.Min == 0 || latency < j.Min {
			j.Min = latency
		}
		j.Max = max(j.Max, latency)
	}
	return j
}
