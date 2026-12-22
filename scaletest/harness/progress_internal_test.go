package harness

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestProgressReporter(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	mClock := quartz.NewMock(t)
	logs := &logCounters{}
	logs.retained.Store(2048)
	logs.discarded.Store(1024)

	var out bytes.Buffer
	p := startProgressReporter(ctx, &out, mClock, 10, logs)

	for range 9 {
		p.runStarted()
	}
	p.runFinished("test/0", time.Second, nil)
	p.runFinished("test/1", time.Second, xerrors.New("first line\nsecond line"))
	p.runFinished("test/2", 1500*time.Millisecond, xerrors.New(strings.Repeat("x", 300)))
	for i := 3; i < 8; i++ {
		p.runFinished("test/"+strconv.Itoa(i), time.Second, xerrors.New("boom"))
	}

	// The failure window has elapsed, so the next failure is written again.
	mClock.Advance(progressInterval).MustWait(ctx)
	p.runFinished("test/8", time.Second, xerrors.New("late"))
	p.stop()
	// Nothing is written after stop.
	p.runFinished("test/9", time.Second, xerrors.New("after stop"))

	want := strings.Join([]string{
		"harness: starting 10 runs",
		"harness: FAIL test/1 after 1s: first line ...",
		"harness: FAIL test/2 after 1.5s: " + strings.Repeat("x", progressErrorLimit) + " ...",
		"harness: FAIL test/3 after 1s: boom",
		"harness: FAIL test/4 after 1s: boom",
		"harness: FAIL test/5 after 1s: boom",
		"harness: progress: 8/10 done (1 pass, 7 fail), 1 running, elapsed 10s, logs 2.0 KiB retained, 1.0 KiB dropped, 2 failure lines suppressed",
		"harness: FAIL test/8 after 1s: late",
		"harness: finished: 9/10 done (1 pass, 8 fail), 0 running, elapsed 10s, logs 2.0 KiB retained, 1.0 KiB dropped",
		"",
	}, "\n")
	assert.Equal(t, want, out.String())
}
