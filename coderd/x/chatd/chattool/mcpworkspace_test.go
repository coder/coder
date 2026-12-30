package chattool_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

// fakeAgentConn implements just enough of workspacesdk.AgentConn
// for testing CallMCPTool.
type fakeAgentConn struct {
	workspacesdk.AgentConn
	callMCPToolFunc func(ctx context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error)
}

func (f *fakeAgentConn) CallMCPTool(ctx context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
	return f.callMCPToolFunc(ctx, req)
}

func TestWorkspaceMCPTool_Errors(t *testing.T) {
	t.Parallel()

	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()

		tool := chattool.NewWorkspaceMCPTools(
			[]workspacesdk.MCPToolInfo{{
				Name:        "test__echo",
				Description: "test tool",
			}},
			func(ctx context.Context) (workspacesdk.AgentConn, error) {
				return &fakeAgentConn{
					callMCPToolFunc: func(_ context.Context, _ workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
						return workspacesdk.CallMCPToolResponse{}, codersdk.NewError(
							http.StatusNotFound,
							codersdk.Response{
								Message: "MCP tool call failed.",
								Detail:  `unknown MCP server: "test"`,
							},
						)
					},
				}, nil
			},
		)[0]

		resp, err := tool.Run(context.Background(), fantasy.ToolCall{})
		require.NoError(t, err)
		assert.True(t, resp.IsError, "response should be an error")
	})

	t.Run("BadGateway", func(t *testing.T) {
		t.Parallel()

		tool := chattool.NewWorkspaceMCPTools(
			[]workspacesdk.MCPToolInfo{{
				Name:        "test__echo",
				Description: "test tool",
			}},
			func(ctx context.Context) (workspacesdk.AgentConn, error) {
				return &fakeAgentConn{
					callMCPToolFunc: func(_ context.Context, _ workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
						return workspacesdk.CallMCPToolResponse{}, codersdk.NewError(
							http.StatusBadGateway,
							codersdk.Response{
								Message: "Bad Gateway",
							},
						)
					},
				}, nil
			},
		)[0]

		resp, err := tool.Run(context.Background(), fantasy.ToolCall{})
		require.NoError(t, err)
		assert.True(t, resp.IsError)
	})

	t.Run("ToolError", func(t *testing.T) {
		t.Parallel()

		tool := chattool.NewWorkspaceMCPTools(
			[]workspacesdk.MCPToolInfo{{
				Name:        "test__echo",
				Description: "test tool",
			}},
			func(ctx context.Context) (workspacesdk.AgentConn, error) {
				return &fakeAgentConn{
					callMCPToolFunc: func(_ context.Context, _ workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
						return workspacesdk.CallMCPToolResponse{
							IsError: true,
							Content: []workspacesdk.MCPToolContent{
								{Type: "text", Text: "tool error"},
							},
						}, nil
					},
				}, nil
			},
		)[0]

		resp, err := tool.Run(context.Background(), fantasy.ToolCall{})
		require.NoError(t, err)
		assert.True(t, resp.IsError)
	})
}

func TestWorkspaceMCPTool_ConvertsMixedContent(t *testing.T) {
	t.Parallel()

	image := []byte{0x89, 'P', 'N', 'G', 1, 2, 3}
	audio := []byte("wav-bytes")
	pdf := []byte("%PDF-1.7 report")
	encoded := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	text := func(s string) workspacesdk.MCPToolContent { return workspacesdk.MCPToolContent{Type: "text", Text: s} }
	png := workspacesdk.MCPToolContent{Type: "image", Data: encoded(image), MediaType: "image/png"}

	for _, tc := range []struct {
		name   string
		dedupe bool
		resp   workspacesdk.CallMCPToolResponse
		want   fantasy.ToolResponse
	}{
		{
			name: "TextThenImage",
			resp: workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{text("Ran Playwright code"), png}},
			want: fantasy.ToolResponse{Type: "image", Data: image, MediaType: "image/png", Content: "Ran Playwright code"},
		},
		{
			name: "FirstImageKeptTextJoined",
			resp: workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{
				png,
				{Type: "image", Data: encoded(audio), MediaType: "image/jpeg"},
				text("first"),
				text("second"),
			}},
			want: fantasy.ToolResponse{Type: "image", Data: image, MediaType: "image/png", Content: "first\nsecond"},
		},
		{
			name: "AudioIsMedia",
			resp: workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{
				text("transcript"),
				{Type: "audio", Data: encoded(audio), MediaType: "audio/wav"},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: audio, MediaType: "audio/wav", Content: "transcript"},
		},
		{
			name: "ImageWithoutMediaTypeStaysText",
			resp: workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{
				text("captured"),
				{Type: "image", Data: encoded(image)},
			}},
			want: fantasy.ToolResponse{Type: "text", Content: "captured"},
		},
		{
			name: "ErrorFlagKept",
			resp: workspacesdk.CallMCPToolResponse{IsError: true, Content: []workspacesdk.MCPToolContent{text("boom"), png}},
			want: fantasy.ToolResponse{Type: "image", Data: image, MediaType: "image/png", Content: "boom", IsError: true},
		},
		{
			// Agents that predate IncludeResult replace embedded resources
			// with a placeholder and drop structured content.
			name: "LegacyEmbeddedResourcePlaceholderStaysText",
			resp: workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{
				text("Report ready"),
				{Type: "resource", Text: "[embedded resource: *mcp.ResourceContents]"},
			}},
			want: fantasy.ToolResponse{Type: "text", Content: "Report ready\n[embedded resource: *mcp.ResourceContents]"},
		},
		{
			name: "ResultKeepsEmbeddedPDFAndStructuredContent",
			resp: workspacesdk.CallMCPToolResponse{Result: json.RawMessage(`{
				"content": [
					{"type": "text", "text": "Report ready"},
					{"type": "resource", "resource": {"uri": "file:///report.pdf", "mimeType": "application/pdf", "blob": "` + encoded(pdf) + `"}}
				],
				"structuredContent": {"pages": 2}
			}`)},
			want: fantasy.ToolResponse{Type: "media", Data: pdf, MediaType: "application/pdf", Filename: "report.pdf", Content: "Report ready\n{\"pages\":2}"},
		},
		{
			name:   "DedupeResults",
			dedupe: true,
			resp: workspacesdk.CallMCPToolResponse{Result: json.RawMessage(`{
				"content": [{"type": "text", "text": "{ \"pages\": 2 }"}],
				"structuredContent": {"pages": 2}
			}`)},
			want: fantasy.NewTextResponse(`{ "pages": 2 }`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tool := chattool.NewWorkspaceMCPTools(
				[]workspacesdk.MCPToolInfo{{Name: "browser__take_screenshot"}},
				func(context.Context) (workspacesdk.AgentConn, error) {
					return &fakeAgentConn{
						callMCPToolFunc: func(_ context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
							assert.True(t, req.IncludeResult, "coderd must ask for the MCP result")
							return tc.resp, nil
						},
					}, nil
				},
			)[0]

			if tc.dedupe {
				tool.(mcpclient.ResultDeduper).DedupeResults()
			}
			resp, err := tool.Run(context.Background(), fantasy.ToolCall{Input: "{}"})
			require.NoError(t, err)
			require.Equal(t, tc.want, resp)
		})
	}
}

func TestWorkspaceMCPTool_SanitizesModelNameKeepsRoutingName(t *testing.T) {
	t.Parallel()

	t.Run("InvalidCharsSanitizedForModelOriginalForRouting", func(t *testing.T) {
		t.Parallel()

		var gotToolName string
		tool := chattool.NewWorkspaceMCPTools(
			[]workspacesdk.MCPToolInfo{{
				// "@" is outside the provider's allowed tool-name set; the
				// model must never see it or the whole request is rejected.
				Name:        "weather@home__get_forecast",
				Description: "test tool",
			}},
			func(_ context.Context) (workspacesdk.AgentConn, error) {
				return &fakeAgentConn{
					callMCPToolFunc: func(_ context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
						gotToolName = req.ToolName
						return workspacesdk.CallMCPToolResponse{
							Content: []workspacesdk.MCPToolContent{{Type: "text", Text: "ok"}},
						}, nil
					},
				}, nil
			},
		)[0]

		// The model-facing name is sanitized to the provider-safe set.
		assert.Equal(t, "weather_home__get_forecast", tool.Info().Name)

		resp, err := tool.Run(context.Background(), fantasy.ToolCall{})
		require.NoError(t, err)
		assert.False(t, resp.IsError)
		// The agent receives the original name so it can route the call to
		// the correct server and original tool.
		assert.Equal(t, "weather@home__get_forecast", gotToolName)
	})

	t.Run("ValidNameUnchanged", func(t *testing.T) {
		t.Parallel()

		tool := chattool.NewWorkspaceMCPTools(
			[]workspacesdk.MCPToolInfo{{
				Name:        "github__create_issue",
				Description: "test tool",
			}},
			func(_ context.Context) (workspacesdk.AgentConn, error) {
				return &fakeAgentConn{
					callMCPToolFunc: func(_ context.Context, _ workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
						return workspacesdk.CallMCPToolResponse{}, nil
					},
				}, nil
			},
		)[0]

		// A name already within the allowed set is left untouched.
		assert.Equal(t, "github__create_issue", tool.Info().Name)
	})

	t.Run("LongNameTruncatedForModel", func(t *testing.T) {
		t.Parallel()

		// A name longer than the provider limit is truncated. "srv__" plus a
		// 64-char tool name exceeds the 64-char cap.
		longName := "srv__" + strings.Repeat("a", 64)
		tool := chattool.NewWorkspaceMCPTools(
			[]workspacesdk.MCPToolInfo{{
				Name:        longName,
				Description: "test tool",
			}},
			func(_ context.Context) (workspacesdk.AgentConn, error) {
				return &fakeAgentConn{
					callMCPToolFunc: func(_ context.Context, _ workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
						return workspacesdk.CallMCPToolResponse{}, nil
					},
				}, nil
			},
		)[0]

		// The model-facing name is capped at the strictest provider limit.
		assert.LessOrEqual(t, len(tool.Info().Name), 64)
	})
}

func TestNewWorkspaceMCPTools_DisambiguatesCollidingNames(t *testing.T) {
	t.Parallel()

	var routed []string
	getConn := func(_ context.Context) (workspacesdk.AgentConn, error) {
		return &fakeAgentConn{
			callMCPToolFunc: func(_ context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
				routed = append(routed, req.ToolName)
				return workspacesdk.CallMCPToolResponse{}, nil
			},
		}, nil
	}

	// Both names sanitize to "foo_bar__echo"; the set builder must keep them
	// distinct for the model while routing each to its own original name.
	infos := []workspacesdk.MCPToolInfo{
		{Name: "foo.bar__echo"},
		{Name: "foo_bar__echo"},
	}

	tools := chattool.NewWorkspaceMCPTools(infos, getConn)
	require.Len(t, tools, 2)

	names := []string{tools[0].Info().Name, tools[1].Info().Name}
	assert.NotEqual(t, names[0], names[1],
		"colliding model-facing names must be disambiguated")
	assert.ElementsMatch(t,
		[]string{"foo_bar__echo", "foo_bar__echo_2"}, names)

	// Each tool routes to its own original (unsanitized) name.
	for _, tl := range tools {
		_, err := tl.Run(context.Background(), fantasy.ToolCall{})
		require.NoError(t, err)
	}
	assert.ElementsMatch(t,
		[]string{"foo.bar__echo", "foo_bar__echo"}, routed)
}
