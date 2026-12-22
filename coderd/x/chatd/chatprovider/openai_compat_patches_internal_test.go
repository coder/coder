//nolint:testpackage // These tests cover unexported request-patch guards.
package chatprovider

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPatchOpenAICompatChatCompletionsBody_Guards(t *testing.T) {
	t.Parallel()

	t.Run("leaves multi tool specific choice unchanged", func(t *testing.T) {
		t.Parallel()

		payload := map[string]any{
			"tools": []any{
				functionTool("first_tool"),
				functionTool("second_tool"),
			},
			"tool_choice": map[string]any{
				"type": "function",
				"function": map[string]any{
					"name": "first_tool",
				},
			},
		}

		patched := patchChatCompletionsBody(mustJSON(t, payload))
		body := decodeJSONMap(t, patched)
		toolChoice, ok := body["tool_choice"].(map[string]any)
		require.True(t, ok)
		function, ok := toolChoice["function"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "first_tool", function["name"])
	})

	t.Run("leaves string tool choice unchanged", func(t *testing.T) {
		t.Parallel()

		payload := map[string]any{
			"tools":       []any{functionTool("first_tool")},
			"tool_choice": "auto",
		}

		patched := patchChatCompletionsBody(mustJSON(t, payload))
		body := decodeJSONMap(t, patched)
		require.Equal(t, "auto", body["tool_choice"])
	})
}

func functionTool(name string) map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name": name,
		},
	}
}

func mustJSON(t *testing.T, payload map[string]any) []byte {
	t.Helper()

	body, err := json.Marshal(payload)
	require.NoError(t, err)
	return body
}

func decodeJSONMap(t *testing.T, body []byte) map[string]any {
	t.Helper()

	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	return payload
}
