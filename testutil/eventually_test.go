package testutil_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/goleak"

	"github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

func TestEventually(t *testing.T) {
	t.Parallel()
	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		state := 0
		condition := func(_ context.Context) bool {
			defer func() {
				state++
			}()
			return state > 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
		defer cancel()
		testutil.Eventually(ctx, t, condition, testutil.IntervalFast)
	})

	t.Run("ChecksImmediately", func(t *testing.T) {
		t.Parallel()
		calls := 0
		condition := func(_ context.Context) bool {
			calls++
			return true
		}
		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
		defer cancel()
		// A tick longer than the context timeout means the condition
		// can only be satisfied by the initial check.
		ok := testutil.Eventually(ctx, t, condition, testutil.WaitLong)
		assert.True(t, ok)
		assert.Equal(t, 1, calls)
	})

	t.Run("DoneContext", func(t *testing.T) {
		t.Parallel()
		called := false
		condition := func(_ context.Context) bool {
			called = true
			return true
		}
		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
		cancel()
		fakeT := &recordingTB{}
		ok := testutil.Eventually(ctx, fakeT, condition, testutil.IntervalFast)
		assert.False(t, ok)
		assert.False(t, called, "condition must not run with a done context")
		assert.True(t, fakeT.failed, "done context must fail the test")
	})

	t.Run("Panic", func(t *testing.T) {
		t.Parallel()

		panicky := func() {
			mockT := new(testing.T)
			condition := func(_ context.Context) bool { return true }
			testutil.Eventually(context.Background(), mockT, condition, testutil.IntervalFast)
		}
		assert.Panics(t, panicky)
	})
}

// recordingTB records failures instead of failing the real test.
type recordingTB struct {
	testing.TB
	failed bool
}

func (*recordingTB) Helper()      {}
func (*recordingTB) Name() string { return "recordingTB" }
func (r *recordingTB) Errorf(string, ...any) {
	r.failed = true
}
