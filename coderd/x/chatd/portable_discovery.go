package chatd

import (
	"context"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/toolschema"
	"github.com/coder/coder/v2/codersdk"
)

const discoveryCall = "call_discovered"

var errInvalidDiscoveryCall = xerrors.New("invalid discovery call; search for an allowed tool first and pass its exact name and a JSON object string in arguments")

// discoveryEnvelope is the wire format of call_discovered. Encoding arguments
// as a JSON string works on strict-schema providers that cannot describe an
// arbitrary object in a function schema.
type discoveryEnvelope struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// portableDiscovery is the set of deferred MCP tool names the model reaches
// through call_discovered, which keeps the advertised tool list fixed during
// MCP discovery. It translates only at the provider boundary: execution,
// lifecycle hooks, streaming, and persisted history keep canonical MCP names.
// A nil set means portable discovery is off, and its methods change nothing.
type portableDiscovery map[string]bool

// canUsePortableDiscovery reports whether the turn can advertise
// call_discovered without a name collision. Dynamic and provider tools run
// outside the local execution path that translation covers.
func canUsePortableDiscovery(
	tools []fantasy.AgentTool,
	dynamicToolNames map[string]bool,
	providerTools []chatloop.ProviderTool,
) bool {
	return len(dynamicToolNames) == 0 && len(providerTools) == 0 &&
		!slices.ContainsFunc(tools, func(tool fantasy.AgentTool) bool {
			return tool.Info().Name == discoveryCall
		})
}

// newDiscoveryTool advertises call_discovered. Valid calls are translated and
// invalid ones rejected before execution, so its handler only fails closed.
func newDiscoveryTool() fantasy.AgentTool {
	return fantasy.NewAgentTool(
		discoveryCall,
		"Call a cataloged MCP tool. Supply its exact name and a JSON object encoded as a string in arguments. Search with find_tools first if you do not already have its input schema.",
		func(context.Context, discoveryEnvelope, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextErrorResponse(errInvalidDiscoveryCall.Error()), nil
		},
	)
}

// deferredMCPToolSchemas builds normalized JSON input schemas keyed by tool
// name for find_tools to embed in its model-only portable results.
func deferredMCPToolSchemas(candidates []deferredMCPTool) map[string]map[string]any {
	tools := make([]fantasy.AgentTool, 0, len(candidates))
	for _, candidate := range candidates {
		tools = append(tools, candidate.tool)
	}
	schemas := make(map[string]map[string]any, len(tools))
	for _, def := range chatloop.BuildToolDefinitions(tools, nil, nil) {
		if fn, ok := def.(fantasy.FunctionTool); ok {
			schemas[fn.Name] = fn.InputSchema
		}
	}
	return schemas
}

// projectMessages returns a copy of messages with deferred MCP tool calls
// wrapped in call_discovered envelopes, so the model only sees names present
// in its fixed tool definitions.
func (d portableDiscovery) projectMessages(messages []fantasy.Message) []fantasy.Message {
	projected := slices.Clone(messages)
	for i := range projected {
		content := slices.Clone(projected[i].Content)
		for j, part := range content {
			call, ok := part.(fantasy.ToolCallPart)
			if !ok || call.ProviderExecuted || !d[call.ToolName] {
				continue
			}
			raw, err := json.Marshal(discoveryEnvelope{Name: call.ToolName, Arguments: call.Input})
			if err != nil {
				continue
			}
			call.ToolName, call.Input = discoveryCall, string(raw)
			content[j] = call
		}
		projected[i].Content = content
	}
	return projected
}

// resolve unwraps a call_discovered envelope into an authorized deferred MCP
// tool name and unambiguous JSON-object arguments. Decoding into a map matches
// keys exactly, where a struct would also accept other spellings.
func (d portableDiscovery) resolve(raw string) (name, arguments string, ok bool) {
	var envelope map[string]string
	if !utf8.ValidString(raw) || json.Unmarshal([]byte(raw), &envelope) != nil ||
		len(envelope) != 2 || toolschema.ValidateUnambiguous(nil, []byte(raw)) != nil {
		return "", "", false
	}
	name, hasName := envelope["name"]
	arguments, hasArgs := envelope["arguments"]
	var object map[string]json.RawMessage
	if !hasName || !hasArgs || !d[name] || json.Unmarshal([]byte(arguments), &object) != nil ||
		object == nil || toolschema.ValidateUnambiguous(nil, []byte(arguments)) != nil {
		return "", "", false
	}
	return name, arguments, true
}

// unresolved reports whether a call still names call_discovered, which after
// translate means that its envelope is invalid.
func (d portableDiscovery) unresolved(call fantasy.ToolCallContent) bool {
	return d != nil && call.ToolName == discoveryCall
}

// publisher streams resolved call_discovered calls under their canonical tool
// name and arguments. Deltas, results, and invalid calls are suppressed.
func (d portableDiscovery) publisher(publish func(codersdk.ChatMessageRole, codersdk.ChatMessagePart)) func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {
	if d == nil {
		return publish
	}
	return func(role codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
		if part.ToolName == discoveryCall {
			if part.Type != codersdk.ChatMessagePartTypeToolCall || part.ArgsDelta != "" {
				return
			}
			name, arguments, ok := d.resolve(string(part.Args))
			if !ok {
				return
			}
			part.ToolName, part.Args = name, json.RawMessage(arguments)
		}
		publish(role, part)
	}
}

// translate rewrites valid call_discovered calls, and the output-limit results
// that follow them, to their canonical MCP tool name and arguments before
// admission, hooks, execution, and persistence. Invalid calls keep the
// call_discovered name so partitionInvalidToolCalls rejects them.
func (d portableDiscovery) translate(content []fantasy.Content) {
	if d == nil {
		return
	}
	names := make(map[string]string)
	for i, item := range content {
		if call, ok := item.(fantasy.ToolCallContent); ok && call.ToolName == discoveryCall {
			if name, arguments, ok := d.resolve(call.Input); ok {
				call.ToolName, call.Input = name, arguments
				content[i] = call
				names[call.ToolCallID] = name
			}
			continue
		}
		if result, ok := asToolResultContent(item); ok && result.ToolName == discoveryCall {
			if name, ok := names[result.ToolCallID]; ok {
				result.ToolName = name
				content[i] = result
			}
		}
	}
}

// rejectRebound moves calls whose MCP server changed since the model made them
// from allowed to denied, so a pending call never runs against a server other
// than the one it was persisted with.
func (d portableDiscovery) rejectRebound(
	prepared turnEnvironment,
	allowed []fantasy.ToolCallContent,
	allowedIndexes []int,
	denied []fantasy.ToolResultContent,
) ([]fantasy.ToolCallContent, []int, []fantasy.ToolResultContent, error) {
	if d == nil {
		return allowed, allowedIndexes, denied, nil
	}
	persisted, err := persistedMCPConfigIDs(prepared.Messages)
	if err != nil {
		return nil, nil, nil, err
	}
	var kept []fantasy.ToolCallContent
	var keptIndexes []int
	for i, call := range allowed {
		persistedID, bound := persisted[call.ToolCallID]
		currentID, exists := prepared.ToolNameToConfigID[call.ToolName]
		if bound && (!exists || currentID != persistedID) {
			denied = append(denied, fantasy.ToolResultContent{
				ToolCallID: call.ToolCallID,
				ToolName:   call.ToolName,
				Result: fantasy.ToolResultOutputContentError{
					Error: xerrors.New("MCP server binding changed since admission; request a fresh call"),
				},
			})
			continue
		}
		kept = append(kept, call)
		keptIndexes = append(keptIndexes, allowedIndexes[i])
	}
	return kept, keptIndexes, denied, nil
}

// persistedMCPConfigIDs returns the MCP server config that each tool call of
// the last assistant message was persisted with, by tool call ID.
func persistedMCPConfigIDs(messages []database.ChatMessage) (map[string]uuid.UUID, error) {
	index := lastMessageIndex(messages, func(msg database.ChatMessage) bool {
		return msg.Role == database.ChatMessageRoleAssistant
	})
	ids := make(map[string]uuid.UUID)
	if index == -1 {
		return ids, nil
	}
	parts, err := chatprompt.ParseContent(messages[index])
	if err != nil {
		return nil, xerrors.Errorf("parse assistant message: %w", err)
	}
	for _, part := range parts {
		if part.Type == codersdk.ChatMessagePartTypeToolCall && !part.ProviderExecuted && part.MCPServerConfigID.Valid {
			ids[part.ToolCallID] = part.MCPServerConfigID.UUID
		}
	}
	return ids, nil
}
