package terraform

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/stretchr/testify/require"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
	"golang.org/x/xerrors"
	"google.golang.org/protobuf/encoding/protojson"
	protobuf "google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/preview"
)

// foundationEnvValues returns the values of the CODER_FOUNDATION_* variables in env.
func foundationEnvValues(t *testing.T, env []string) map[string]string {
	t.Helper()
	values := map[string]string{}
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		require.True(t, ok)
		if !strings.HasPrefix(name, "CODER_FOUNDATION_") {
			continue
		}
		_, duplicate := values[name]
		require.False(t, duplicate, "%s is set more than once", name)
		values[name] = value
	}
	return values
}

// decodeFoundationOutputsEnv decodes CODER_FOUNDATION_OUTPUTS the way the
// coder_foundation data source does: each value is decoded against its
// declared Terraform type with go-cty.
func decodeFoundationOutputsEnv(t *testing.T, raw string) (public, sensitive map[string]cty.Value) {
	t.Helper()
	var entries map[string]struct {
		Value     json.RawMessage `json:"value"`
		Type      json.RawMessage `json:"type"`
		Sensitive bool            `json:"sensitive"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &entries))
	public = map[string]cty.Value{}
	sensitive = map[string]cty.Value{}
	for name, entry := range entries {
		ty, err := ctyjson.UnmarshalType(entry.Type)
		require.NoError(t, err, "type of %q", name)
		value, err := ctyjson.Unmarshal(entry.Value, ty)
		require.NoError(t, err, "value of %q", name)
		if entry.Sensitive {
			sensitive[name] = value
		} else {
			public[name] = value
		}
	}
	return public, sensitive
}

// requireCtyValues requires got to hold exactly the values in want, with the
// same types.
func requireCtyValues(t *testing.T, want, got map[string]cty.Value) {
	t.Helper()
	require.Len(t, got, len(want))
	for name, wantValue := range want {
		gotValue, ok := got[name]
		require.True(t, ok, "missing %q", name)
		require.True(t, wantValue.RawEquals(gotValue), "%q: want %#v, got %#v", name, wantValue, gotValue)
	}
}

func TestFoundationEnv(t *testing.T) {
	t.Parallel()

	t.Run("NoFoundation", func(t *testing.T) {
		t.Parallel()

		for _, metadata := range []*proto.Metadata{nil, {}, {WorkspaceId: "workspace"}} {
			env, err := provisionEnv(&proto.Config{}, metadata, nil, nil, nil)
			require.NoError(t, err)
			require.Equal(t, map[string]string{
				foundationIDEnv:          "",
				foundationNameEnv:        "",
				foundationTemplateIDsEnv: "[]",
				foundationSnapshotIDEnv:  "",
				foundationOutputsEnv:     "{}",
			}, foundationEnvValues(t, env))
		}
	})

	t.Run("FoundationBuild", func(t *testing.T) {
		t.Parallel()

		env, err := provisionEnv(&proto.Config{}, &proto.Metadata{
			FoundationId:          "foundation-id",
			FoundationName:        "network",
			FoundationTemplateIds: []string{"template-a", "template-b"},
		}, nil, nil, nil)
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			foundationIDEnv:          "foundation-id",
			foundationNameEnv:        "network",
			foundationTemplateIDsEnv: `["template-a","template-b"]`,
			foundationSnapshotIDEnv:  "",
			foundationOutputsEnv:     "{}",
		}, foundationEnvValues(t, env))
	})

	t.Run("Outputs", func(t *testing.T) {
		t.Parallel()

		env, err := provisionEnv(&proto.Config{}, &proto.Metadata{
			WorkspaceId:           "workspace",
			FoundationId:          "foundation-id",
			FoundationName:        "network",
			FoundationTemplateIds: []string{"template-a"},
			FoundationSnapshotId:  "snapshot-id",
			FoundationOutputs: []*proto.FoundationOutput{
				{Name: "registry", Value: []byte(`"https://registry.example.com"`), Type: []byte(`"string"`)},
				{Name: "database_url", Value: []byte(`"postgres://user:pass@db"`), Type: []byte(`"string"`), Sensitive: true},
				{Name: "big", Value: []byte(`12345678901234567890123`), Type: []byte(`"number"`)},
				{Name: "cidrs", Value: []byte(`{"a":"10.0.0.0/8","b":"192.168.0.0/16"}`), Type: []byte(`["map","string"]`)},
				{
					Name:  "pools",
					Value: []byte(`[{"name":"gpu","sizes":[1,2]}]`),
					Type:  []byte(`["list",["object",{"name":"string","sizes":["set","number"]}]]`),
				},
				{Name: "empty", Type: []byte(`["list","string"]`)},
				{Name: "credentials", Value: []byte(`{"token":"t0ken"}`), Type: []byte(`["object",{"token":"string"}]`), Sensitive: true},
			},
		}, nil, nil, nil)
		require.NoError(t, err)

		values := foundationEnvValues(t, env)
		require.Equal(t, "foundation-id", values[foundationIDEnv])
		require.Equal(t, "network", values[foundationNameEnv])
		require.Equal(t, `["template-a"]`, values[foundationTemplateIDsEnv])
		require.Equal(t, "snapshot-id", values[foundationSnapshotIDEnv])

		public, sensitive := decodeFoundationOutputsEnv(t, values[foundationOutputsEnv])
		requireCtyValues(t, map[string]cty.Value{
			"registry": cty.StringVal("https://registry.example.com"),
			"big":      cty.MustParseNumberVal("12345678901234567890123"),
			"cidrs": cty.MapVal(map[string]cty.Value{
				"a": cty.StringVal("10.0.0.0/8"),
				"b": cty.StringVal("192.168.0.0/16"),
			}),
			"pools": cty.ListVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{
				"name":  cty.StringVal("gpu"),
				"sizes": cty.SetVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)}),
			})}),
			"empty": cty.NullVal(cty.List(cty.String)),
		}, public)
		requireCtyValues(t, map[string]cty.Value{
			"database_url": cty.StringVal("postgres://user:pass@db"),
			"credentials": cty.ObjectVal(map[string]cty.Value{
				"token": cty.StringVal("t0ken"),
			}),
		}, sensitive)
	})

	t.Run("SizeLimit", func(t *testing.T) {
		t.Parallel()

		const secret = "s3cret"
		metadataWithValueSize := func(size int) *proto.Metadata {
			value := `"` + secret + strings.Repeat("x", size-len(secret)-2) + `"`
			return &proto.Metadata{
				FoundationId:         "foundation-id",
				FoundationSnapshotId: "snapshot-id",
				FoundationOutputs: []*proto.FoundationOutput{
					{Name: "big", Value: []byte(value), Type: []byte(`"string"`), Sensitive: true},
				},
			}
		}
		// The env string is CODER_FOUNDATION_OUTPUTS={"big":{"value":<value>,"type":"string","sensitive":true}}.
		overhead := len(foundationOutputsEnv + `={"big":{"value":,"type":"string","sensitive":true}}`)

		// The largest env string Linux accepts is one byte below the limit,
		// leaving room for the NUL terminator.
		env, err := foundationEnv(metadataWithValueSize(maxEnvStringSize - 1 - overhead))
		require.NoError(t, err)
		require.Len(t, env[len(env)-1], maxEnvStringSize-1)

		_, err = foundationEnv(metadataWithValueSize(maxEnvStringSize - overhead))
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds the limit")
		require.NotContains(t, err.Error(), secret)

		// The plan fails with the same error rather than starting Terraform.
		_, err = provisionEnv(&proto.Config{}, metadataWithValueSize(maxEnvStringSize), nil, nil, nil)
		require.ErrorContains(t, err, "exceeds the limit")
		require.NotContains(t, err.Error(), secret)
	})

	t.Run("InvalidOutputs", func(t *testing.T) {
		t.Parallel()

		const secret = "s3cret"
		for _, tc := range []struct {
			name    string
			outputs []*proto.FoundationOutput
			want    string
		}{
			{
				name:    "NoName",
				outputs: []*proto.FoundationOutput{{Value: []byte(`"` + secret + `"`), Type: []byte(`"string"`)}},
				want:    "has no name",
			},
			{
				name: "Duplicate",
				outputs: []*proto.FoundationOutput{
					{Name: "a", Value: []byte(`"` + secret + `"`), Type: []byte(`"string"`)},
					{Name: "a", Value: []byte(`"` + secret + `"`), Type: []byte(`"string"`)},
				},
				want: "more than once",
			},
			{
				name:    "InvalidValue",
				outputs: []*proto.FoundationOutput{{Name: "a", Value: []byte(secret), Type: []byte(`"string"`)}},
				want:    "not JSON",
			},
			{
				name:    "NoType",
				outputs: []*proto.FoundationOutput{{Name: "a", Value: []byte(`"` + secret + `"`)}},
				want:    "no valid type",
			},
			{
				name:    "NullType",
				outputs: []*proto.FoundationOutput{{Name: "a", Value: []byte(`"` + secret + `"`), Type: []byte(`null`)}},
				want:    "no valid type",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := foundationEnv(&proto.Metadata{
					FoundationId:         "foundation-id",
					FoundationSnapshotId: "snapshot-id",
					FoundationOutputs:    tc.outputs,
				})
				require.ErrorContains(t, err, tc.want)
				require.NotContains(t, err.Error(), secret)
			})
		}
	})
}

func TestIsFoundationBuild(t *testing.T) {
	t.Parallel()

	outputs := []*proto.FoundationOutput{{Name: "a", Value: []byte(`"b"`), Type: []byte(`"string"`)}}
	for _, tc := range []struct {
		name     string
		metadata *proto.Metadata
		build    bool
		consumes bool
	}{
		{name: "Nil"},
		{name: "NoFoundation", metadata: &proto.Metadata{WorkspaceId: "workspace", TemplateId: "template"}},
		{
			name: "FoundationApply",
			metadata: &proto.Metadata{
				CoderUrl:              "https://coder.example.com",
				FoundationId:          "foundation",
				FoundationName:        "network",
				FoundationTemplateIds: []string{"template"},
			},
			build: true,
		},
		{
			name: "FoundationDestroy",
			metadata: &proto.Metadata{
				WorkspaceTransition: proto.WorkspaceTransition_DESTROY,
				FoundationId:        "foundation",
				FoundationName:      "network",
			},
			build: true,
		},
		{
			name: "WorkspaceBuild",
			metadata: &proto.Metadata{
				WorkspaceId:          "workspace",
				WorkspaceBuildId:     "build",
				WorkspaceName:        "dev",
				TemplateId:           "template",
				TemplateVersionId:    "version",
				FoundationId:         "foundation",
				FoundationName:       "network",
				FoundationSnapshotId: "snapshot",
				FoundationOutputs:    outputs,
			},
			consumes: true,
		},
		{
			name: "TemplateImport",
			metadata: &proto.Metadata{
				WorkspaceOwnerGroups: []string{"Everyone"},
				TemplateVersionId:    "version",
				FoundationId:         "foundation",
				FoundationName:       "network",
				FoundationSnapshotId: "snapshot",
			},
			consumes: true,
		},
		{
			name: "TemplateImportWithoutSnapshot",
			metadata: &proto.Metadata{
				WorkspaceOwnerGroups: []string{"Everyone"},
				TemplateVersionId:    "version",
				FoundationId:         "foundation",
				FoundationName:       "network",
			},
			consumes: true,
		},
		{
			name: "DryRun",
			metadata: &proto.Metadata{
				WorkspaceName:        "dryrun",
				WorkspaceOwnerGroups: []string{"Everyone"},
				FoundationId:         "foundation",
				FoundationName:       "network",
				FoundationSnapshotId: "snapshot",
				FoundationOutputs:    outputs,
			},
			consumes: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.build, isFoundationBuild(tc.metadata))
			require.Equal(t, tc.consumes, consumesFoundation(tc.metadata))
		})
	}
}

func TestFoundationPlanSummary(t *testing.T) {
	t.Parallel()

	require.True(t, protobuf.Equal(&proto.FoundationPlanSummary{}, foundationPlanSummary(nil, nil)))

	// A plan as `terraform show -json` reports it, with sensitive values in
	// clear text.
	const planJSON = `{
		"format_version": "1.2",
		"resource_changes": [
			{"address": "terraform_data.created", "mode": "managed", "type": "terraform_data", "name": "created",
			 "change": {"actions": ["create"], "before": null, "after": {"input": "s3cret-created"}, "after_unknown": {"id": true}}},
			{"address": "terraform_data.kept", "mode": "managed", "type": "terraform_data", "name": "kept",
			 "change": {"actions": ["no-op"], "before": {"input": "s3cret-kept"}, "after": {"input": "s3cret-kept"}}},
			{"address": "terraform_data.imported", "mode": "managed", "type": "terraform_data", "name": "imported",
			 "change": {"actions": ["no-op"], "before": {"input": "s3cret-imported"}, "after": {"input": "s3cret-imported"}, "importing": {"id": "imported-id"}}},
			{"address": "data.http.read", "mode": "data", "type": "http", "name": "read",
			 "change": {"actions": ["read"], "before": null, "after": {"url": "s3cret-url"}}},
			{"address": "terraform_data.removed", "mode": "managed", "type": "terraform_data", "name": "removed",
			 "change": {"actions": ["delete"], "before": {"input": "s3cret-removed"}, "after": null}},
			{"address": "terraform_data.replaced", "mode": "managed", "type": "terraform_data", "name": "replaced",
			 "change": {"actions": ["delete", "create"], "before": {"input": "s3cret-before"}, "after": {"input": "s3cret-after"}}},
			{"address": "terraform_data.replaced", "mode": "managed", "type": "terraform_data", "name": "replaced", "deposed": "abcd1234",
			 "change": {"actions": ["delete"], "before": {"input": "s3cret-deposed"}, "after": null}},
			{"address": "module.net.terraform_data.updated[\"a\"]", "mode": "managed", "type": "terraform_data", "name": "updated",
			 "change": {"actions": ["update"], "before": {"input": "s3cret-old"}, "after": {"input": "s3cret-new"}, "after_unknown": {"output": true}}}
		],
		"output_changes": {
			"unknown": {"actions": ["create"], "before": null, "after_unknown": true, "before_sensitive": false, "after_sensitive": false},
			"partially_unknown": {"actions": ["update"], "before": {"a": "s3cret-a"}, "after": {"a": "s3cret-a"}, "after_unknown": {"b": true}, "before_sensitive": false, "after_sensitive": false},
			"password": {"actions": ["no-op"], "before": "s3cret-password", "after": "s3cret-password", "after_unknown": false, "before_sensitive": true, "after_sensitive": true},
			"removed": {"actions": ["delete"], "before": "s3cret-removed-output", "after": null, "after_unknown": false, "before_sensitive": true, "after_sensitive": false},
			"nested": {"actions": ["update"], "before": {"a": "s3cret-nested"}, "after": {"a": "s3cret-nested-new"}, "after_unknown": false, "before_sensitive": {}, "after_sensitive": {"a": true}}
		}
	}`
	var plan tfjson.Plan
	require.NoError(t, json.Unmarshal([]byte(planJSON), &plan))

	summary := foundationPlanSummary(&plan, nil)
	want := &proto.FoundationPlanSummary{
		ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
			{Address: "terraform_data.created", Actions: []string{"create"}},
			{Address: "terraform_data.imported", Actions: []string{"no-op"}},
			{Address: "terraform_data.removed", Actions: []string{"delete"}},
			{Address: "terraform_data.replaced", Actions: []string{"delete", "create"}},
			{Address: "terraform_data.replaced (deposed object abcd1234)", Actions: []string{"delete"}},
			{Address: `module.net.terraform_data.updated["a"]`, Actions: []string{"update"}},
		},
		OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
			{Name: "nested", Actions: []string{"update"}, Sensitive: true},
			{Name: "partially_unknown", Actions: []string{"update"}, AfterUnknown: true},
			{Name: "password", Actions: []string{"no-op"}, Sensitive: true},
			{Name: "removed", Actions: []string{"delete"}, Sensitive: true},
			{Name: "unknown", Actions: []string{"create"}, AfterUnknown: true},
		},
	}
	require.True(t, protobuf.Equal(want, summary), "got %s", protojson.Format(summary))

	encoded, err := protojson.Marshal(summary)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "s3cret")
}

// breakingChangesState is a Terraform state file left by an Apply, before a
// plan that changes the outputs as breakingChangesPlan describes.
const breakingChangesState = `{
	"version": 4,
	"terraform_version": "1.16.2",
	"serial": 3,
	"lineage": "6f1c2d3e-4a5b-6c7d-8e9f-0a1b2c3d4e5f",
	"outputs": {
		"typed": {"value": "5", "type": "string"},
		"list_to_set": {"value": ["s3cret-l"], "type": ["list", "string"]},
		"unchanged": {"value": {"a": "s3cret-a", "b": 1}, "type": ["object", {"a": "string", "b": "number"}]},
		"flip_on": {"value": "s3cret-on", "type": "string"},
		"flip_off": {"value": "s3cret-off", "type": "string", "sensitive": true},
		"becomes_unknown": {"value": "s3cret-u", "type": "string"},
		"nulled": {"value": "s3cret-null", "type": "string"},
		"deleted": {"value": "s3cret-d", "type": "string", "sensitive": true}
	},
	"resources": [],
	"check_results": null
}`

// breakingChangesPlan is a plan as `terraform show -json` reports it. As in
// real plans, prior_state already holds the new known output values with
// their new types and configured sensitivity, and lists the new output, and
// planned_values and output_changes mark an output sensitive when the state
// or the configuration does.
const breakingChangesPlan = `{
	"format_version": "1.2",
	"prior_state": {
		"format_version": "1.0",
		"values": {
			"outputs": {
				"typed": {"sensitive": false, "value": 5, "type": "number"},
				"list_to_set": {"sensitive": false, "value": ["s3cret-l"], "type": ["set", "string"]},
				"unchanged": {"sensitive": false, "value": {"a": "s3cret-a", "b": 1}, "type": ["object", {"a": "string", "b": "number"}]},
				"flip_on": {"sensitive": true, "value": "s3cret-on", "type": "string"},
				"flip_off": {"sensitive": false, "value": "s3cret-off", "type": "string"},
				"becomes_unknown": {"sensitive": false, "value": "s3cret-u", "type": "string"},
				"new": {"sensitive": false, "value": "s3cret-n", "type": "string"}
			},
			"root_module": {}
		}
	},
	"planned_values": {
		"outputs": {
			"typed": {"sensitive": false, "type": "number", "value": 5},
			"list_to_set": {"sensitive": false, "type": ["set", "string"], "value": ["s3cret-l"]},
			"unchanged": {"sensitive": false, "type": ["object", {"b": "number", "a": "string"}], "value": {"a": "s3cret-a", "b": 1}},
			"flip_on": {"sensitive": true, "type": "string", "value": "s3cret-on"},
			"flip_off": {"sensitive": true, "type": "string", "value": "s3cret-off"},
			"becomes_unknown": {"sensitive": false},
			"nulled": {"sensitive": false, "type": "dynamic", "value": null},
			"new": {"sensitive": false, "type": "string", "value": "s3cret-n"}
		},
		"root_module": {}
	},
	"output_changes": {
		"typed": {"actions": ["update"], "before": "5", "after": 5, "after_unknown": false, "before_sensitive": false, "after_sensitive": false},
		"list_to_set": {"actions": ["update"], "before": ["s3cret-l"], "after": ["s3cret-l"], "after_unknown": false, "before_sensitive": false, "after_sensitive": false},
		"unchanged": {"actions": ["no-op"], "before": {"a": "s3cret-a", "b": 1}, "after": {"a": "s3cret-a", "b": 1}, "after_unknown": false, "before_sensitive": false, "after_sensitive": false},
		"flip_on": {"actions": ["update"], "before": "s3cret-on", "after": "s3cret-on", "after_unknown": false, "before_sensitive": true, "after_sensitive": true},
		"flip_off": {"actions": ["update"], "before": "s3cret-off", "after": "s3cret-off", "after_unknown": false, "before_sensitive": true, "after_sensitive": true},
		"becomes_unknown": {"actions": ["update"], "before": "s3cret-u", "after_unknown": true, "before_sensitive": false, "after_sensitive": false},
		"nulled": {"actions": ["update"], "before": "s3cret-null", "after": null, "after_unknown": false, "before_sensitive": false, "after_sensitive": false},
		"new": {"actions": ["create"], "before": null, "after": "s3cret-n", "after_unknown": false, "before_sensitive": false, "after_sensitive": false},
		"deleted": {"actions": ["delete"], "before": "s3cret-d", "after": null, "after_unknown": false, "before_sensitive": true, "after_sensitive": true}
	},
	"configuration": {
		"root_module": {
			"outputs": {
				"typed": {"expression": {"constant_value": 5}},
				"list_to_set": {"expression": {}},
				"unchanged": {"expression": {}},
				"flip_on": {"sensitive": true, "expression": {}},
				"flip_off": {"expression": {}},
				"becomes_unknown": {"expression": {"references": ["terraform_data.x.output", "terraform_data.x"]}},
				"nulled": {"expression": {"constant_value": null}},
				"new": {"expression": {}}
			}
		}
	}
}`

func TestFoundationPlanSummary_BreakingOutputChanges(t *testing.T) {
	t.Parallel()

	prior := mustPriorStateOutputs(t, breakingChangesState)

	t.Run("ChangedOutputs", func(t *testing.T) {
		t.Parallel()

		var plan tfjson.Plan
		require.NoError(t, json.Unmarshal([]byte(breakingChangesPlan), &plan))
		summary := foundationPlanSummary(&plan, prior)
		want := &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{},
			OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
				// An unknown value has no type yet.
				{Name: "becomes_unknown", Actions: []string{"update"}, AfterUnknown: true},
				// Deletion shows in the actions.
				{Name: "deleted", Actions: []string{"delete"}, Sensitive: true},
				{Name: "flip_off", Actions: []string{"update"}, Sensitive: true, SensitivityChanged: true},
				{Name: "flip_on", Actions: []string{"update"}, Sensitive: true, SensitivityChanged: true},
				// The values encode alike, but the types differ.
				{Name: "list_to_set", Actions: []string{"update"}, TypeChanged: true},
				{Name: "new", Actions: []string{"create"}},
				// Terraform drops a null output from the state, so consumers
				// lose it.
				{Name: "nulled", Actions: []string{"update"}, TypeChanged: true},
				{Name: "typed", Actions: []string{"update"}, TypeChanged: true},
				{Name: "unchanged", Actions: []string{"no-op"}},
			},
		}
		require.True(t, protobuf.Equal(want, summary), "got %s", protojson.Format(summary))

		encoded, err := protojson.Marshal(summary)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), "s3cret")
	})

	t.Run("FirstApply", func(t *testing.T) {
		t.Parallel()

		// Without a prior state, every output is new.
		var plan tfjson.Plan
		require.NoError(t, json.Unmarshal([]byte(breakingChangesPlan), &plan))
		for _, change := range foundationPlanSummary(&plan, mustPriorStateOutputs(t, "")).GetOutputChanges() {
			require.False(t, change.GetTypeChanged(), change.GetName())
			require.False(t, change.GetSensitivityChanged(), change.GetName())
		}
	})

	t.Run("NoConfiguration", func(t *testing.T) {
		t.Parallel()

		// Without the configuration, the planned sensitivity is all that is
		// known, and it stays true when the output stops being sensitive.
		var plan tfjson.Plan
		require.NoError(t, json.Unmarshal([]byte(breakingChangesPlan), &plan))
		plan.Config = nil
		changes := map[string]*proto.FoundationPlanSummary_OutputChange{}
		for _, change := range foundationPlanSummary(&plan, prior).GetOutputChanges() {
			changes[change.GetName()] = change
		}
		require.True(t, changes["flip_on"].GetSensitivityChanged())
		require.False(t, changes["flip_off"].GetSensitivityChanged())
	})
}

func TestPriorStateOutputs(t *testing.T) {
	t.Parallel()

	t.Run("Outputs", func(t *testing.T) {
		t.Parallel()

		outputs, err := priorStateOutputs([]byte(breakingChangesState))
		require.NoError(t, err)
		require.Len(t, outputs, 8)
		require.True(t, outputs["typed"].Type.Equals(cty.String))
		require.False(t, outputs["typed"].Sensitive)
		require.True(t, outputs["list_to_set"].Type.Equals(cty.List(cty.String)))
		require.True(t, outputs["unchanged"].Type.Equals(cty.Object(map[string]cty.Type{"a": cty.String, "b": cty.Number})))
		require.True(t, outputs["flip_off"].Sensitive)
	})

	t.Run("EmptyState", func(t *testing.T) {
		t.Parallel()

		for _, state := range []string{"", `{"version": 4, "lineage": "l", "resources": []}`} {
			outputs, err := priorStateOutputs([]byte(state))
			require.NoError(t, err)
			require.NotNil(t, outputs)
			require.Empty(t, outputs)
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		t.Parallel()

		_, err := priorStateOutputs([]byte(`{"outputs": {"password": {"value": "s3cret", "type": 1}}}`))
		require.ErrorContains(t, err, "decode the outputs of the Terraform state")
		require.NotContains(t, err.Error(), "s3cret")
	})
}

// sizePlan is the JSON of a plan with the given planned_values outputs and
// output_changes, which are JSON object members.
func sizePlan(plannedOutputs, outputChanges string) string {
	return `{
		"format_version": "1.2",
		"planned_values": {"outputs": {` + plannedOutputs + `}, "root_module": {}},
		"output_changes": {` + outputChanges + `}
	}`
}

func decodeSizePlan(t *testing.T, planJSON string) (*tfjson.Plan, plannedOutputsJSON) {
	t.Helper()
	var plan tfjson.Plan
	require.NoError(t, json.Unmarshal([]byte(planJSON), &plan))
	var planned plannedOutputsJSON
	require.NoError(t, json.Unmarshal([]byte(planJSON), &planned))
	return &plan, planned
}

func TestCheckFoundationOutputsSize(t *testing.T) {
	t.Parallel()

	const created = `"actions": ["create"], "before": null, "after_unknown": false, "before_sensitive": false, "after_sensitive": false`

	t.Run("Limit", func(t *testing.T) {
		t.Parallel()

		// The outputs encode as coderd encodes them, with values as
		// Terraform reports them. A float64 would shorten the number by a
		// byte. The null output is not recorded in the state.
		const big = `12345678901234567890123`
		encodedWithout := func(text string) string {
			return `{"big":{"value":` + big + `,"type":"number","sensitive":false},"text":{"value":"` + text + `","type":"string","sensitive":false}}`
		}
		textLen := provisionersdk.FoundationMaxOutputsSize - len(encodedWithout(""))
		planWith := func(text string) string {
			return sizePlan(
				`"big": {"sensitive": false, "type": "number", "value": `+big+`},
				 "text": {"sensitive": false, "type": "string", "value": "`+text+`"},
				 "nothing": {"sensitive": false, "type": "dynamic", "value": null}`,
				`"big": {`+created+`}, "text": {`+created+`}, "nothing": {`+created+`}`,
			)
		}

		text := strings.Repeat("a", textLen)
		require.Len(t, encodedWithout(text), provisionersdk.FoundationMaxOutputsSize)
		plan, planned := decodeSizePlan(t, planWith(text))
		require.NoError(t, checkFoundationOutputsSize(plan, planned))

		plan, planned = decodeSizePlan(t, planWith(text+"s"))
		err := checkFoundationOutputsSize(plan, planned)
		require.ErrorContains(t, err, fmt.Sprintf("take %d bytes encoded", provisionersdk.FoundationMaxOutputsSize+1))
		require.ErrorContains(t, err, "exceeds the limit of 65536 bytes (64 KiB)")
		require.ErrorContains(t, err, "without counting outputs whose values are not known until apply")
		require.NotContains(t, err.Error(), "aaaa")
	})

	t.Run("SensitiveOutputs", func(t *testing.T) {
		t.Parallel()

		secret := strings.Repeat("s", provisionersdk.FoundationMaxOutputsSize)
		plan, planned := decodeSizePlan(t, sizePlan(
			`"secret": {"sensitive": true, "type": "string", "value": "`+secret+`"}`,
			`"secret": {"actions": ["create"], "before": null, "after_unknown": false, "before_sensitive": true, "after_sensitive": true}`,
		))
		err := checkFoundationOutputsSize(plan, planned)
		require.ErrorContains(t, err, "exceeds the limit")
		require.NotContains(t, err.Error(), "sss")
	})

	t.Run("UnknownNotCounted", func(t *testing.T) {
		t.Parallel()

		// Terraform reports neither the value nor the type of an output that
		// is not wholly known, but output_changes keeps its known parts.
		known := strings.Repeat("k", provisionersdk.FoundationMaxOutputsSize)
		plan, planned := decodeSizePlan(t, sizePlan(
			`"small": {"sensitive": false, "type": "string", "value": "small"},
			 "pending": {"sensitive": false},
			 "partial": {"sensitive": false}`,
			`"small": {`+created+`},
			 "pending": {"actions": ["create"], "before": null, "after_unknown": true, "before_sensitive": false, "after_sensitive": false},
			 "partial": {"actions": ["create"], "before": null, "after": {"known": "`+known+`"}, "after_unknown": {"unknown": true}, "before_sensitive": false, "after_sensitive": false}`,
		))
		require.NoError(t, checkFoundationOutputsSize(plan, planned))
	})

	t.Run("NoOutputs", func(t *testing.T) {
		t.Parallel()

		plan, planned := decodeSizePlan(t, `{"format_version": "1.2"}`)
		require.NoError(t, checkFoundationOutputsSize(plan, planned))
	})
}

func TestFoundationPlanResult(t *testing.T) {
	t.Parallel()

	tooLarge := sizePlan(
		`"typed": {"sensitive": false, "type": "string", "value": "`+strings.Repeat("x", provisionersdk.FoundationMaxOutputsSize)+`"}`,
		`"typed": {"actions": ["update"], "before": "5", "after_unknown": false, "before_sensitive": false, "after_sensitive": false}`,
	)
	var plan tfjson.Plan
	require.NoError(t, json.Unmarshal([]byte(tooLarge), &plan))

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()

		_, err := foundationPlanResult(&plan, []byte(tooLarge), []byte(breakingChangesState), proto.WorkspaceTransition_START)
		require.ErrorContains(t, err, "exceeds the limit")

		var changed tfjson.Plan
		require.NoError(t, json.Unmarshal([]byte(breakingChangesPlan), &changed))
		summary, err := foundationPlanResult(&changed, []byte(breakingChangesPlan), []byte(breakingChangesState), proto.WorkspaceTransition_START)
		require.NoError(t, err)
		require.True(t, protobuf.Equal(foundationPlanSummary(&changed, mustPriorStateOutputs(t, breakingChangesState)), summary))

		_, err = foundationPlanResult(&changed, []byte(breakingChangesPlan), []byte(`{"outputs": "s3cret"}`), proto.WorkspaceTransition_START)
		require.ErrorContains(t, err, "decode the outputs of the Terraform state")
		require.NotContains(t, err.Error(), "s3cret")
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()

		// Destroy plans neither check the outputs nor compare them with the
		// state.
		_, err := foundationPlanResult(&plan, []byte(tooLarge), []byte(breakingChangesState), proto.WorkspaceTransition_DESTROY)
		require.NoError(t, err)

		var changed tfjson.Plan
		require.NoError(t, json.Unmarshal([]byte(breakingChangesPlan), &changed))
		summary, err := foundationPlanResult(&changed, []byte(breakingChangesPlan), []byte(breakingChangesState), proto.WorkspaceTransition_DESTROY)
		require.NoError(t, err)
		require.Len(t, summary.GetOutputChanges(), 9)
		for _, change := range summary.GetOutputChanges() {
			require.False(t, change.GetTypeChanged(), change.GetName())
			require.False(t, change.GetSensitivityChanged(), change.GetName())
		}
	})
}

func mustPriorStateOutputs(t *testing.T, state string) map[string]priorStateOutput {
	t.Helper()
	outputs, err := priorStateOutputs([]byte(state))
	require.NoError(t, err)
	return outputs
}

func TestFoundationOutputs(t *testing.T) {
	t.Parallel()

	t.Run("Outputs", func(t *testing.T) {
		t.Parallel()

		// Root outputs as `terraform show -json` reports them for a state.
		const stateJSON = `{
			"format_version": "1.0",
			"values": {
				"outputs": {
					"url": {"sensitive": false, "value": "https://example.com", "type": "string"},
					"password": {"sensitive": true, "value": "s3cret", "type": "string"},
					"big": {"sensitive": false, "value": 12345678901234567890123, "type": "number"},
					"nested": {"sensitive": false, "value": {"list": [1, 2], "map": {"a": "b"}}, "type": ["object", {"list": ["tuple", ["number", "number"]], "map": ["object", {"a": "string"}]}]}
				},
				"root_module": {}
			}
		}`
		var state stateOutputsJSON
		require.NoError(t, json.Unmarshal([]byte(stateJSON), &state))
		outputs, err := foundationOutputs(state)
		require.NoError(t, err)

		want := []*proto.FoundationOutput{
			{Name: "big", Value: []byte(`12345678901234567890123`), Type: []byte(`"number"`)},
			{
				Name:  "nested",
				Value: []byte(`{"list": [1, 2], "map": {"a": "b"}}`),
				Type:  []byte(`["object", {"list": ["tuple", ["number", "number"]], "map": ["object", {"a": "string"}]}]`),
			},
			{Name: "password", Value: []byte(`"s3cret"`), Type: []byte(`"string"`), Sensitive: true},
			{Name: "url", Value: []byte(`"https://example.com"`), Type: []byte(`"string"`)},
		}
		require.Len(t, outputs, len(want))
		for i := range want {
			require.True(t, protobuf.Equal(want[i], outputs[i]), "output %d: got %s", i, protojson.Format(outputs[i]))
		}
	})

	t.Run("EmptyState", func(t *testing.T) {
		t.Parallel()

		var state stateOutputsJSON
		require.NoError(t, json.Unmarshal([]byte(`{"format_version": "1.0"}`), &state))
		outputs, err := foundationOutputs(state)
		require.NoError(t, err)
		require.Empty(t, outputs)
	})

	t.Run("NoType", func(t *testing.T) {
		t.Parallel()

		var state stateOutputsJSON
		require.NoError(t, json.Unmarshal([]byte(`{"values": {"outputs": {"password": {"sensitive": true, "value": "s3cret"}}}}`), &state))
		_, err := foundationOutputs(state)
		require.ErrorContains(t, err, `output "password" has no type`)
		require.NotContains(t, err.Error(), "s3cret")
	})
}

// exitError runs a shell script and returns the error it exits with.
func exitError(t *testing.T, script string) error {
	t.Helper()
	err := exec.Command("sh", "-c", script).Run()
	require.Error(t, err)
	return err
}

func TestStateIsAuthoritative(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("exit statuses are produced with sh")
	}

	const validState = `{"version": 4, "terraform_version": "1.9.0", "serial": 3, "lineage": "6a4b7c1e-5f2d-4b7a-9c3e-2d1f0e9a8b7c", "outputs": {}, "resources": [], "check_results": null}`
	exit1 := exitError(t, "exit 1")
	_, startErr := exec.LookPath("terraform-does-not-exist")
	require.Error(t, startErr)

	for _, tc := range []struct {
		name  string
		exit  applyExit
		goos  string
		state string
		want  bool
	}{
		{name: "Success", exit: applyExit{}, state: validState, want: true},
		{name: "OrdinaryFailure", exit: applyExit{err: exit1}, state: validState, want: true},
		{name: "WrappedFailure", exit: applyExit{err: xerrors.Errorf("terraform apply: %w", exit1)}, state: validState, want: true},
		{name: "GracefulCancel", exit: applyExit{err: exit1, canceled: true}, state: validState, want: true},
		{name: "SuccessAfterGracefulCancel", exit: applyExit{canceled: true}, state: validState, want: true},
		{name: "Panic", exit: applyExit{err: exitError(t, "exit 2")}, state: validState},
		{name: "OtherExitStatus", exit: applyExit{err: exitError(t, "exit 3")}, state: validState},
		{name: "Signaled", exit: applyExit{err: exitError(t, "kill -TERM $$")}, state: validState},
		{name: "SIGKILL", exit: applyExit{err: exitError(t, "kill -KILL $$")}, state: validState},
		{name: "ExecError", exit: applyExit{err: startErr}, state: validState},
		{name: "CanceledBeforeStart", exit: applyExit{err: context.Canceled, canceled: true}, state: validState},
		{name: "Killed", exit: applyExit{err: exit1, canceled: true, killed: true}, state: validState},
		{name: "KilledAfterSuccess", exit: applyExit{canceled: true, killed: true}, state: validState},
		{name: "CanceledOnWindows", exit: applyExit{err: exit1, canceled: true}, goos: "windows", state: validState},
		{name: "FailureOnWindows", exit: applyExit{err: exit1}, goos: "windows", state: validState, want: true},
		{name: "NoState", exit: applyExit{}},
		{name: "InvalidState", exit: applyExit{err: exit1}, state: `{"version": 4, "lineage": "abc", "resou`},
		{name: "NotState", exit: applyExit{}, state: `{"format_version": "1.0"}`},
		{name: "MalformedResources", exit: applyExit{}, state: `{"version": 4, "lineage": "abc", "resources": {}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			goos := tc.goos
			if goos == "" {
				goos = "linux"
			}
			require.Equal(t, tc.want, stateIsAuthoritative(tc.exit, goos, []byte(tc.state)))
		})
	}
}

func TestFoundationPlanFailureMessage(t *testing.T) {
	t.Parallel()

	withSnapshot := foundationPlanFailureMessage(&proto.Metadata{
		FoundationId:         "foundation-id",
		FoundationName:       "network",
		FoundationSnapshotId: "snapshot-id",
		FoundationOutputs: []*proto.FoundationOutput{
			{Name: "password", Value: []byte(`"s3cret"`), Type: []byte(`"string"`), Sensitive: true},
		},
	})
	require.Contains(t, withSnapshot, `foundation "network"`)
	require.Contains(t, withSnapshot, "snapshot snapshot-id")
	require.Contains(t, withSnapshot, "apply the foundation")
	require.Contains(t, withSnapshot, "update the template")
	require.NotContains(t, withSnapshot, "s3cret")
	require.NotContains(t, withSnapshot, "\n")

	withoutSnapshot := foundationPlanFailureMessage(&proto.Metadata{
		FoundationId: "foundation-id",
	})
	require.Contains(t, withoutSnapshot, `foundation "foundation-id"`)
	require.Contains(t, withoutSnapshot, "no outputs")
	require.Contains(t, withoutSnapshot, "apply the foundation")
	require.Contains(t, withoutSnapshot, "update the template")
}

func TestSuppliesSensitiveFoundationOutputs(t *testing.T) {
	t.Parallel()

	public := &proto.FoundationOutput{Name: "region", Value: []byte(`"us-east-1"`), Type: []byte(`"string"`)}
	sensitive := &proto.FoundationOutput{Name: "token", Value: []byte(`"s3cret"`), Type: []byte(`"string"`), Sensitive: true}
	importMetadata := func(outputs ...*proto.FoundationOutput) *proto.Metadata {
		return &proto.Metadata{
			TemplateVersionId:    "version",
			FoundationId:         "foundation",
			FoundationSnapshotId: "snapshot",
			FoundationOutputs:    outputs,
		}
	}
	require.True(t, suppliesSensitiveFoundationOutputs(importMetadata(public, sensitive)))
	require.False(t, suppliesSensitiveFoundationOutputs(importMetadata(public)))
	require.False(t, suppliesSensitiveFoundationOutputs(importMetadata()))
	require.False(t, suppliesSensitiveFoundationOutputs(&proto.Metadata{FoundationId: "foundation"}))
	require.False(t, suppliesSensitiveFoundationOutputs(nil))
}

// stateResource returns the resource with the given address in a module.
func stateResource(t *testing.T, module *tfjson.StateModule, address string) *tfjson.StateResource {
	t.Helper()
	require.NotNil(t, module)
	for _, resource := range module.Resources {
		if resource.Address == address {
			return resource
		}
	}
	require.FailNow(t, "resource not found", address)
	return nil
}

func TestRedactSensitivePlanValues(t *testing.T) {
	t.Parallel()

	t.Run("TemplateImport", func(t *testing.T) {
		t.Parallel()

		// testdata/foundation-consumer holds a template that reads a
		// foundation's outputs and the plan Terraform produced for it with a
		// coder provider that has the coder_foundation data source. The plan
		// carries the sensitive outputs, and values derived from them, in
		// clear text.
		dir := filepath.Join("testdata", "foundation-consumer")
		raw, err := os.ReadFile(filepath.Join(dir, "plan.json"))
		require.NoError(t, err)
		require.Contains(t, string(raw), "s3cret-password")
		require.Contains(t, string(raw), "s3cret-token")

		redacted, err := redactSensitivePlanValues(raw)
		require.NoError(t, err)
		require.NotContains(t, string(redacted), "s3cret")

		var plan tfjson.Plan
		require.NoError(t, json.Unmarshal(redacted, &plan))

		// Every coder_foundation instance keeps its public outputs and loses
		// its sensitive ones.
		root := plan.PriorState.Values.RootModule
		require.Len(t, root.ChildModules, 1)
		for _, foundation := range []*tfjson.StateResource{
			stateResource(t, root, "data.coder_foundation.current"),
			stateResource(t, root.ChildModules[0], "module.network.data.coder_foundation.current"),
		} {
			require.Equal(t, map[string]any{"region": "us-east-1"}, foundation.AttributeValues["outputs"])
			require.Equal(t, map[string]any{}, foundation.AttributeValues["sensitive_outputs"])
			require.Equal(t, "network", foundation.AttributeValues["name"])
		}

		// Values derived from sensitive outputs are null wherever they
		// appear, and public values next to them stay.
		http := stateResource(t, root, "data.http.discovery")
		require.Equal(t, map[string]any{"Authorization": nil}, http.AttributeValues["request_headers"])
		require.NotEmpty(t, http.AttributeValues["response_body"])

		agentEnv := map[string]any{"REGION": "us-east-1", "DATABASE_URL": nil}
		require.Equal(t, agentEnv, stateResource(t, plan.PlannedValues.RootModule, "terraform_data.agent_env").AttributeValues["input"])
		require.Len(t, plan.ResourceChanges, 1)
		require.Equal(t, agentEnv, plan.ResourceChanges[0].Change.After.(map[string]any)["input"])

		for _, outputs := range []map[string]*tfjson.StateOutput{plan.PriorState.Values.Outputs, plan.PlannedValues.Outputs} {
			require.Nil(t, outputs["database_url"].Value)
			require.True(t, outputs["database_url"].Sensitive)
			require.Equal(t, "us-east-1", outputs["region"].Value)
		}
		require.Nil(t, plan.OutputChanges["database_url"].After)
		require.Equal(t, "us-east-1", plan.OutputChanges["region"].After)

		// Dynamic parameters render from the redacted plan as they do from
		// the original one.
		ctx := testutil.Context(t, testutil.WaitMedium)
		parameters := func(planJSON []byte) map[string]string {
			output, diags := preview.Preview(ctx, preview.Input{PlanJSON: planJSON}, os.DirFS(dir))
			require.False(t, diags.HasErrors(), diags.Error())
			defaults := map[string]string{}
			for _, parameter := range output.Parameters {
				defaults[parameter.Name] = parameter.DefaultValue.AsString()
			}
			return defaults
		}
		got := parameters(redacted)
		require.Equal(t, parameters(raw), got)
		require.Equal(t, "/v1/modules/", got["modules_path"])
	})

	t.Run("OtherSections", func(t *testing.T) {
		t.Parallel()

		// Parts of a plan the template import fixture does not exercise: a
		// coder_foundation read deferred to apply, drift, deferred changes,
		// action invocations and masks of lists.
		const planJSON = `{
			"format_version": "1.2",
			"resource_changes": [
				{"address": "data.coder_foundation.current", "mode": "data", "type": "coder_foundation", "name": "current",
				 "change": {"actions": ["read"], "before": null, "after": {"id": "f"}, "after_unknown": {"outputs": true, "sensitive_outputs": true}, "before_sensitive": false, "after_sensitive": {"sensitive_outputs": true}}},
				{"address": "terraform_data.list", "mode": "managed", "type": "terraform_data", "name": "list",
				 "change": {"actions": ["update"], "before": {"input": ["public", "s3cret-old"]}, "after": {"input": ["public", "s3cret-new"]}, "before_sensitive": {"input": [false, true]}, "after_sensitive": {"input": [false, true]}}}
			],
			"resource_drift": [
				{"address": "terraform_data.drifted", "mode": "managed", "type": "terraform_data", "name": "drifted",
				 "change": {"actions": ["update"], "before": {"input": "s3cret-drift"}, "after": {"input": "s3cret-drift"}, "before_sensitive": {"input": true}, "after_sensitive": {"input": true}}}
			],
			"deferred_changes": [
				{"reason": "provider_config_unknown", "resource_change": {"address": "terraform_data.deferred", "mode": "managed", "type": "terraform_data", "name": "deferred",
				 "change": {"actions": ["create"], "before": null, "after": {"input": "s3cret-deferred", "store": "public"}, "after_sensitive": {"input": true}}}}
			],
			"action_invocations": [
				{"address": "action.local_command.notify", "type": "local_command", "name": "notify", "config_values": {"command": "notify", "env": {"TOKEN": "s3cret-action"}}, "config_sensitive": {"env": {"TOKEN": true}}}
			]
		}`
		redacted, err := redactSensitivePlanValues([]byte(planJSON))
		require.NoError(t, err)
		require.NotContains(t, string(redacted), "s3cret")

		var plan map[string]any
		require.NoError(t, json.Unmarshal(redacted, &plan))
		changes := plan["resource_changes"].([]any)
		deferredRead := changes[0].(map[string]any)["change"].(map[string]any)
		require.Equal(t, map[string]any{"id": "f"}, deferredRead["after"], "unknown sensitive_outputs stay absent")
		list := changes[1].(map[string]any)["change"].(map[string]any)
		require.Equal(t, map[string]any{"input": []any{"public", nil}}, list["after"])
		require.Equal(t, map[string]any{"input": []any{"public", nil}}, list["before"])
		deferred := plan["deferred_changes"].([]any)[0].(map[string]any)["resource_change"].(map[string]any)["change"].(map[string]any)
		require.Equal(t, map[string]any{"input": nil, "store": "public"}, deferred["after"])
		action := plan["action_invocations"].([]any)[0].(map[string]any)
		require.Equal(t, map[string]any{"command": "notify", "env": map[string]any{"TOKEN": nil}}, action["config_values"])
	})

	t.Run("InvalidJSON", func(t *testing.T) {
		t.Parallel()

		_, err := redactSensitivePlanValues([]byte(`{"prior_state": "s3cret`))
		require.Error(t, err)
		require.NotContains(t, err.Error(), "s3cret")
	})
}
