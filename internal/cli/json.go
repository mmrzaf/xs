package cli

import (
	"encoding/json"
	"fmt"

	"xs/internal/probe"
)

// The JSON report is an interface for scripts: fields are only ever added.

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
	TimedOut  bool    `json:"timed_out,omitempty"`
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
		TimedOut:  t.TimedOut,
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
