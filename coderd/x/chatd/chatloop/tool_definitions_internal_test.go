package chatloop

import (
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"
)

// staticParametersTool returns a fixed ToolInfo, letting a test control
// Parameters directly. fantasy.NewAgentTool always generates a non-nil
// Parameters map, so it cannot reproduce the nil Parameters that MCP tool
// wrappers report for a schema with an empty "properties" object.
type staticParametersTool struct {
	fantasy.AgentTool
	info            fantasy.ToolInfo
	providerOptions fantasy.ProviderOptions
}

func (t staticParametersTool) Info() fantasy.ToolInfo { return t.info }

func (t staticParametersTool) ProviderOptions() fantasy.ProviderOptions { return t.providerOptions }

// TestBuildToolDefinitionsNilPropertiesBecomesEmptyObject verifies that a
// tool whose input schema has no properties (for example an MCP tool
// reporting {"type": "object", "properties": {}}) still serializes
// "properties" as an empty JSON object. A nil Parameters map would serialize
// to null, which OpenAI rejects with "Invalid schema for function ... None is
// not of type 'object'".
func TestBuildToolDefinitionsNilPropertiesBecomesEmptyObject(t *testing.T) {
	t.Parallel()

	tool := staticParametersTool{
		info: fantasy.ToolInfo{
			Name:        "document_graphql_schema",
			Description: "Run a GraphQL query",
			Parameters:  nil,
		},
	}

	defs := BuildToolDefinitions([]fantasy.AgentTool{tool}, nil, nil)
	require.Len(t, defs, 1)

	ft, ok := defs[0].(fantasy.FunctionTool)
	require.True(t, ok, "expected a fantasy.FunctionTool")

	properties, ok := ft.InputSchema["properties"].(map[string]any)
	require.True(t, ok, "properties must be a map, got %T", ft.InputSchema["properties"])
	require.NotNil(t, properties, "properties must not be nil")

	// Verify it serializes to {} not null.
	bs, err := json.Marshal(ft.InputSchema)
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"object","properties":{}}`, string(bs))
}

func TestBuildToolDefinitionsFiltersInactiveToolsAndAppendsProviderTools(t *testing.T) {
	t.Parallel()

	active := staticParametersTool{info: fantasy.ToolInfo{Name: "active"}}
	inactive := staticParametersTool{info: fantasy.ToolInfo{Name: "inactive"}}
	provider := fantasy.ProviderDefinedTool{ID: "web_search", Name: "web_search"}

	defs := BuildToolDefinitions(
		[]fantasy.AgentTool{active, inactive},
		[]string{"active"},
		[]ProviderTool{{Definition: provider}},
	)

	require.Len(t, defs, 2)
	function, ok := defs[0].(fantasy.FunctionTool)
	require.True(t, ok)
	require.Equal(t, "active", function.Name)
	require.Equal(t, provider, defs[1])
}

func TestBuildToolDefinitionsPreservesFunctionToolOptions(t *testing.T) {
	t.Parallel()

	providerOptions := fantasy.ProviderOptions{
		fantasyopenai.Name: &fantasyopenai.ProviderOptions{},
	}
	tool := staticParametersTool{
		info:            fantasy.ToolInfo{Name: "test_tool"},
		providerOptions: providerOptions,
	}

	defs := BuildToolDefinitions([]fantasy.AgentTool{tool}, nil, nil)
	require.Len(t, defs, 1)
	function, ok := defs[0].(fantasy.FunctionTool)
	require.True(t, ok)
	require.Equal(t, "test_tool", function.Name)
	require.Equal(t, providerOptions, function.ProviderOptions)
}

type customSchemaTool struct {
	staticParametersTool
	schema map[string]any
}

func (t customSchemaTool) InputSchema() map[string]any {
	return t.schema
}

func TestBuildToolDefinitionsPreservesCustomInputSchemaWithDraftAndDefs(t *testing.T) {
	t.Parallel()

	originalSchema := map[string]any{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"$defs": map[string]any{
			"Coordinate": map[string]any{
				"type": "number",
			},
		},
		"type": "object",
		"properties": map[string]any{
			"range": map[string]any{
				"type": "array",
				"items": []any{
					map[string]any{"type": "number"},
					map[string]any{"type": "number"},
				},
			},
		},
		"required": []string{"range"},
	}

	tool := customSchemaTool{
		staticParametersTool: staticParametersTool{
			info: fantasy.ToolInfo{
				Name:        "geo_range",
				Description: "Query a coordinate range",
			},
		},
		schema: originalSchema,
	}

	defs := BuildToolDefinitions([]fantasy.AgentTool{tool}, nil, nil)
	require.Len(t, defs, 1)

	ft, ok := defs[0].(fantasy.FunctionTool)
	require.True(t, ok)
	require.Equal(t, "geo_range", ft.Name)
	require.Equal(t, "http://json-schema.org/draft-07/schema#", ft.InputSchema["$schema"])
	require.NotNil(t, ft.InputSchema["$defs"])
	require.Equal(t, "object", ft.InputSchema["type"])

	props, ok := ft.InputSchema["properties"].(map[string]any)
	require.True(t, ok)
	rangeProp, ok := props["range"].(map[string]any)
	require.True(t, ok)
	items, ok := rangeProp["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 2)

	// Verify deep clone prevents mutating original schema
	ft.InputSchema["$schema"] = "mutated"
	require.Equal(t, "http://json-schema.org/draft-07/schema#", originalSchema["$schema"])
}

// TestBuildToolDefinitionsNormalizesJSONRequired verifies that a schema
// decoded from JSON, where "required" is []any rather than []string, is
// normalized to []string. MCP and dynamic tool schemas arrive via JSON
// unmarshal, and the Anthropic provider in fantasy only accepts
// "required" as []string, silently sending an empty list otherwise.
func TestBuildToolDefinitionsNormalizesJSONRequired(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		schema   string
		expected []string
	}{
		{
			name:     "JSONRequiredBecomesStringSlice",
			schema:   `{"type":"object","properties":{"range":{"type":"array"}},"required":["range"]}`,
			expected: []string{"range"},
		},
		{
			name:     "NonStringEntriesAreSkipped",
			schema:   `{"type":"object","properties":{"range":{"type":"array"}},"required":["range",42,true,"label"]}`,
			expected: []string{"range", "label"},
		},
		{
			name:     "EmptyRequiredIsOmitted",
			schema:   `{"type":"object","properties":{},"required":[]}`,
			expected: nil,
		},
		{
			name:     "AllNonStringRequiredIsOmitted",
			schema:   `{"type":"object","properties":{},"required":[42]}`,
			expected: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var schema map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.schema), &schema))
			// Production schemas arrive JSON-unmarshalled, so
			// "required" starts out as []any, not []string.
			require.IsType(t, []any{}, schema["required"])

			tool := customSchemaTool{
				staticParametersTool: staticParametersTool{
					info: fantasy.ToolInfo{Name: "geo_range"},
				},
				schema: schema,
			}
			defs := BuildToolDefinitions([]fantasy.AgentTool{tool}, nil, nil)
			require.Len(t, defs, 1)
			ft, ok := defs[0].(fantasy.FunctionTool)
			require.True(t, ok)

			if tc.expected == nil {
				require.NotContains(t, ft.InputSchema, "required")
			} else {
				require.Equal(t, tc.expected, ft.InputSchema["required"])
			}
			// Normalization must not rewrite the caller's schema.
			require.IsType(t, []any{}, schema["required"])
		})
	}
}
