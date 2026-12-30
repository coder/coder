package mcpclient

import (
	"bytes"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ResultDeduper is an MCP tool that can leave out a structured result that its
// server also sent as text.
type ResultDeduper interface {
	// DedupeResults applies to later runs. Call it before the tool runs.
	DedupeResults()
}

// DropDuplicateStructuredContent clears the structured content of result when a
// text block holds the same JSON value. Servers usually send both, as the MCP
// spec asks. Whitespace, key order, and escaping may differ.
func DropDuplicateStructuredContent(result *mcp.CallToolResult) {
	if result == nil || result.StructuredContent == nil {
		return
	}
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil {
		return
	}
	for _, item := range result.Content {
		text, ok := item.(*mcp.TextContent)
		if !ok {
			continue
		}
		var value any
		if json.Unmarshal([]byte(text.Text), &value) != nil {
			continue
		}
		if data, err := json.Marshal(value); err == nil && bytes.Equal(data, structured) {
			result.StructuredContent = nil
			return
		}
	}
}
