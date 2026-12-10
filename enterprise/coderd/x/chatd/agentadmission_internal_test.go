package chatd

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/entitlements"
	"github.com/coder/coder/v2/codersdk"
)

func TestAgentCapacityUnlock(t *testing.T) {
	t.Parallel()

	feat := func(enabled bool, limit, hard, actual *int64) *codersdk.Feature {
		return &codersdk.Feature{Entitlement: codersdk.EntitlementEntitled, Enabled: enabled, Limit: limit, HardLimit: hard, Actual: actual}
	}
	for _, tc := range []struct {
		name     string
		feature  *codersdk.Feature
		unlocked bool
	}{
		{"EnabledNoUsage", feat(true, nil, nil, nil), true},
		{"RemainingHours", feat(true, new(int64(100)), nil, new(int64(40))), true},
		{"AtAllocationNoHardLimit", feat(true, new(int64(100)), nil, new(int64(100))), true},
		{"OverAllocationNoHardLimit", feat(true, new(int64(100)), nil, new(int64(150))), true},
		{"BelowHardLimit", feat(true, new(int64(100)), new(int64(120)), new(int64(119))), true},
		{"AtHardLimit", feat(true, new(int64(100)), new(int64(120)), new(int64(120))), false},
		{"AboveHardLimit", feat(true, new(int64(100)), new(int64(120)), new(int64(121))), false},
		{"HardLimitEqualsAllocation", feat(true, new(int64(100)), new(int64(100)), new(int64(100))), false},
		{"DisabledZeroAllocation", feat(false, new(int64(0)), nil, nil), false},
		{"NoFeature", nil, false},
	} {
		set := entitlements.New()
		if tc.feature != nil {
			set.Modify(func(e *codersdk.Entitlements) { e.Features[codersdk.FeatureAgentRuntimeHours] = *tc.feature })
		}
		require.Equal(t, tc.unlocked, NewAgentCapacityUnlock(set).Unlocked(), tc.name)
	}

	// Tracks live entitlement updates.
	set := entitlements.New()
	unlock := NewAgentCapacityUnlock(set)
	require.False(t, unlock.Unlocked())
	set.Modify(func(e *codersdk.Entitlements) {
		e.Features[codersdk.FeatureAgentRuntimeHours] = *feat(true, nil, new(int64(120)), new(int64(119)))
	})
	require.True(t, unlock.Unlocked())
	set.Modify(func(e *codersdk.Entitlements) {
		f := e.Features[codersdk.FeatureAgentRuntimeHours]
		f.Actual = new(int64(120))
		e.Features[codersdk.FeatureAgentRuntimeHours] = f
	})
	require.False(t, unlock.Unlocked())
}
