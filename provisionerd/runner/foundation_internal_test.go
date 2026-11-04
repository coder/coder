package runner

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

func TestFoundationApplyGuard(t *testing.T) {
	t.Parallel()

	resource := func(address string, actions ...string) *sdkproto.FoundationPlanSummary_ResourceChange {
		return &sdkproto.FoundationPlanSummary_ResourceChange{Address: address, Actions: actions}
	}
	output := func(name string, afterUnknown, sensitive bool, actions ...string) *sdkproto.FoundationPlanSummary_OutputChange {
		return &sdkproto.FoundationPlanSummary_OutputChange{Name: name, Actions: actions, AfterUnknown: afterUnknown, Sensitive: sensitive}
	}

	reviewed := &sdkproto.FoundationPlanSummary{
		ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
			resource("kubernetes_namespace.shared", "create"),
			resource("kubernetes_network_policy.egress", "delete", "create"),
		},
		OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
			output("namespace", true, false, "create"),
			output("token", false, true, "no-op"),
		},
	}

	t.Run("NoGuards", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, foundationApplyGuard(&proto.AcquiredJob_FoundationBuild{}, reviewed))
	})

	t.Run("ExpectedPlanMatches", func(t *testing.T) {
		t.Parallel()
		// Order, after_unknown, and sensitivity do not matter.
		fresh := &sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
				resource("kubernetes_network_policy.egress", "delete", "create"),
				resource("kubernetes_namespace.shared", "create"),
			},
			OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
				output("token", false, false, "no-op"),
				output("namespace", false, false, "create"),
			},
		}
		assert.Empty(t, foundationApplyGuard(&proto.AcquiredJob_FoundationBuild{ExpectedPlan: reviewed}, fresh))
	})

	t.Run("ExpectedPlanEmpty", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, foundationApplyGuard(&proto.AcquiredJob_FoundationBuild{
			ExpectedPlan: &sdkproto.FoundationPlanSummary{},
		}, &sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{},
			OutputChanges:   []*sdkproto.FoundationPlanSummary_OutputChange{},
		}))
	})

	t.Run("ExpectedPlanDiffers", func(t *testing.T) {
		t.Parallel()
		fresh := &sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
				// Replacement order changed.
				resource("kubernetes_network_policy.egress", "create", "delete"),
				resource("kubernetes_config_map.extra", "create"),
			},
			OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
				output("namespace", true, false, "create"),
				output("token", false, true, "update"),
			},
		}
		problem := foundationApplyGuard(&proto.AcquiredJob_FoundationBuild{ExpectedPlan: reviewed}, fresh)
		require.NotEmpty(t, problem)
		assert.Equal(t, strings.Join([]string{
			"The plan differs from the reviewed Plan, so nothing was applied. Run and review a new Plan, then apply it.",
			"  output token: reviewed [no-op], now [update]",
			"  resource kubernetes_config_map.extra: now [create], not in the reviewed Plan",
			"  resource kubernetes_namespace.shared: reviewed [create], no longer planned",
			"  resource kubernetes_network_policy.egress: reviewed [delete, create], now [create, delete]",
		}, "\n"), problem)
	})

	t.Run("ExpectedPlanDiffersTruncated", func(t *testing.T) {
		t.Parallel()
		fresh := &sdkproto.FoundationPlanSummary{}
		for i := range maxListedPlanChanges + 3 {
			fresh.ResourceChanges = append(fresh.ResourceChanges, resource(fmt.Sprintf("null_resource.r%02d", i), "create"))
		}
		problem := foundationApplyGuard(&proto.AcquiredJob_FoundationBuild{
			ExpectedPlan: &sdkproto.FoundationPlanSummary{},
		}, fresh)
		lines := strings.Split(problem, "\n")
		// The heading, the listed changes, and the remainder.
		require.Len(t, lines, maxListedPlanChanges+2)
		assert.Equal(t, "  resource null_resource.r00: now [create], not in the reviewed Plan", lines[1])
		assert.Equal(t, "  and 3 more", lines[len(lines)-1])
	})

	t.Run("DenyDestructive", func(t *testing.T) {
		t.Parallel()
		fresh := &sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
				resource("kubernetes_namespace.shared", "update"),
				resource("kubernetes_network_policy.egress", "create", "delete"),
				resource("kubernetes_config_map.old", "delete"),
			},
		}
		problem := foundationApplyGuard(&proto.AcquiredJob_FoundationBuild{DenyDestructive: true}, fresh)
		assert.Equal(t, strings.Join([]string{
			"The plan deletes or replaces 2 resources, so nothing was applied. Re-run with a reviewed Plan or with allow_destructive.",
			"  resource kubernetes_config_map.old: [delete]",
			"  resource kubernetes_network_policy.egress: [create, delete]",
		}, "\n"), problem)
	})

	t.Run("DenyDestructiveWithoutDeletes", func(t *testing.T) {
		t.Parallel()
		fresh := &sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
				resource("kubernetes_namespace.shared", "update"),
				resource("kubernetes_config_map.new", "create"),
			},
			OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
				// Removing an output deletes no infrastructure.
				output("old", false, false, "delete"),
			},
		}
		assert.Empty(t, foundationApplyGuard(&proto.AcquiredJob_FoundationBuild{DenyDestructive: true}, fresh))
	})
}
