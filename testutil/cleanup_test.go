package testutil_test

import (
	"runtime"
	"sync/atomic"
	"testing"
	"weak"

	"github.com/stretchr/testify/assert"

	"github.com/coder/coder/v2/testutil"
)

func TestCleanup(t *testing.T) {
	t.Parallel()

	var ran atomic.Bool
	captured := make(chan weak.Pointer[[64]byte], 1)

	// The parallel subtest below runs after this function returns, and this
	// cleanup runs after the subtest and its cleanups have completed. At that
	// point this test still holds the subtest, as the testing package does
	// for every parallel test until the test binary exits.
	t.Cleanup(func() {
		runtime.GC()
		assert.True(t, ran.Load(), "cleanup function did not run")
		select {
		case p := <-captured:
			assert.Nil(t, p.Value(), "cleanup function is still reachable after it ran")
		default:
			assert.Fail(t, "subtest did not run")
		}
	})

	t.Run("Parallel", func(t *testing.T) {
		t.Parallel()

		big := new([64]byte)
		captured <- weak.Make(big)
		testutil.Cleanup(t, func() {
			ran.Store(true)
			runtime.KeepAlive(big)
		})
	})
}
