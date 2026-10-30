package cli

import (
	"os"
	"testing"

	"xs/internal/testutil"
)

func TestMain(m *testing.M) {
	if code, ok := testutil.RunFakeXray(); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
