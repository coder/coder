package foundation_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	protobuf "google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/codersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

func TestPublicOutputs(t *testing.T) {
	t.Parallel()

	t.Run("OmitsSensitiveValues", func(t *testing.T) {
		t.Parallel()

		metadata := json.RawMessage(`{
			"namespace": {"type": "string", "sensitive": false},
			"database_url": {"type": "string", "sensitive": true},
			"cidrs": {"type": ["list", "string"], "sensitive": false}
		}`)
		// A sensitive value in public_values must never be returned.
		values := json.RawMessage(`{
			"namespace": "shared",
			"database_url": "postgres://secret",
			"cidrs": ["10.0.0.0/8"]
		}`)

		outputs, err := foundation.PublicOutputs(values, metadata)
		require.NoError(t, err)
		require.Equal(t, []codersdk.FoundationOutput{
			{Name: "cidrs", Type: json.RawMessage(`["list", "string"]`), Value: json.RawMessage(`["10.0.0.0/8"]`)},
			{Name: "database_url", Type: json.RawMessage(`"string"`), Sensitive: true},
			{Name: "namespace", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"shared"`)},
		}, outputs)
	})

	t.Run("Empty", func(t *testing.T) {
		t.Parallel()

		outputs, err := foundation.PublicOutputs(json.RawMessage(`{}`), json.RawMessage(`{}`))
		require.NoError(t, err)
		require.Empty(t, outputs)
		require.NotNil(t, outputs)
	})

	t.Run("InvalidMetadata", func(t *testing.T) {
		t.Parallel()

		_, err := foundation.PublicOutputs(json.RawMessage(`{}`), json.RawMessage(`[]`))
		require.Error(t, err)
	})
}

func TestEncodeSnapshot(t *testing.T) {
	t.Parallel()

	t.Run("SplitsSensitiveValues", func(t *testing.T) {
		t.Parallel()

		snapshot, err := foundation.EncodeSnapshot([]*sdkproto.FoundationOutput{
			{Name: "namespace", Value: []byte(`"shared"`), Type: []byte(`"string"`)},
			{Name: "database_url", Value: []byte(`"postgres://secret"`), Type: []byte(`"string"`), Sensitive: true},
			{Name: "cidrs", Value: []byte(`[ "10.0.0.0/8" ]`), Type: []byte(`["list", "string"]`)},
			{Name: "unset", Type: []byte(`"string"`)},
		})
		require.NoError(t, err)
		require.JSONEq(t, `{"namespace": "shared", "cidrs": ["10.0.0.0/8"], "unset": null}`, string(snapshot.PublicValues))
		require.NotContains(t, string(snapshot.PublicValues), "secret")
		require.JSONEq(t, `{"database_url": "postgres://secret"}`, string(snapshot.SensitiveValues))
		require.JSONEq(t, `{
			"namespace": {"type": "string", "sensitive": false},
			"database_url": {"type": "string", "sensitive": true},
			"cidrs": {"type": ["list", "string"], "sensitive": false},
			"unset": {"type": "string", "sensitive": false}
		}`, string(snapshot.OutputMetadata))

		// The snapshot reads back through PublicOutputs without the
		// sensitive value.
		outputs, err := foundation.PublicOutputs(snapshot.PublicValues, snapshot.OutputMetadata)
		require.NoError(t, err)
		require.Len(t, outputs, 4)
		for _, output := range outputs {
			if output.Name == "database_url" {
				require.True(t, output.Sensitive)
				require.Nil(t, output.Value)
			}
		}
	})

	t.Run("Empty", func(t *testing.T) {
		t.Parallel()

		snapshot, err := foundation.EncodeSnapshot(nil)
		require.NoError(t, err)
		require.JSONEq(t, `{}`, string(snapshot.PublicValues))
		require.JSONEq(t, `{}`, string(snapshot.SensitiveValues))
		require.JSONEq(t, `{}`, string(snapshot.OutputMetadata))
	})

	t.Run("Invalid", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name    string
			outputs []*sdkproto.FoundationOutput
			reason  string
		}{
			{
				name:    "NoName",
				outputs: []*sdkproto.FoundationOutput{{Value: []byte(`1`), Type: []byte(`"number"`)}},
				reason:  "no name",
			},
			{
				name: "Duplicate",
				outputs: []*sdkproto.FoundationOutput{
					{Name: "a", Value: []byte(`1`), Type: []byte(`"number"`)},
					{Name: "a", Value: []byte(`2`), Type: []byte(`"number"`)},
				},
				reason: `output "a" is reported more than once`,
			},
			{
				name:    "ValueNotJSON",
				outputs: []*sdkproto.FoundationOutput{{Name: "a", Value: []byte(`{`), Type: []byte(`"string"`)}},
				reason:  `output "a" has a value that is not JSON`,
			},
			{
				name:    "NoType",
				outputs: []*sdkproto.FoundationOutput{{Name: "a", Value: []byte(`1`)}},
				reason:  `output "a" has no valid type`,
			},
			{
				name:    "NullType",
				outputs: []*sdkproto.FoundationOutput{{Name: "a", Value: []byte(`1`), Type: []byte(`null`)}},
				reason:  `output "a" has no valid type`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := foundation.EncodeSnapshot(tc.outputs)
				require.True(t, foundation.IsOutputsError(err), "got %v", err)
				require.ErrorContains(t, err, tc.reason)
			})
		}
	})

	t.Run("SizeLimit", func(t *testing.T) {
		t.Parallel()

		// Each output encodes as {"<name>":{"value":"<value>","type":"string","sensitive":false}}
		// inside the outer object.
		output := func(size int) *sdkproto.FoundationOutput {
			value, err := json.Marshal(strings.Repeat("a", size))
			require.NoError(t, err)
			return &sdkproto.FoundationOutput{Name: "a", Value: value, Type: []byte(`"string"`)}
		}
		overhead := len(`{"a":{"value":"","type":"string","sensitive":false}}`)

		_, err := foundation.EncodeSnapshot([]*sdkproto.FoundationOutput{output(foundation.MaxOutputsSize - overhead)})
		require.NoError(t, err)

		_, err = foundation.EncodeSnapshot([]*sdkproto.FoundationOutput{output(foundation.MaxOutputsSize - overhead + 1)})
		require.True(t, foundation.IsOutputsError(err), "got %v", err)
		require.ErrorContains(t, err, "exceeds the limit")

		// Sensitive values count toward the limit too.
		sensitive := output(foundation.MaxOutputsSize)
		sensitive.Sensitive = true
		_, err = foundation.EncodeSnapshot([]*sdkproto.FoundationOutput{sensitive})
		require.True(t, foundation.IsOutputsError(err), "got %v", err)
	})
}

func TestDecodeSnapshot(t *testing.T) {
	t.Parallel()

	t.Run("RoundTrip", func(t *testing.T) {
		t.Parallel()

		outputs := []*sdkproto.FoundationOutput{
			{Name: "namespace", Value: []byte(`"shared"`), Type: []byte(`"string"`)},
			{Name: "database_url", Value: []byte(`"postgres://secret"`), Type: []byte(`"string"`), Sensitive: true},
			{Name: "cidrs", Value: []byte(`["10.0.0.0/8"]`), Type: []byte(`["list","string"]`)},
			{Name: "empty", Type: []byte(`"string"`)},
		}
		snapshot, err := foundation.EncodeSnapshot(outputs)
		require.NoError(t, err)

		decoded, err := foundation.DecodeSnapshot(snapshot)
		require.NoError(t, err)
		want := []*sdkproto.FoundationOutput{
			{Name: "cidrs", Value: []byte(`["10.0.0.0/8"]`), Type: []byte(`["list","string"]`)},
			{Name: "database_url", Value: []byte(`"postgres://secret"`), Type: []byte(`"string"`), Sensitive: true},
			{Name: "empty", Value: []byte(`null`), Type: []byte(`"string"`)},
			{Name: "namespace", Value: []byte(`"shared"`), Type: []byte(`"string"`)},
		}
		require.Len(t, decoded, len(want))
		for i := range want {
			require.True(t, protobuf.Equal(want[i], decoded[i]), "output %d: want %v, got %v", i, want[i], decoded[i])
		}
	})

	t.Run("MissingValueIsNull", func(t *testing.T) {
		t.Parallel()

		decoded, err := foundation.DecodeSnapshot(foundation.Snapshot{
			PublicValues:    json.RawMessage(`{}`),
			SensitiveValues: []byte(`{}`),
			OutputMetadata:  json.RawMessage(`{"token": {"type": "string", "sensitive": true}}`),
		})
		require.NoError(t, err)
		require.Len(t, decoded, 1)
		require.Equal(t, "token", decoded[0].GetName())
		require.JSONEq(t, `null`, string(decoded[0].GetValue()))
		require.True(t, decoded[0].GetSensitive())
	})

	t.Run("InvalidValuesHideContent", func(t *testing.T) {
		t.Parallel()

		_, err := foundation.DecodeSnapshot(foundation.Snapshot{
			PublicValues:    json.RawMessage(`{}`),
			SensitiveValues: []byte(`hunter2`),
			OutputMetadata:  json.RawMessage(`{}`),
		})
		require.Error(t, err)
		require.NotContains(t, err.Error(), "hunter2")
	})
}
