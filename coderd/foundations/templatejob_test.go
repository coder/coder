package foundations_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	ctyjson "github.com/zclconf/go-cty/cty/json"
	"google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

func TestReadTemplateJobOutputs(t *testing.T) {
	t.Parallel()

	// The outputs that the Applies of the cases store. Each stored value
	// is a text that no zero value holds.
	stored := []byte(`{
		"region": {"type": "string", "sensitive": false, "value": "stored-region"},
		"token": {"type": "string", "sensitive": true, "value": "stored-token"},
		"ports": {"type": ["list", "number"], "sensitive": false, "value": [22, 80]}
	}`)
	output := func(name, typ string, sensitive bool, value string) *sdkproto.FoundationOutput {
		return &sdkproto.FoundationOutput{Name: name, Type: []byte(typ), Sensitive: sensitive, Value: []byte(value)}
	}
	zeroOutputs := []*sdkproto.FoundationOutput{
		output("ports", `["list", "number"]`, false, `[]`),
		output("region", `"string"`, false, `""`),
		output("token", `"string"`, true, `""`),
	}

	testCases := []struct {
		name string
		// setup inserts the foundation's builds, and returns the number of
		// the build whose outputs the job gets.
		setup func(ctx context.Context, t *testing.T, foundation testFoundation) int32
		want  foundations.TemplateJobOutputs
	}{
		{
			name: "Applied",
			setup: func(_ context.Context, t *testing.T, foundation testFoundation) int32 {
				foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, succeededJob(minute(0), minute(1)))
				return foundation.build(t, database.FoundationBuildTable{Action: actionApply, Outputs: stored}, succeededJob(minute(2), minute(3))).BuildNumber
			},
			want: foundations.TemplateJobOutputs{
				Applied: true,
				Outputs: []*sdkproto.FoundationOutput{
					output("ports", `["list", "number"]`, false, `[22, 80]`),
					output("region", `"string"`, false, `"stored-region"`),
					output("token", `"string"`, true, `""`),
				},
			},
		},
		{
			name: "AppliedWithNoOutputs",
			setup: func(_ context.Context, t *testing.T, foundation testFoundation) int32 {
				foundation.build(t, database.FoundationBuildTable{Action: actionApply, Outputs: stored}, succeededJob(minute(0), minute(1)))
				return foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(2), minute(3))).BuildNumber
			},
			want: foundations.TemplateJobOutputs{Applied: true},
		},
		{
			// A Destroy withdrew the outputs of the Apply. A later Apply
			// that failed is not used.
			name: "Withdrawn",
			setup: func(_ context.Context, t *testing.T, foundation testFoundation) int32 {
				apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply, Outputs: stored}, succeededJob(minute(0), minute(1)))
				foundation.build(t, database.FoundationBuildTable{Action: actionDestroy}, succeededJob(minute(2), minute(3)))
				foundation.build(t, database.FoundationBuildTable{Action: actionApply, Outputs: stored}, failedJob(minute(4), minute(5), ""))
				return apply.BuildNumber
			},
			want: foundations.TemplateJobOutputs{Outputs: zeroOutputs},
		},
		{
			name: "WithdrawnWithNoOutputs",
			setup: func(_ context.Context, t *testing.T, foundation testFoundation) int32 {
				apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
				foundation.build(t, database.FoundationBuildTable{Action: actionDestroy}, succeededJob(minute(2), minute(3)))
				return apply.BuildNumber
			},
			want: foundations.TemplateJobOutputs{},
		},
		{
			name: "NeverApplied",
			setup: func(_ context.Context, t *testing.T, foundation testFoundation) int32 {
				foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, succeededJob(minute(0), minute(1)))
				foundation.build(t, database.FoundationBuildTable{Action: actionApply, Outputs: stored}, failedJob(minute(2), minute(3), ""))
				return 0
			},
			want: foundations.TemplateJobOutputs{},
		},
		{
			// A deleted foundation has no applied build.
			name: "Deleted",
			setup: func(ctx context.Context, t *testing.T, foundation testFoundation) int32 {
				apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply, Outputs: stored}, succeededJob(minute(0), minute(1)))
				require.NoError(t, foundation.f.seedDB.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
					ID:        foundation.ID,
					UpdatedAt: dbtime.Now(),
				}))
				return apply.BuildNumber
			},
			want: foundations.TemplateJobOutputs{Outputs: zeroOutputs},
		},
	}

	f := newFixture(t)
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			foundation := f.foundation(t, database.Foundation{})
			tc.want.BuildNumber = tc.setup(ctx, t, foundation)
			current, err := f.seedDB.GetFoundationByID(ctx, foundation.ID)
			require.NoError(t, err)

			// The subject may read the foundation and not apply it.
			got, err := foundations.ReadTemplateJobOutputs(f.as(ctx, policy.ActionRead), f.db, current)
			require.NoError(t, err)
			require.Equal(t, tc.want.BuildNumber, got.BuildNumber)
			require.Equal(t, tc.want.Applied, got.Applied)
			requireOutputs(t, tc.want.Outputs, got.Outputs)
		})
	}
}

// TestReadTemplateJobOutputsZeroValues covers the zero value of each type
// that an output may have.
func TestReadTemplateJobOutputsZeroValues(t *testing.T) {
	t.Parallel()

	// Each output's type, and its zero value. known is set for a type that
	// cty reads, whose zero value decodes as that type.
	types := []struct {
		name  string
		typ   string
		zero  string
		known bool
	}{
		{name: "string", typ: `"string"`, zero: `""`, known: true},
		{name: "number", typ: `"number"`, zero: `0`, known: true},
		{name: "bool", typ: `"bool"`, zero: `false`, known: true},
		{name: "list", typ: `["list", "string"]`, zero: `[]`, known: true},
		{name: "set", typ: `["set", "number"]`, zero: `[]`, known: true},
		{name: "map", typ: `["map", "bool"]`, zero: `{}`, known: true},
		{name: "list_of_objects", typ: `["list", ["object", {"a": "string"}]]`, zero: `[]`, known: true},
		{
			name:  "object",
			typ:   `["object", {"a": "string", "b": ["list", "number"], "c": ["object", {"d": "bool", "e": ["map", "string"]}]}]`,
			zero:  `{"a": "", "b": [], "c": {"d": false, "e": {}}}`,
			known: true,
		},
		{name: "object_with_optional", typ: `["object", {"a": "string", "b": "number"}, ["b"]]`, zero: `{"a": "", "b": 0}`, known: true},
		{name: "object_with_dynamic", typ: `["object", {"a": "dynamic", "b": "bool"}]`, zero: `{"a": null, "b": false}`, known: true},
		{name: "empty_object", typ: `["object", {}]`, zero: `{}`, known: true},
		{name: "tuple", typ: `["tuple", ["string", ["map", "string"], ["tuple", ["bool", "number"]]]]`, zero: `["", {}, [false, 0]]`, known: true},
		{name: "dynamic", typ: `"dynamic"`, zero: `null`, known: true},
		{name: "object_with_null_attributes", typ: `["object", null]`, zero: `null`, known: true},
		{name: "tuple_with_null_elements", typ: `["tuple", null]`, zero: `null`, known: true},
		{name: "unknown_name", typ: `"text"`, zero: `null`},
		{name: "unknown_form", typ: `["vector", "string"]`, zero: `null`},
	}

	stored := make(map[string]any, len(types))
	for _, typ := range types {
		stored[typ.name] = map[string]any{
			"type":      json.RawMessage(typ.typ),
			"sensitive": false,
			"value":     "stored-value",
		}
	}
	raw, err := json.Marshal(stored)
	require.NoError(t, err)

	// The Apply's outputs were withdrawn, and every output has its zero
	// value.
	f := newFixture(t)
	foundation := f.foundation(t, database.Foundation{})
	foundation.build(t, database.FoundationBuildTable{Action: actionApply, Outputs: raw}, succeededJob(minute(0), minute(1)))
	foundation.build(t, database.FoundationBuildTable{Action: actionDestroy}, succeededJob(minute(2), minute(3)))
	ctx := testutil.Context(t, testutil.WaitShort)

	got, err := foundations.ReadTemplateJobOutputs(f.as(ctx, policy.ActionRead), f.db, foundation.Foundation)
	require.NoError(t, err)
	values := make(map[string][]byte, len(got.Outputs))
	for _, output := range got.Outputs {
		values[output.GetName()] = output.GetValue()
	}
	require.Len(t, values, len(types))
	for _, typ := range types {
		value := values[typ.name]
		require.JSONEq(t, typ.zero, string(value), typ.name)
		if !typ.known {
			continue
		}
		// The provider decodes each output with these two calls.
		ctyType, err := ctyjson.UnmarshalType([]byte(typ.typ))
		require.NoError(t, err, typ.name)
		ctyValue, err := ctyjson.Unmarshal(value, ctyType)
		require.NoError(t, err, typ.name)
		require.True(t, ctyValue.Type().Equals(ctyType.WithoutOptionalAttributesDeep()), "%s: got the type %s", typ.name, ctyValue.Type().FriendlyName())
		require.Equal(t, typ.zero == "null", ctyValue.IsNull(), typ.name)
	}
}

func requireOutputs(t *testing.T, want, got []*sdkproto.FoundationOutput) {
	t.Helper()

	require.Len(t, got, len(want))
	for i := range want {
		require.True(t, proto.Equal(want[i], got[i]), "output %d: got %v", i, got[i])
	}
}
