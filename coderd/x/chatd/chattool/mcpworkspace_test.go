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
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

type fakeAgentConn struct {
	workspacesdk.AgentConn
	callMCPToolFunc func(ctx context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error)
}

func (f *fakeAgentConn) CallMCPTool(ctx context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
	return f.callMCPToolFunc(ctx, req)
}

func newWorkspaceMCPTool(name string, fn func(context.Context, workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error)) fantasy.AgentTool {
	return chattool.NewWorkspaceMCPTools(
		[]workspacesdk.MCPToolInfo{{Name: name, Description: "test tool"}},
		func(context.Context) (workspacesdk.AgentConn, error) { return &fakeAgentConn{callMCPToolFunc: fn}, nil },
	)[0]
}

func TestWorkspaceMCPTool_Errors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		resp workspacesdk.CallMCPToolResponse
		err  error
	}{
		{"NotFound", workspacesdk.CallMCPToolResponse{}, codersdk.NewError(http.StatusNotFound, codersdk.Response{Message: "MCP tool call failed.", Detail: `unknown MCP server: "test"`})},
		{"BadGateway", workspacesdk.CallMCPToolResponse{}, codersdk.NewError(http.StatusBadGateway, codersdk.Response{Message: "Bad Gateway"})},
		{"ToolError", workspacesdk.CallMCPToolResponse{IsError: true, Content: []workspacesdk.MCPToolContent{{Type: "text", Text: "tool error"}}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tool := newWorkspaceMCPTool("test__echo", func(context.Context, workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
				return tc.resp, tc.err
			})
			resp := runTool(t, tool, "", "")
			assert.True(t, resp.IsError)
		})
	}
}

func TestWorkspaceMCPTool_ConvertsMixedContent(t *testing.T) {
	t.Parallel()
	image, audio, pdf := []byte{0x89, 'P', 'N', 'G', 1, 2, 3}, []byte("wav-bytes"), []byte("%PDF-1.7 report")
	enc := base64.StdEncoding.EncodeToString
	txt := func(s string) workspacesdk.MCPToolContent { return workspacesdk.MCPToolContent{Type: "text", Text: s} }
	png := workspacesdk.MCPToolContent{Type: "image", Data: enc(image), MediaType: "image/png"}

	for _, tc := range []struct {
		name string
		resp workspacesdk.CallMCPToolResponse
		want fantasy.ToolResponse
	}{
		{"TextThenImage", workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{txt("Ran Playwright code"), png}}, fantasy.ToolResponse{Type: "image", Data: image, MediaType: "image/png", Content: "Ran Playwright code"}},
		{"FirstImageKeptTextJoined", workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{png, {Type: "image", Data: enc(audio), MediaType: "image/jpeg"}, txt("first"), txt("second")}}, fantasy.ToolResponse{Type: "image", Data: image, MediaType: "image/png", Content: "first\nsecond"}},
		{"AudioIsMedia", workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{txt("transcript"), {Type: "audio", Data: enc(audio), MediaType: "audio/wav"}}}, fantasy.ToolResponse{Type: "media", Data: audio, MediaType: "audio/wav", Content: "transcript"}},
		{"ImageWithoutMediaTypeStaysText", workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{txt("captured"), {Type: "image", Data: enc(image)}}}, fantasy.ToolResponse{Type: "text", Content: "captured"}},
		{"ErrorFlagKept", workspacesdk.CallMCPToolResponse{IsError: true, Content: []workspacesdk.MCPToolContent{txt("boom"), png}}, fantasy.ToolResponse{Type: "image", Data: image, MediaType: "image/png", Content: "boom", IsError: true}},
		{"LegacyEmbeddedResourcePlaceholderStaysText", workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{txt("Report ready"), {Type: "resource", Text: "[embedded resource: *mcp.ResourceContents]"}}}, fantasy.ToolResponse{Type: "text", Content: "Report ready\n[embedded resource: *mcp.ResourceContents]"}},
		{"ResultKeepsEmbeddedPDFAndStructuredContent", workspacesdk.CallMCPToolResponse{Result: json.RawMessage(`{"content":[{"type":"text","text":"Report ready"},{"type":"resource","resource":{"uri":"file:///report.pdf","mimeType":"application/pdf","blob":"` + enc(pdf) + `"}}],"structuredContent":{"pages":2}}`)}, fantasy.ToolResponse{Type: "media", Data: pdf, MediaType: "application/pdf", Filename: "report.pdf", Content: "Report ready\n{\"pages\":2}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tool := newWorkspaceMCPTool("browser__take_screenshot", func(_ context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
				assert.True(t, req.IncludeResult)
				return tc.resp, nil
			})
			require.Equal(t, tc.want, runTool(t, tool, "", "{}"))
		})
	}
}

func TestWorkspaceMCPTool_SanitizesAndDisambiguatesNames(t *testing.T) {
	t.Parallel()

	var routed []string
	call := func(_ context.Context, req workspacesdk.CallMCPToolRequest) (workspacesdk.CallMCPToolResponse, error) {
		routed = append(routed, req.ToolName)
		return workspacesdk.CallMCPToolResponse{Content: []workspacesdk.MCPToolContent{{Type: "text", Text: "ok"}}}, nil
	}

	sanitized := newWorkspaceMCPTool("weather@home__get_forecast", call)
	assert.Equal(t, "weather_home__get_forecast", sanitized.Info().Name)
	assert.False(t, runTool(t, sanitized, "", "").IsError)
	assert.Equal(t, []string{"weather@home__get_forecast"}, routed)

	assert.Equal(t, "github__create_issue", newWorkspaceMCPTool("github__create_issue", call).Info().Name)
	assert.LessOrEqual(t, len(newWorkspaceMCPTool("srv__"+strings.Repeat("a", 64), call).Info().Name), 64)

	routed = nil
	tools := chattool.NewWorkspaceMCPTools(
		[]workspacesdk.MCPToolInfo{{Name: "foo.bar__echo"}, {Name: "foo_bar__echo"}},
		func(context.Context) (workspacesdk.AgentConn, error) {
			return &fakeAgentConn{callMCPToolFunc: call}, nil
		},
	)
	require.Len(t, tools, 2)
	assert.ElementsMatch(t, []string{"foo_bar__echo", "foo_bar__echo_2"}, []string{tools[0].Info().Name, tools[1].Info().Name})
	for _, tl := range tools {
		runTool(t, tl, "", "")
	}
	assert.ElementsMatch(t, []string{"foo.bar__echo", "foo_bar__echo"}, routed)
}
