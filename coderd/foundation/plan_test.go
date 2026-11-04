package foundation_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	protobuf "google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/codersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

func TestPlanSummary(t *testing.T) {
	t.Parallel()

	t.Run("RoundTrip", func(t *testing.T) {
		t.Parallel()

		summary := &sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
				{Address: "kubernetes_namespace.shared", Actions: []string{"create"}},
				{Address: "kubernetes_network_policy.egress", Actions: []string{"delete", "create"}},
			},
			OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
				{Name: "namespace", Actions: []string{"create"}},
				{Name: "token", Actions: []string{"update"}, AfterUnknown: true, Sensitive: true},
				{Name: "port", Actions: []string{"update"}, TypeChanged: true, SensitivityChanged: true},
			},
		}
		converted := foundation.PlanSummaryFromProto(summary)
		require.Equal(t, codersdk.FoundationPlanSummary{
			ResourceChanges: []codersdk.FoundationResourceChange{
				{Address: "kubernetes_namespace.shared", Actions: []string{"create"}},
				{Address: "kubernetes_network_policy.egress", Actions: []string{"delete", "create"}},
			},
			OutputChanges: []codersdk.FoundationOutputChange{
				{Name: "namespace", Actions: []string{"create"}},
				{Name: "token", Actions: []string{"update"}, AfterUnknown: true, Sensitive: true},
				{Name: "port", Actions: []string{"update"}, TypeChanged: true, SensitivityChanged: true},
			},
		}, converted)
		require.True(t, protobuf.Equal(summary, foundation.PlanSummaryToProto(converted)))
	})

	t.Run("Empty", func(t *testing.T) {
		t.Parallel()

		// Lists are empty rather than nil so they encode as JSON arrays.
		converted := foundation.PlanSummaryFromProto(nil)
		require.NotNil(t, converted.ResourceChanges)
		require.NotNil(t, converted.OutputChanges)
		require.Empty(t, converted.ResourceChanges)
		require.Empty(t, converted.OutputChanges)

		converted = foundation.PlanSummaryFromProto(&sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{{Address: "null_resource.a"}},
		})
		require.NotNil(t, converted.ResourceChanges[0].Actions)
	})
}
