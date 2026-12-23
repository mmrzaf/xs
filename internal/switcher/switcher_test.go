package switcher

import (
	"errors"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"xs/internal/store"
	"xs/internal/testutil"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func fileMissing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, os.ErrNotExist)
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func newSwitcher(t *testing.T, ctl *testutil.FakeController) Switcher {
	t.Helper()
	return Switcher{Store: store.Store{Dir: t.TempDir()}, Ctl: ctl}
}

func TestApplyVerifyFailureRestores(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	if _, err := sw.Apply([]byte("one")); err != nil {
		t.Fatal(err)
	}
	sw.Check = true
	sw.Verify = func() error { return errors.New("no traffic") }

	changed, err := sw.Apply([]byte("two"))
	if changed || err == nil || !strings.Contains(err.Error(), "does not pass traffic") {
		t.Fatalf("Apply = %v, %v", changed, err)
	}
	if got := readFile(t, sw.Store.ConfigPath()); got != "one" {
		t.Errorf("config.json = %q, want the restored config", got)
	}
	if !fileMissing(sw.Store.PrevPath()) {
		t.Error("config.json.prev must be cleared when there was no previous file")
	}
	if ctl.Restarts != 3 {
		t.Errorf("restarts = %d, want 3 (initial, failed switch, rollback)", ctl.Restarts)
	}
}

func TestApplyVerifySuccess(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	sw.Check = true
	sw.Verify = func() error { return nil }
	changed, err := sw.Apply([]byte("one"))
	if err != nil || !changed {
		t.Fatalf("Apply = %v, %v", changed, err)
	}
	if ctl.Settles != 1 {
		t.Errorf("settles = %d, want 1 with Check", ctl.Settles)
	}
}

func TestApplyWithoutCheckSkipsServiceChecks(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	sw.Verify = func() error { return errors.New("no traffic") }
	ctl.SettleErrs = []error{errors.New("service died")}

	changed, err := sw.Apply([]byte("one"))
	if err != nil || !changed {
		t.Fatalf("Apply = %v, %v", changed, err)
	}
	if ctl.Settles != 0 {
		t.Errorf("settles = %d, want 0 without Check", ctl.Settles)
	}
}

func TestApplyFirstConfig(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)

	changed, err := sw.Apply([]byte("one"))
	if err != nil || !changed {
		t.Fatalf("Apply = %v, %v", changed, err)
	}
	if got := readFile(t, sw.Store.ConfigPath()); got != "one" {
		t.Errorf("config.json = %q", got)
	}
	if !fileMissing(sw.Store.PrevPath()) {
		t.Error("config.json.prev must not exist after the first config")
	}
	if got := dirNames(t, sw.Store.Dir); !reflect.DeepEqual(got, []string{"config.json"}) {
		t.Errorf("config directory = %v, want only config.json", got)
	}
	if ctl.Restarts != 1 || len(ctl.Tested) != 1 || ctl.Tested[0] != "one" {
		t.Errorf("restarts = %d, tested = %q", ctl.Restarts, ctl.Tested)
	}
	info, err := os.Stat(sw.Store.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config.json mode = %v", info.Mode().Perm())
	}
}

func TestApplyKeepsPrevious(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	for _, content := range []string{"one", "two", "three"} {
		if _, err := sw.Apply([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if got := readFile(t, sw.Store.ConfigPath()); got != "three" {
		t.Errorf("config.json = %q", got)
	}
	if got := readFile(t, sw.Store.PrevPath()); got != "two" {
		t.Errorf("config.json.prev = %q", got)
	}
}

func TestApplyUnchangedDoesNotRestart(t *testing.T) {
	ctl := &testutil.FakeController{Active: true}
	sw := newSwitcher(t, ctl)
	if _, err := sw.Apply([]byte("one")); err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Apply([]byte("two")); err != nil {
		t.Fatal(err)
	}
	restarts := ctl.Restarts

	changed, err := sw.Apply([]byte("two"))
	if err != nil || changed {
		t.Fatalf("Apply = %v, %v; want unchanged", changed, err)
	}
	if ctl.Restarts != restarts {
		t.Error("an unchanged config must not restart the service")
	}
	if got := readFile(t, sw.Store.PrevPath()); got != "one" {
		t.Errorf("config.json.prev = %q, want it untouched", got)
	}

	// Same content but the service is down: it is started again.
	ctl.Active = false
	changed, err = sw.Apply([]byte("two"))
	if err != nil || !changed || ctl.Restarts != restarts+1 {
		t.Errorf("inactive service: changed = %v, err = %v, restarts = %d", changed, err, ctl.Restarts)
	}
	if got := readFile(t, sw.Store.PrevPath()); got != "one" {
		t.Errorf("config.json.prev = %q, want it untouched", got)
	}
}

func TestApplyCheckRechecksUnchangedConfig(t *testing.T) {
	ctl := &testutil.FakeController{Active: true}
	sw := newSwitcher(t, ctl)
	if _, err := sw.Apply([]byte("one")); err != nil {
		t.Fatal(err)
	}
	restarts := ctl.Restarts
	sw.Check = true
	sw.Verify = func() error { return nil }
	changed, err := sw.Apply([]byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Error("the config did not change")
	}
	if ctl.Restarts != restarts+1 || ctl.Settles != 1 {
		t.Errorf("checking an unchanged config must restart and settle: restarts=%d settles=%d", ctl.Restarts, ctl.Settles)
	}
}

func TestApplyRejectedByXray(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	if _, err := sw.Apply([]byte("good")); err != nil {
		t.Fatal(err)
	}

	ctl.TestErr = errors.New("xray rejected the config: unknown field")
	restarts := ctl.Restarts
	_, err := sw.Apply([]byte("bad"))
	if err == nil || err.Error() != ctl.TestErr.Error() {
		t.Fatalf("error = %v, want the validation error unchanged", err)
	}
	if got := readFile(t, sw.Store.ConfigPath()); got != "good" {
		t.Errorf("config.json = %q, must be untouched", got)
	}
	if !fileMissing(sw.Store.PrevPath()) {
		t.Error("config.json.prev must not be written for a rejected config")
	}
	if ctl.Restarts != restarts {
		t.Error("the service must not be restarted for a rejected config")
	}
	if got := dirNames(t, sw.Store.Dir); !reflect.DeepEqual(got, []string{"config.json"}) {
		t.Errorf("staged file left behind: %v", got)
	}
}

func TestApplyRollsBackWhenServiceFails(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	for _, content := range []string{"one", "two"} {
		if _, err := sw.Apply([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	restarts := ctl.Restarts

	// The service dies after restarting with "three"; the rollback restart works.
	sw.Check = true
	ctl.SettleErrs = []error{errors.New("service xray is failed after the restart")}
	_, err := sw.Apply([]byte("three"))
	if err == nil || !strings.Contains(err.Error(), "failed") || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("error = %v", err)
	}
	if got := readFile(t, sw.Store.ConfigPath()); got != "two" {
		t.Errorf("config.json = %q, want the previous config back", got)
	}
	if got := readFile(t, sw.Store.PrevPath()); got != "one" {
		t.Errorf("config.json.prev = %q, want it back to its old value", got)
	}
	if ctl.Restarts != restarts+2 {
		t.Errorf("restarts = %d, want the failed restart plus the rollback restart", ctl.Restarts-restarts)
	}
}

func TestApplyRollbackWithoutPrev(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	if _, err := sw.Apply([]byte("one")); err != nil {
		t.Fatal(err)
	}
	sw.Check = true
	ctl.SettleErrs = []error{errors.New("boom")}
	if _, err := sw.Apply([]byte("two")); err == nil {
		t.Fatal("expected an error")
	}
	if got := readFile(t, sw.Store.ConfigPath()); got != "one" {
		t.Errorf("config.json = %q", got)
	}
	if !fileMissing(sw.Store.PrevPath()) {
		t.Error("config.json.prev did not exist before and must not exist after the rollback")
	}
}

func TestApplyFailureOnFirstConfig(t *testing.T) {
	ctl := &testutil.FakeController{RestartErr: errors.New("no such unit")}
	sw := newSwitcher(t, ctl)
	if _, err := sw.Apply([]byte("one")); err == nil || !strings.Contains(err.Error(), "no such unit") {
		t.Errorf("error = %v", err)
	}
}

func TestApplyAlternatesWithBack(t *testing.T) {
	ctl := &testutil.FakeController{}
	sw := newSwitcher(t, ctl)
	for _, content := range []string{"a", "b"} {
		if _, err := sw.Apply([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	// Applying the previous config swaps the two, as `xs back` does.
	prev, err := sw.Store.ReadPrev()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Apply(prev); err != nil {
		t.Fatal(err)
	}
	if readFile(t, sw.Store.ConfigPath()) != "a" || readFile(t, sw.Store.PrevPath()) != "b" {
		t.Errorf("config = %q, prev = %q", readFile(t, sw.Store.ConfigPath()), readFile(t, sw.Store.PrevPath()))
	}
	prev, err = sw.Store.ReadPrev()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Apply(prev); err != nil {
		t.Fatal(err)
	}
	if readFile(t, sw.Store.ConfigPath()) != "b" || readFile(t, sw.Store.PrevPath()) != "a" {
		t.Errorf("config = %q, prev = %q", readFile(t, sw.Store.ConfigPath()), readFile(t, sw.Store.PrevPath()))
	}
}
