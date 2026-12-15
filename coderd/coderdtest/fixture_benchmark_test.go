//go:build fixturebench

package coderdtest_test

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// TestFixtureBenchmark uses *testing.T because New omits the recording
// authorizer for *testing.B. Run one case per process to separate the first
// sample from warm repeats, e.g. from the repository root:
//
//	go test -tags testsmallbatch,fixturebench -run '^TestFixtureBenchmark$/^New$' -count=11 -v ./coderd/coderdtest
func TestFixtureBenchmark(t *testing.T) {
	t.Parallel()
	if os.Getenv("CODER_PG_CONNECTION_URL") != "" {
		t.Fatal("unset CODER_PG_CONNECTION_URL to clone a fresh database per sample")
	}

	// Register first so the timer includes all fixture cleanups, including DROP DATABASE.
	startTimer := func(t *testing.T) {
		start := time.Now()
		testutil.Cleanup(t, func() {
			if !t.Failed() {
				t.Logf("%s: %d ns/op", t.Name(), time.Since(start).Nanoseconds())
			}
		})
	}

	t.Run("DB", func(t *testing.T) {
		startTimer(t)
		dbtestutil.NewDB(t, dbtestutil.WithLazyPubsub())
	})
	t.Run("New", func(t *testing.T) {
		startTimer(t)
		coderdtest.New(t, nil)
	})
	t.Run("FirstUser", func(t *testing.T) {
		startTimer(t)
		client := coderdtest.New(t, nil)
		first := coderdtest.CreateFirstUser(t, client)
		me, err := client.User(t.Context(), codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, first.UserID, me.ID)
	})
}
