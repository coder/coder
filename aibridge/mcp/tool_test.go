package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogjson"
	"github.com/coder/coder/v2/aibridge/mcp"
)

func TestSanitizeToolName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "AlreadyValid",
			input:    "my_tool-name123",
			expected: "my_tool-name123",
		},
		{
			name:     "DotsReplaced",
			input:    "awslabs.aws-documentation-mcp-server",
			expected: "awslabs_aws-documentation-mcp-server",
		},
		{
			name:     "MultipleDots",
			input:    "com.example.tool.v2",
			expected: "com_example_tool_v2",
		},
		{
			name:     "Spaces",
			input:    "my tool name",
			expected: "my_tool_name",
		},
		{
			name:     "SpecialCharacters",
			input:    "tool@v2#special!",
			expected: "tool_v2_special_",
		},
		{
			name:     "Empty",
			input:    "",
			expected: "",
		},
		{
			name:     "AllInvalid",
			input:    "...",
			expected: "___",
		},
		{
			name:     "Slashes",
			input:    "org/repo/tool",
			expected: "org_repo_tool",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := mcp.SanitizeToolName(tt.input)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestEncodeToolID_SanitizesComponents(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		server   string
		tool     string
		expected string
	}{
		{
			name:     "ValidNames",
			server:   "my-server",
			tool:     "my_tool",
			expected: "bmcp_my-server_my_tool",
		},
		{
			name:     "DottedServerName",
			server:   "awslabs.aws-documentation-mcp-server",
			tool:     "read_documentation",
			expected: "bmcp_awslabs_aws-documentation-mcp-server_read_documentation",
		},
		{
			name:     "DottedToolName",
			server:   "server",
			tool:     "com.example.action",
			expected: "bmcp_server_com_example_action",
		},
		{
			name:     "BothDotted",
			server:   "org.server",
			tool:     "ns.action",
			expected: "bmcp_org_server_ns_action",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := mcp.EncodeToolID(tt.server, tt.tool)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestEncodeToolID_TruncatesLongNames(t *testing.T) {
	t.Parallel()

	// "bmcp_" prefix = 5 chars, "_" delimiter = 1 char, so
	// server + tool budget is MaxToolNameLen - 6.
	longServer := strings.Repeat("a", 40)
	longTool := strings.Repeat("b", 40)

	id := mcp.EncodeToolID(longServer, longTool)
	require.LessOrEqual(t, len(id), mcp.MaxToolNameLen,
		"encoded ID must not exceed MaxToolNameLen")
	assert.True(t, strings.HasPrefix(id, "bmcp_"))
}

// toolCallerFunc adapts a function to [mcp.ToolCaller].
type toolCallerFunc func(context.Context, *mcpsdk.CallToolParams) (*mcpsdk.CallToolResult, error)

func (f toolCallerFunc) CallTool(ctx context.Context, params *mcpsdk.CallToolParams) (*mcpsdk.CallToolResult, error) {
	return f(ctx, params)
}

// TestToolCallOmitsInput asserts that injected tool arguments never reach the
// log line written for each call, on success at debug level or on failure.
func TestToolCallOmitsInput(t *testing.T) {
	t.Parallel()

	toolInput := map[string]any{"command": "ls"}
	marshaledInput, err := json.Marshal(toolInput)
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		callErr error
	}{
		{name: "Success"},
		{name: "Failure", callErr: xerrors.New("call failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			tool := &mcp.Tool{
				Name:       "bash",
				ServerName: "coder",
				Logger:     slog.Make(slogjson.Sink(&buf)).Leveled(slog.LevelDebug),
				Client: toolCallerFunc(func(context.Context, *mcpsdk.CallToolParams) (*mcpsdk.CallToolResult, error) {
					return &mcpsdk.CallToolResult{}, tc.callErr
				}),
			}

			_, err := tool.Call(t.Context(), toolInput, noop.NewTracerProvider().Tracer("test"))
			if tc.callErr != nil {
				require.ErrorIs(t, err, tc.callErr)
			} else {
				require.NoError(t, err)
			}

			// slogjson renders a []byte field as an array of numbers, which no
			// substring check can match, so assert the exact field set and the
			// size value: an added field under any key, or the input in place of
			// its size, fails the test.
			var line struct {
				Message string         `json:"msg"`
				Fields  map[string]any `json:"fields"`
			}
			require.NoError(t, json.Unmarshal(buf.Bytes(), &line))
			require.Equal(t, "injected tool invoked", line.Message)
			require.ElementsMatch(t,
				[]string{"name", "server", "input_bytes", "duration_sec", "error"},
				slices.Collect(maps.Keys(line.Fields)),
				"tool call line fields changed: this line is written whatever the structured logging setting, so a new field must not carry tool input or results")
			require.Equal(t, float64(len(marshaledInput)), line.Fields["input_bytes"])
		})
	}
}
