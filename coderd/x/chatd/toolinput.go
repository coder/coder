package chatd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/google/jsonschema-go/jsonschema"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/toolschema"
)

// partitionInvalidToolCalls rejects malformed JSON and invalid builtin inputs
// before pre_tool_use or execution. Synthetic tool errors let the model correct
// its arguments without failing the turn. allowedIndexes maps allowed calls
// back to the input order without relying on duplicate-prone IDs.
func partitionInvalidToolCalls(
	prepared turnEnvironment,
	toolCalls []fantasy.ToolCallContent,
) (allowed []fantasy.ToolCallContent, allowedIndexes []int, rejected []fantasy.ToolResultContent) {
	for i, toolCall := range toolCalls {
		if !json.Valid([]byte(toolCall.Input)) {
			rejected = append(rejected, malformedToolResult(toolCall))
			continue
		}
		if err := validateBuiltinToolInput(prepared, toolCall.ToolName, []byte(toolCall.Input)); err != nil {
			rejected = append(rejected, invalidToolInputResult(toolCall, err))
			continue
		}
		allowed = append(allowed, toolCall)
		allowedIndexes = append(allowedIndexes, i)
	}
	return allowed, allowedIndexes, rejected
}

// validateOverriddenToolInputs rechecks the inputs a pre_tool_use consumer
// replaced. The model cannot fix an invalid override, so the turn fails
// closed instead of executing it.
func validateOverriddenToolInputs(prepared turnEnvironment, preflight chathooks.PreToolUseExecutionResult) error {
	for _, toolCall := range preflight.Allowed {
		if _, overridden := preflight.Overrides[toolCall.ToolCallID]; !overridden {
			continue
		}
		if err := validateBuiltinToolInput(prepared, toolCall.ToolName, []byte(toolCall.Input)); err != nil {
			return xerrors.Errorf("hook input override for tool %s: %w", toolCall.ToolName, err)
		}
	}
	return nil
}

// validateBuiltinToolInput only guards builtin tools, whose input coderd
// decodes itself. Dynamic calls are executed by the client and MCP calls by
// their own server, and a dynamic tool cannot shadow a builtin name.
func validateBuiltinToolInput(prepared turnEnvironment, toolName string, input []byte) error {
	if !prepared.BuiltinToolNames[toolName] {
		return nil
	}
	for _, tool := range prepared.Tools {
		info := tool.Info()
		if info.Name != toolName {
			continue
		}
		if err := toolschema.ValidateUnambiguous(info.Parameters, input); err != nil {
			return err
		}
		schemaJSON, err := json.Marshal(info.Parameters)
		if err != nil {
			return xerrors.Errorf("marshal tool schema: %w", err)
		}
		schema := jsonschema.Schema{Type: "object", Required: info.Required}
		if err := json.Unmarshal(schemaJSON, &schema.Properties); err != nil {
			return xerrors.Errorf("decode tool schema: %w", err)
		}
		normalizeToolMapSchemas(&schema)
		compiled, err := schema.Resolve(nil)
		if err != nil {
			return xerrors.Errorf("compile tool schema: %w", err)
		}
		var value any
		if err := json.Unmarshal(input, &value); err != nil {
			return xerrors.Errorf("decode tool input: %w", err)
		}
		// jsonschema-go wraps each recursive error with an absolute schema path.
		// Keep the innermost wrapper so the location and cause are reported once,
		// without repeating every ancestor path.
		err = compiled.Validate(value)
		for {
			cause := errors.Unwrap(err)
			if cause == nil || errors.Unwrap(cause) == nil {
				return err
			}
			err = cause
		}
	}
	return nil
}

// normalizeToolMapSchemas translates Fantasy's map[string]T wildcard property
// into JSON Schema's additionalProperties, leaving the tool metadata intact.
func normalizeToolMapSchemas(schema *jsonschema.Schema) {
	if schema == nil {
		return
	}
	for _, property := range schema.Properties {
		normalizeToolMapSchemas(property)
	}
	normalizeToolMapSchemas(schema.Items)
	normalizeToolMapSchemas(schema.AdditionalProperties)
	for _, branches := range [][]*jsonschema.Schema{schema.AnyOf, schema.OneOf, schema.AllOf} {
		for _, branch := range branches {
			normalizeToolMapSchemas(branch)
		}
	}
	if value, wildcard := schema.Properties["*"]; wildcard && len(schema.Properties) == 1 && schema.AdditionalProperties == nil {
		schema.AdditionalProperties = value
		schema.Properties = nil
	}
}

// malformedToolResult reports invalid JSON input so hook dispatch does not
// fail the turn and the model gets a description of the received bytes before
// persistence drops them and replays the call as {}.
func malformedToolResult(toolCall fantasy.ToolCallContent) fantasy.ToolResultContent {
	return fantasy.ToolResultContent{
		ToolCallID: toolCall.ToolCallID,
		ToolName:   toolCall.ToolName,
		Result: fantasy.ToolResultOutputContentError{
			Error: xerrors.New(inspectMalformedToolInput(toolCall.Input).String()),
		},
	}
}

// malformedToolInput summarizes rejected tool-call bytes before persistence
// discards invalid arguments.
type malformedToolInput struct {
	Bytes int
	// PROSE: NoInput is set when the input is empty or only JSON whitespace,
	// which includes persisted calls whose arguments were discarded.
	NoInput bool
	// PROSE: Truncated is set when the input ends before its first JSON value
	// is complete. The scanner error is not reported then, because it can
	// name a synthetic space as the invalid character.
	Truncated bool
	// SyntaxError and Offset come from encoding/json; Offset is the number of
	// bytes read before the parse error.
	SyntaxError string
	Offset      int64
	// ConcatenatedValues is the count of complete JSON values when the input
	// contains two or more values separated only by whitespace, and zero
	// otherwise.
	ConcatenatedValues int
	// PROSE: ConcatenatedObjects is set when every concatenated value is a
	// JSON object, so each one can be sent as its own tool call.
	ConcatenatedObjects bool
}

// PROSE: const doc comment: JSON's insignificant whitespace (RFC 8259).
const jsonWhitespace = " \t\r\n"

func inspectMalformedToolInput(input string) malformedToolInput {
	inspected := malformedToolInput{Bytes: len(input)}
	if strings.Trim(input, jsonWhitespace) == "" {
		inspected.NoInput = true
		return inspected
	}

	values, err := decodeJSONValues(input)
	if errors.Is(err, io.ErrUnexpectedEOF) && len(values) == 0 {
		inspected.Truncated = true
		return inspected
	}
	if err == nil && len(values) > 1 {
		inspected.ConcatenatedValues = len(values)
		inspected.ConcatenatedObjects = !slices.ContainsFunc(values, func(value json.RawMessage) bool {
			return value[0] != '{'
		})
	}

	var value json.RawMessage
	err = json.Unmarshal([]byte(input), &value)
	if syntaxErr, ok := errors.AsType[*json.SyntaxError](err); ok {
		inspected.SyntaxError = syntaxErr.Error()
		inspected.Offset = syntaxErr.Offset
	} else if err != nil {
		inspected.SyntaxError = err.Error()
	}
	return inspected
}

// PROSE: doc comment: decodes consecutive complete JSON values; the error is
// nil only when the input ends cleanly after the last value.
func decodeJSONValues(input string) ([]json.RawMessage, error) {
	decoder := json.NewDecoder(strings.NewReader(input))
	var values []json.RawMessage
	for {
		var value json.RawMessage
		err := decoder.Decode(&value)
		if errors.Is(err, io.EOF) {
			return values, nil
		}
		if err != nil {
			return values, err
		}
		values = append(values, value)
	}
}

func (m malformedToolInput) String() string {
	var b strings.Builder
	switch {
	case m.NoInput:
		_, _ = b.WriteString("DRAFT: This tool call was not executed because it had no input.")
	case m.Truncated:
		_, _ = fmt.Fprintf(&b, "DRAFT: This tool call was not executed because its input ended after %d bytes, before the JSON value was complete.",
			m.Bytes)
	default:
		_, _ = fmt.Fprintf(&b, "This tool call was not executed because the %d bytes received are not valid JSON: %s (byte offset %d).",
			m.Bytes, m.SyntaxError, m.Offset)
	}
	if m.ConcatenatedValues > 0 {
		_, _ = fmt.Fprintf(&b, " DRAFT: The input contained %d concatenated JSON values.", m.ConcatenatedValues)
	}
	if m.ConcatenatedObjects {
		_, _ = b.WriteString(" DRAFT: Send each invocation as its own tool call.")
	}
	// PROSE: the placeholder sentence must be conditional ("if ... shows as
	// {}"): persistence trims Unicode whitespace before validating, so input
	// such as NBSP followed by a valid object replays as that object.
	_, _ = b.WriteString(" DRAFT: If this call's input shows as {} in conversation history, that is a placeholder, not what was sent.")
	_, _ = b.WriteString(" Retry with one JSON object matching the tool schema.")
	return b.String()
}

func invalidToolInputResult(toolCall fantasy.ToolCallContent, err error) fantasy.ToolResultContent {
	message := "This tool call was not executed because its input is invalid: " + err.Error() +
		". Retry with a JSON object matching the tool schema, including all required properties and their declared types."
	return fantasy.ToolResultContent{
		ToolCallID: toolCall.ToolCallID,
		ToolName:   toolCall.ToolName,
		Result: fantasy.ToolResultOutputContentError{
			Error: xerrors.New(message),
		},
	}
}
