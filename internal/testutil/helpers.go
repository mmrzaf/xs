// Package testutil contains helpers shared by xs tests. It is only imported by
// tests.
package testutil

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"

	"xs/internal/jsonx"
)

// FakeController is a switcher.Controller that records calls instead of
// running xray.
type FakeController struct {
	TestErr    error
	RestartErr error
	SettleErrs []error // consumed one per Settle call; empty means success
	Active     bool

	Tested   []string // contents of the files passed to Test
	Restarts int
	Settles  int
}

func (f *FakeController) Test(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f.Tested = append(f.Tested, string(data))
	return f.TestErr
}

func (f *FakeController) Restart() error {
	f.Restarts++
	return f.RestartErr
}

func (f *FakeController) Settle() error {
	f.Settles++
	if len(f.SettleErrs) == 0 {
		return nil
	}
	err := f.SettleErrs[0]
	f.SettleErrs = f.SettleErrs[1:]
	return err
}

func (f *FakeController) IsActive() bool { return f.Active }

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
