package probe

import (
	"slices"
	"strings"
	"time"
)

// State is the verdict for one outbound. It never claims more than was tested:
// StateReachable is all a run without a stability test can establish.
type State string

const (
	StateReachable   State = "reachable"
	StateStable      State = "stable"
	StateThrottled   State = "throttled"
	StateSlow        State = "slow"
	StateLossy       State = "lossy"
	StateBroken      State = "broken"
	StateUnreachable State = "unreachable"
	StateCancelled   State = "cancelled"
)

// Result is the outcome of testing one outbound.
type Result struct {
	Name      string
	OK        bool
	Cancelled bool          // the test was interrupted, so there is no verdict
	Latency   time.Duration // best time to fetch the probe URL through the outbound
	Attempts  int           // latency requests made
	Failures  int           // latency requests that failed
	Down      *Transfer     // download test, nil when not run
	Up        *Transfer     // upload test, nil when not run
	Jitter    *Jitter       // latency samples after the transfers, nil when not run
	Err       string
}

// Tested reports whether a stability test ran.
func (r Result) Tested() bool { return r.Down != nil || r.Up != nil || r.Jitter != nil }

// State returns the verdict for the result.
func (r Result) State() State {
	switch {
	case r.Cancelled:
		return StateCancelled
	case !r.OK:
		return StateUnreachable
	case r.Down.failed() || r.Up.failed():
		return StateBroken
	case r.Down.Throttled():
		return StateThrottled
	case r.Down.timedOut() || r.Up.timedOut():
		return StateSlow
	case r.Jitter != nil && r.Jitter.Failures > 0:
		return StateLossy
	case r.Tested():
		return StateStable
	default:
		return StateReachable
	}
}

// Usable reports whether the outbound carries traffic, well or not.
func (r Result) Usable() bool { return r.rank() <= 1 }

// rank groups results: usable outbounds first, then throttled, slow or lossy
// ones, then outbounds whose transfers failed, then unreachable ones.
func (r Result) rank() int {
	switch r.State() {
	case StateReachable, StateStable:
		return 0
	case StateThrottled, StateSlow, StateLossy:
		return 1
	case StateBroken:
		return 2
	default:
		return 3
	}
}

// rate is the slower of the two directions, which is the useful throughput of
// the outbound, or 0 when it was not measured.
func (r Result) rate() float64 {
	var slowest float64
	for _, t := range []*Transfer{r.Down, r.Up} {
		if rate := t.Rate(); rate > 0 && (slowest == 0 || rate < slowest) {
			slowest = rate
		}
	}
	return slowest
}

// compare orders a before b when it is the better outbound.
func compare(a, b Result) int {
	if d := a.rank() - b.rank(); d != 0 {
		return d
	}
	if ra, rb := a.rate(), b.rate(); a.rank() <= 1 && ra != rb {
		if ra > rb {
			return -1
		}
		return 1
	}
	if a.Latency != b.Latency {
		if a.Latency < b.Latency {
			return -1
		}
		return 1
	}
	return strings.Compare(a.Name, b.Name)
}

// Sort orders results from the best outbound to the worst.
func Sort(results []Result) { slices.SortStableFunc(results, compare) }

// Fastest returns the best reachable outbound. Without a stability test that
// is the one with the lowest latency. With one, it is the one with the highest
// sustained rate, and outbounds that throttle, crawl, lose requests or
// fail a transfer come after the ones that hold their speed.
func Fastest(results []Result) (Result, bool) {
	var best Result
	for _, r := range results {
		if r.OK && (!best.OK || compare(r, best) < 0) {
			best = r
		}
	}
	return best, best.OK
}

// An outbound must beat the one in use by these margins to be worth a switch.
// Two runs against the same server easily differ by more than a few
// milliseconds, and every switch drops the open connections.
const (
	latencyMargin = 0.8 // at most this share of the current latency
	latencyGain   = 20 * time.Millisecond
	rateMargin    = 1.25 // at least this multiple of the current rate
)

// WorthSwitching reports whether best is clearly better than current rather
// than ahead by measurement noise.
func WorthSwitching(current, best Result) bool {
	if current.rank() != best.rank() {
		return best.rank() < current.rank()
	}
	if rc, rb := current.rate(), best.rate(); rc > 0 && rb > 0 {
		return rb >= rc*rateMargin
	}
	return best.Latency <= current.Latency-latencyGain &&
		float64(best.Latency) <= float64(current.Latency)*latencyMargin
}
