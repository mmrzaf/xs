package switcher

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"xs/internal/store"
	"xs/internal/testutil"
)

// fixture is a switcher on an empty config directory with a fake service.
type fixture struct {
	Switcher
	t   *testing.T
	ctl *testutil.FakeController
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctl := &testutil.FakeController{}
	return &fixture{Switcher{Store: store.Store{Dir: t.TempDir()}, Ctl: ctl}, t, ctl}
}

func (f *fixture) apply(ctx context.Context, content string) (bool, error) {
	return f.Apply(ctx, func() ([]byte, error) { return []byte(content), nil })
}

func (f *fixture) mustApply(contents ...string) {
	f.t.Helper()
	for _, content := range contents {
		if _, err := f.apply(context.Background(), content); err != nil {
			f.t.Fatal(err)
		}
	}
}

// expectFiles checks the whole config directory: "" means the file must not
// exist, and nothing else may be left behind.
func (f *fixture) expectFiles(config, prev string) {
	f.t.Helper()
	want := map[string]string{}
	if config != "" {
		want["config.json"] = config
	}
	if prev != "" {
		want["config.json.prev"] = prev
	}
	got := map[string]string{}
	entries, err := os.ReadDir(f.Store.Dir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(f.Store.Dir + "/" + e.Name())
		if err != nil {
			f.t.Fatal(err)
		}
		got[e.Name()] = string(data)
	}
	if !reflect.DeepEqual(got, want) {
		f.t.Errorf("config directory = %q, want %q", got, want)
	}
}

func expectError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one with %q", parts)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error = %q, want it to contain %q", err, part)
		}
	}
}

func TestApplyKeepsPrevious(t *testing.T) {
	f := newFixture(t)
	restarted, err := f.apply(context.Background(), "one")
	if err != nil || !restarted {
		t.Fatalf("Apply = %v, %v", restarted, err)
	}
	f.expectFiles("one", "")
	if f.ctl.Restarts != 1 || !reflect.DeepEqual(f.ctl.Tested, []string{"one"}) {
		t.Errorf("restarts = %d, tested = %q", f.ctl.Restarts, f.ctl.Tested)
	}
	info, err := os.Stat(f.Store.ConfigPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("config.json mode = %v, %v", info.Mode().Perm(), err)
	}
	f.mustApply("two", "three")
	f.expectFiles("three", "two")
	if f.ctl.Settles != 0 {
		t.Error("without a Check nothing may wait for the service")
	}
}

func TestApplyUnchanged(t *testing.T) {
	f := newFixture(t)
	f.mustApply("one", "two")

	restarted, err := f.apply(context.Background(), "two")
	if err != nil || restarted || f.ctl.Restarts != 2 {
		t.Errorf("Apply = %v, %v with %d restarts, want nothing touched", restarted, err, f.ctl.Restarts)
	}

	f.ctl.Down = true
	restarted, err = f.apply(context.Background(), "two")
	if err != nil || !restarted || f.ctl.Restarts != 3 {
		t.Errorf("a stopped service: Apply = %v, %v with %d restarts", restarted, err, f.ctl.Restarts)
	}
	f.expectFiles("two", "one")
}

// xs was killed after writing config.json and before restarting the service.
func TestApplyRestartsServiceOlderThanConfig(t *testing.T) {
	f := newFixture(t)
	f.mustApply("one")
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(f.Store.ConfigPath(), later, later); err != nil {
		t.Fatal(err)
	}
	restarted, err := f.apply(context.Background(), "one")
	if err != nil || !restarted || f.ctl.Restarts != 2 {
		t.Errorf("Apply = %v, %v with %d restarts, want the service restarted", restarted, err, f.ctl.Restarts)
	}
}

func TestApplyRejectedByXray(t *testing.T) {
	f := newFixture(t)
	f.mustApply("good")
	f.ctl.TestErr = errors.New("xray rejected the config: unknown field")
	_, err := f.apply(context.Background(), "bad")
	if err == nil || err.Error() != f.ctl.TestErr.Error() {
		t.Errorf("error = %v, want the validation error unchanged", err)
	}
	f.expectFiles("good", "")
	if f.ctl.Restarts != 1 {
		t.Error("the service must not be restarted for a rejected config")
	}
}

func TestApplyBuildError(t *testing.T) {
	f := newFixture(t)
	f.mustApply("good")
	want := errors.New("cannot build")
	if _, err := f.Apply(context.Background(), func() ([]byte, error) { return nil, want }); !errors.Is(err, want) {
		t.Errorf("error = %v", err)
	}
	f.expectFiles("good", "")
}

func TestApplyRollsBack(t *testing.T) {
	cases := map[string]struct {
		fail func(*fixture)
		want string
	}{
		"service dies": {
			func(f *fixture) { f.ctl.SettleErrs = []error{errors.New("service is failed")} },
			"service is failed",
		},
		"no traffic": {
			func(f *fixture) { f.Check.Verify = func(context.Context) error { return errors.New("timeout") } },
			"the service does not pass traffic: timeout",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.mustApply("one", "two")
			f.Check = &Check{Settle: time.Second}
			c.fail(f)
			restarted, err := f.apply(context.Background(), "three")
			expectError(t, err, c.want, "the previous config was restored")
			if restarted || f.ctl.Restarts != 4 {
				t.Errorf("restarted = %v after %d restarts, want the failed one and the way back", restarted, f.ctl.Restarts)
			}
			f.expectFiles("two", "one")
		})
	}
}

func TestApplyFailureOnFirstConfig(t *testing.T) {
	f := newFixture(t)
	f.ctl.RestartErr = errors.New("no such unit")
	_, err := f.apply(context.Background(), "one")
	expectError(t, err, "no such unit", "removed again")
	f.expectFiles("", "")
}

func TestApplyReportsFailedRollback(t *testing.T) {
	f := newFixture(t)
	f.mustApply("one")
	f.ctl.RestartErr = errors.New("systemd is gone")
	_, err := f.apply(context.Background(), "two")
	expectError(t, err, "restoring the previous config also failed")
	f.expectFiles("one", "")
}

func TestApplyCheckOnUnchangedConfig(t *testing.T) {
	f := newFixture(t)
	f.mustApply("one")
	verified := 0
	f.Check = &Check{Settle: time.Second, Verify: func(context.Context) error { verified++; return nil }}
	restarted, err := f.apply(context.Background(), "one")
	if err != nil || restarted || verified != 1 || f.ctl.Restarts != 1 {
		t.Errorf("Apply = %v, %v; verified %d times, %d restarts; want a check without a restart",
			restarted, err, verified, f.ctl.Restarts)
	}

	f.Check.Verify = func(context.Context) error { return errors.New("timeout") }
	_, err = f.apply(context.Background(), "one")
	expectError(t, err, "does not pass traffic", "was not changed")
	if f.ctl.Restarts != 1 {
		t.Error("a failed check of an unchanged config must not restart the service")
	}
	f.expectFiles("one", "")
}

func TestApplyInterrupted(t *testing.T) {
	t.Run("before the switch", func(t *testing.T) {
		f := newFixture(t)
		f.mustApply("one")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := f.apply(ctx, "two"); !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v", err)
		}
		f.expectFiles("one", "")
		if f.ctl.Restarts != 1 {
			t.Error("the service must not be restarted")
		}
	})
	t.Run("while the service settles", func(t *testing.T) {
		f := newFixture(t)
		f.mustApply("one")
		ctx, cancel := context.WithCancel(context.Background())
		f.Check = &Check{Settle: time.Second}
		f.ctl.OnSettle = cancel
		_, err := f.apply(ctx, "two")
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v", err)
		}
		expectError(t, err, "the previous config was restored")
		f.expectFiles("one", "")
		if f.ctl.Restarts != 3 {
			t.Errorf("restarts = %d, want the way back to ignore the interruption", f.ctl.Restarts)
		}
	})
	t.Run("while traffic is checked", func(t *testing.T) {
		f := newFixture(t)
		f.mustApply("one")
		ctx, cancel := context.WithCancel(context.Background())
		f.Check = &Check{Settle: time.Second, Verify: func(context.Context) error {
			cancel()
			return errors.New("request aborted")
		}}
		_, err := f.apply(ctx, "two")
		if err == nil || strings.Contains(err.Error(), "does not pass traffic") {
			t.Errorf("error = %v; an interrupted check says nothing about the traffic", err)
		}
		f.expectFiles("one", "")
	})
}

func TestApplyPreviousSwapsBackAndForth(t *testing.T) {
	f := newFixture(t)
	f.mustApply("a", "b")
	for _, want := range [][2]string{{"a", "b"}, {"b", "a"}} {
		if _, err := f.Apply(context.Background(), f.Store.ReadPrev); err != nil {
			t.Fatal(err)
		}
		f.expectFiles(want[0], want[1])
	}
}
