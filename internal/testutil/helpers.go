// Package testutil contains helpers shared by xs tests. It is only imported by
// tests.
package testutil

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"xs/internal/jsonx"
	"xs/internal/outbound"
	"xs/internal/xray"
)

// FakeController is a switcher.Controller that records calls instead of
// running xray. The service it describes starts out running since a moment
// before the test touched any file; a restart starts it anew.
type FakeController struct {
	TestErr     error
	RestartErr  error
	SettleErrs  []error  // consumed one per Settle call; empty means success
	Down        bool     // the service is stopped
	Command     string   // the unit's ExecStart
	OnSettle    func()   // called by Settle before it returns
	Tested      []string // contents of the files passed to Test
	Restarts    int
	Settles     int
	lastRestart time.Time
}

func (f *FakeController) Test(_ context.Context, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f.Tested = append(f.Tested, string(data))
	return f.TestErr
}

func (f *FakeController) Restart(ctx context.Context) error {
	f.Restarts++
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if f.RestartErr != nil {
		return f.RestartErr
	}
	f.Down = false
	f.lastRestart = time.Now()
	return nil
}

func (f *FakeController) Settle(ctx context.Context, _ time.Duration) error {
	f.Settles++
	if f.OnSettle != nil {
		f.OnSettle()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(f.SettleErrs) == 0 {
		return nil
	}
	err := f.SettleErrs[0]
	f.SettleErrs = f.SettleErrs[1:]
	return err
}

func (f *FakeController) Status(context.Context) xray.Status {
	if f.Down {
		return xray.Status{State: "inactive", Command: f.Command}
	}
	return xray.Status{State: "active", Started: f.lastRestart, Command: f.Command}
}

// Expect checks that the value at path equals want (compared as text).
func Expect(t testing.TB, doc map[string]any, want any, path ...any) {
	t.Helper()
	if got := jsonx.At(doc, path...); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v = %v, want %v", path, got, want)
	}
}

// VLESSOutbound returns a minimal VLESS outbound for tests.
func VLESSOutbound(address string) map[string]any {
	return map[string]any{
		"protocol": "vless",
		"settings": map[string]any{
			"vnext": []any{map[string]any{
				"address": address,
				"port":    443,
				"users":   []any{map[string]any{"id": "u", "encryption": "none"}},
			}},
		},
	}
}

// Server returns the one-outbound profile of VLESSOutbound.
func Server(address string) outbound.Profile { return outbound.Single(VLESSOutbound(address)) }

// NewTarget starts an HTTP server that answers every request with status.
func NewTarget(t testing.TB, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// NewStabilityTarget starts an HTTP server with the endpoints of a stability
// test: /down serves size bytes, /up accepts and counts a body, and every
// other path answers 204. The counter holds the upload bytes received.
func NewStabilityTarget(t testing.TB, size int) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	payload := bytes.Repeat([]byte("x"), size)
	var uploaded atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/down", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	})
	mux.HandleFunc("/up", func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		uploaded.Store(n)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &uploaded
}
