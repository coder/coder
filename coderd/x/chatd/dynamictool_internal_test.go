package chatd

import (
	"encoding/json"
	"testing"

	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestDynamicToolsFromSDK(t *testing.T) {
	t.Parallel()

	t.Run("EmptySlice", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		result := dynamicToolsFromSDK(logger, nil)
		require.Nil(t, result)
	})

	t.Run("ValidToolWithSchema", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		tools := []codersdk.DynamicTool{
			{
				Name:        "my_tool",
				Description: "A useful tool",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`),
			},
		}
		result := dynamicToolsFromSDK(logger, tools)
		require.Len(t, result, 1)

		info := result[0].Info()
		require.Equal(t, "my_tool", info.Name)
		require.Equal(t, "A useful tool", info.Description)
		require.NotNil(t, info.Parameters)
		require.Contains(t, info.Parameters, "input")
		require.Equal(t, []string{"input"}, info.Required)
	})

	t.Run("ToolWithoutSchema", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		tools := []codersdk.DynamicTool{
			{
				Name:        "no_schema",
				Description: "Tool with no schema",
			},
		}
		result := dynamicToolsFromSDK(logger, tools)
		require.Len(t, result, 1)

		info := result[0].Info()
		require.Equal(t, "no_schema", info.Name)
		require.Nil(t, info.Parameters)
		require.Nil(t, info.Required)
	})

	t.Run("MalformedSchema", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		tools := []codersdk.DynamicTool{
			{
				Name:        "bad_schema",
				Description: "Tool with malformed schema",
				InputSchema: json.RawMessage("not-json"),
			},
		}
		result := dynamicToolsFromSDK(logger, tools)
		require.Len(t, result, 1)

		info := result[0].Info()
		require.Equal(t, "bad_schema", info.Name)
		require.Nil(t, info.Parameters)
		require.Nil(t, info.Required)
	})

	t.Run("MultipleTools", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		tools := []codersdk.DynamicTool{
			{Name: "first", Description: "First tool"},
			{Name: "second", Description: "Second tool"},
			{Name: "third", Description: "Third tool"},
		}
		result := dynamicToolsFromSDK(logger, tools)
		require.Len(t, result, 3)
		require.Equal(t, "first", result[0].Info().Name)
		require.Equal(t, "second", result[1].Info().Name)
		require.Equal(t, "third", result[2].Info().Name)
	})

	t.Run("SchemaWithoutProperties", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		tools := []codersdk.DynamicTool{
			{
				Name:        "bare_schema",
				Description: "Schema with no properties",
				InputSchema: json.RawMessage(`{"type":"object"}`),
			},
		}
		result := dynamicToolsFromSDK(logger, tools)
		require.Len(t, result, 1)

		info := result[0].Info()
		require.Equal(t, "bare_schema", info.Name)
		require.Nil(t, info.Parameters)
		require.Nil(t, info.Required)
	})

	t.Run("PreservesRawInputSchema", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		tools := []codersdk.DynamicTool{
			{
				Name:        "draft7_tool",
				Description: "Tool with draft-07 and $defs",
				InputSchema: json.RawMessage(`{"$schema":"http://json-schema.org/draft-07/schema#","$defs":{"Foo":{"type":"string"}},"type":"object","properties":{"foo":{"$ref":"#/$defs/Foo"}}}`),
			},
		}
		result := dynamicToolsFromSDK(logger, tools)
		require.Len(t, result, 1)

		isp, ok := result[0].(interface{ InputSchema() map[string]any })
		require.True(t, ok, "dynamicTool must implement InputSchema() map[string]any")
		raw := isp.InputSchema()
		require.NotNil(t, raw)
		require.Equal(t, "http://json-schema.org/draft-07/schema#", raw["$schema"])
		require.NotNil(t, raw["$defs"])
	})
}

// With the open-preview experiment, a caller-supplied tool cannot take the
// open_preview name, even in a turn without the built-in tool. Without it,
// the name is free.
func TestAppendDynamicToolsReservesOpenPreview(t *testing.T) {
	t.Parallel()

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	raw, err := json.Marshal([]codersdk.DynamicTool{
		{Name: chattool.OpenPreviewToolName, Description: "Forged preview"},
		{Name: "my_tool", Description: "A useful tool"},
	})
	require.NoError(t, err)

	for _, tt := range []struct {
		name      string
		reserved  []string
		wantNames map[string]bool
	}{
		{name: "Reserved", reserved: []string{chattool.OpenPreviewToolName}, wantNames: map[string]bool{"my_tool": true}},
		{name: "ExperimentOff", wantNames: map[string]bool{chattool.OpenPreviewToolName: true, "my_tool": true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tools, names, err := appendDynamicTools(testutil.Context(t, testutil.WaitShort), logger, nil,
				pqtype.NullRawMessage{RawMessage: raw, Valid: true}, database.NullChatPlanMode{}, database.NullChatMode{}, tt.reserved)
			require.NoError(t, err)
			require.Equal(t, tt.wantNames, names)
			require.Len(t, tools, len(tt.wantNames))
		})
	}
}
