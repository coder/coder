package workspaceapps_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/workspaceapps"
)

func TestReplayCache(t *testing.T) {
	t.Parallel()

	t.Run("SecondUseRejectedUntilExpiry", func(t *testing.T) {
		t.Parallel()

		cache := workspaceapps.NewReplayCache(10)
		now := time.Now()
		expiry := now.Add(time.Minute)

		require.NoError(t, cache.Use("a", expiry, now))
		require.ErrorIs(t, cache.Use("a", expiry, now), workspaceapps.ErrReplayed)
		require.NoError(t, cache.Use("b", expiry, now))
		require.Error(t, cache.Use("", expiry, now), "an empty ID is never accepted")

		// Validation accepts a payload up to and including its expiry, so
		// the ID is still remembered at that instant.
		require.ErrorIs(t, cache.Use("a", expiry, expiry), workspaceapps.ErrReplayed)

		// Once the payload has expired its ID may be forgotten.
		later := expiry.Add(time.Nanosecond)
		require.NoError(t, cache.Use("a", later.Add(time.Minute), later))
	})

	// A purge by a request with a later clock reading must not forget an ID
	// that a slower request, validated before the ID expired, then reuses.
	t.Run("PurgeKeepsReplaysRefused", func(t *testing.T) {
		t.Parallel()

		cache := workspaceapps.NewReplayCache(3)
		now := time.Now()
		expiry := now.Add(time.Minute)

		require.NoError(t, cache.Use("x", expiry, now))
		require.NoError(t, cache.Use("w", expiry, now))
		require.NoError(t, cache.Use("z", expiry.Add(10*time.Minute), now))
		// Full: this purges x and w.
		require.NoError(t, cache.Use("y", expiry.Add(2*time.Minute), expiry.Add(time.Nanosecond)))

		// A replay of x validated at its expiry is still refused.
		require.ErrorIs(t, cache.Use("x", expiry, expiry), workspaceapps.ErrReplayed)
		// An ID that expires after the purge is accepted.
		require.NoError(t, cache.Use("v", expiry.Add(time.Minute), expiry))
	})

	t.Run("FullCacheFailsClosed", func(t *testing.T) {
		t.Parallel()

		cache := workspaceapps.NewReplayCache(2)
		now := time.Now()

		require.NoError(t, cache.Use("a", now.Add(time.Second), now))
		require.NoError(t, cache.Use("b", now.Add(time.Minute), now))
		// Full of unexpired IDs: refuse rather than evict one, and say so.
		require.ErrorIs(t, cache.Use("c", now.Add(time.Minute), now), workspaceapps.ErrReplayCacheFull)

		// Expired IDs make room again, and unexpired ones are kept.
		later := now.Add(2 * time.Second)
		require.NoError(t, cache.Use("c", later.Add(time.Minute), later))
		require.ErrorIs(t, cache.Use("b", later.Add(time.Minute), later), workspaceapps.ErrReplayed)
		require.ErrorIs(t, cache.Use("d", later.Add(time.Minute), later), workspaceapps.ErrReplayCacheFull)
	})
}
