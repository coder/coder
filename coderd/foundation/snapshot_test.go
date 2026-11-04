package foundation_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/codersdk"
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
