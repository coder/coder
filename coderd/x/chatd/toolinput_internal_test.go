package chatd

import (
	"context"
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

func fetchToolStub() fantasy.AgentTool {
	type input struct {
		URL string `json:"url"`
	}
	return fantasy.NewAgentTool("fetch", "", func(context.Context, input, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.ToolResponse{}, nil
	})
}

func TestPartitionToolCallsValidation(t *testing.T) {
	t.Parallel()

	t.Run("SchemaValidation", func(t *testing.T) {
		t.Parallel()
		type target struct {
			Path string `json:"path"`
		}
		type input struct {
			Target     target                       `json:"target"`
			Count      int                          `json:"count,omitempty"`
			Parameters map[string]string            `json:"parameters,omitempty"`
			Targets    []map[string]target          `json:"targets,omitempty"`
			Nested     map[string]map[string]string `json:"nested,omitempty"`
		}
		tool := fantasy.NewAgentTool("test", "", func(context.Context, input, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.ToolResponse{}, nil
		})
		prepared := turnEnvironment{Tools: []fantasy.AgentTool{tool}, BuiltinToolNames: map[string]bool{"test": true}}
		for _, tc := range []struct{ in, wantErr string }{
			{`{}`, `validating root: required: missing properties: ["target"]`},
			{`{"target":{}}`, `validating /properties/target: required: missing properties: ["path"]`},
			{`{"target":{"path":1}}`, `validating /properties/target/properties/path: type: 1 has type "integer", want "string"`},
			{`{"target":{"path":"a"},"count":1.5}`, `validating /properties/count: type: 1.5 has type "number", want "integer"`},
			{`null`, `validating root: type: <invalid reflect.Value> has type "null", want "object"`},
			{`[]`, `validating root: type: [] has type "array", want "object"`},
			{`{"target":{"path":"a"},"parameters":{"cpu":42}}`, `validating /properties/parameters/additionalProperties: type: 42 has type "integer", want "string"`},
			{`{"target":{"path":"a"},"targets":[{"first":{}}]}`, `validating /properties/targets/items/additionalProperties: required: missing properties: ["path"]`},
			{`{"target":{"path":"a"},"nested":{"first":{"cpu":42}}}`, `validating /properties/nested/additionalProperties/additionalProperties: type: 42 has type "integer", want "string"`},
			{`{"target":{"path":"a"},"extra":1}`, ""},
			{`{"target":{"path":"a"},"count":1,"parameters":{"cpu":"2","CPU":"4"},"targets":[{"first":{"path":"b"}}],"nested":{"first":{"cpu":"2"}}}`, ""},
		} {
			call := fantasy.ToolCallContent{ToolName: "test", Input: tc.in}
			allowed, _, rejected := partitionInvalidToolCalls(prepared, []fantasy.ToolCallContent{call})
			if tc.wantErr != "" {
				require.Empty(t, allowed, tc.in)
				require.Len(t, rejected, 1, tc.in)
				require.EqualError(t, rejected[0].Result.(fantasy.ToolResultOutputContentError).Error,
					"This tool call was not executed because its input is invalid: "+tc.wantErr+". Retry with a JSON object matching the tool schema, including all required properties and their declared types.")
			} else {
				require.Empty(t, rejected, tc.in)
				require.Equal(t, []fantasy.ToolCallContent{call}, allowed)
			}
		}
	})

	t.Run("ACPSpawnSchema", func(t *testing.T) {
		t.Parallel()
		tools := newACPTools(acpToolset{harnesses: []workspacesdk.ACPHarness{
			{Slug: "claude-code", ConfigOptions: []workspacesdk.ACPConfigOption{{ID: "mode", Values: []workspacesdk.ACPConfigValue{{ID: "code"}}}}},
			{Slug: "other"},
		}})
		prepared := turnEnvironment{Tools: tools, BuiltinToolNames: map[string]bool{"acp_spawn_agent": true}}
		for _, tc := range []struct{ in, wantErr string }{
			{`{"harness_id":"claude-code","prompt":"Report","working_directory":"/home/coder"}`, `missing properties: ["agent"]`},
			{`{"prompt":"task","working_directory":"/work","agent":{}}`, `missing properties: ["harness_id"]`},
			{`{"prompt":"task","working_directory":"/work","agent":{"harness_id":"unknown"}}`, "enum"},
			{`{"prompt":"task","working_directory":"/work","agent":{"harness_id":"claude-code","config":{"mode":"invalid"}}}`, "enum"},
			{`{"prompt":"task","working_directory":"/work","agent":{"harness_id":"other","config":{"mode":"code"}}}`, "unexpected additional properties"},
			{`{"prompt":"task","working_directory":"/work","agent":{"harness_id":"claude-code","extra":true}}`, "unexpected additional properties"},
			{`{"prompt":"task","working_directory":"/work","agent":{"harness_id":"claude-code","config":{"mode":"code"}}}`, ""},
			{`{"prompt":"task","working_directory":"/work","agent":{"harness_id":"other"}}`, ""},
		} {
			allowed, _, rejected := partitionInvalidToolCalls(prepared, []fantasy.ToolCallContent{{ToolName: "acp_spawn_agent", Input: tc.in}})
			if tc.wantErr != "" {
				require.Empty(t, allowed, tc.in)
				require.ErrorContains(t, rejected[0].Result.(fantasy.ToolResultOutputContentError).Error, tc.wantErr, tc.in)
			} else {
				require.Empty(t, rejected, tc.in)
				require.Len(t, allowed, 1)
			}
		}
	})

	t.Run("MalformedInputAndBuiltinGatingAndOverrides", func(t *testing.T) {
		t.Parallel()
		const cp = "concatenated JSON values"
		for _, tc := range []struct {
			name       string
			in         string
			want       malformedToolInput
			contains   []string
			notContain []string
		}{
			{"ConcatObjects", `{"path":"a"}{"path":"b"}`, malformedToolInput{Bytes: 24, SyntaxError: "invalid character '{' after top-level value", Offset: 13, ConcatenatedValues: 2}, []string{"24 bytes", "byte offset 13", "2 " + cp}, nil},
			{"WSObjects", `{"path":"a"} {"path":"b"} {}`, malformedToolInput{Bytes: 28, SyntaxError: "invalid character '{' after top-level value", Offset: 14, ConcatenatedValues: 3}, []string{"28 bytes", "byte offset 14", "3 " + cp}, nil},
			{"ConcatNonObj", `{"path":"a"}[1]`, malformedToolInput{Bytes: 15, SyntaxError: "invalid character '[' after top-level value", Offset: 13, ConcatenatedValues: 2}, []string{"15 bytes", "2 " + cp}, nil},
			{"TrailingGarbage", `{"path":"a"}x`, malformedToolInput{Bytes: 13, SyntaxError: "invalid character 'x' after top-level value", Offset: 13}, []string{"13 bytes", "byte offset 13"}, []string{cp}},
			{"TruncObj", `{"path":`, malformedToolInput{Bytes: 8, Truncated: true}, []string{"ended after 8 bytes"}, []string{"byte offset", cp}},
			{"TruncLit", `{"path":tru`, malformedToolInput{Bytes: 11, Truncated: true}, []string{"ended after 11 bytes"}, []string{"invalid character", cp}},
			{"TruncEsc", `{"path":"a\`, malformedToolInput{Bytes: 11, Truncated: true}, []string{"ended after 11 bytes"}, []string{"invalid character", cp}},
			{"Empty", ``, malformedToolInput{NoInput: true}, []string{"no input"}, []string{"bytes", cp}},
			{"WSOnly", " \n\t\r ", malformedToolInput{Bytes: 5, NoInput: true}, []string{"no input"}, []string{"bytes", cp}},
			{"NotJSON", `read the file`, malformedToolInput{Bytes: 13, SyntaxError: "invalid character 'r' looking for beginning of value", Offset: 1}, []string{"13 bytes", "byte offset 1)"}, []string{cp}},
		} {
			require.Equal(t, tc.want, inspectMalformedToolInput(tc.in), tc.name)
			allowed, _, rejected := partitionInvalidToolCalls(turnEnvironment{}, []fantasy.ToolCallContent{{ToolCallID: "c1", ToolName: "read_file", Input: tc.in}})
			require.Empty(t, allowed, tc.name)
			msg := rejected[0].Result.(fantasy.ToolResultOutputContentError).Error.Error()
			for _, w := range append(tc.contains, "placeholder") {
				require.Contains(t, msg, w, tc.name)
			}
			for _, bad := range tc.notContain {
				require.NotContains(t, msg, bad, tc.name)
			}
		}

		// Builtin gating & hook overrides.
		fetch := fetchToolStub()
		ambig := fantasy.ToolCallContent{ToolCallID: "amb", ToolName: "fetch", Input: `{"URL":"https://a","url":"https://b"}`}
		clean := fantasy.ToolCallContent{ToolCallID: "ok", ToolName: "fetch", Input: `{"url":"https://a"}`}
		builtinEnv := turnEnvironment{Tools: []fantasy.AgentTool{fetch}, BuiltinToolNames: map[string]bool{"fetch": true}}
		allowed, idxs, rejected := partitionInvalidToolCalls(builtinEnv, []fantasy.ToolCallContent{ambig, clean})
		require.Len(t, rejected, 1)
		require.Equal(t, []int{1}, idxs)
		require.Equal(t, "ok", allowed[0].ToolCallID)

		nonBuiltinEnv := turnEnvironment{Tools: []fantasy.AgentTool{fetch}}
		missing := fantasy.ToolCallContent{ToolName: "fetch", Input: `{}`}
		allowed, idxs, rejected = partitionInvalidToolCalls(nonBuiltinEnv, []fantasy.ToolCallContent{ambig, clean, missing})
		require.Empty(t, rejected)
		require.Equal(t, []int{0, 1, 2}, idxs)
		require.NoError(t, validateOverriddenToolInputs(nonBuiltinEnv, chathooks.PreToolUseExecutionResult{Allowed: []fantasy.ToolCallContent{missing}, Overrides: map[string]json.RawMessage{missing.ToolCallID: json.RawMessage(missing.Input)}}))

		for _, tc := range []struct{ in, wantErr string }{
			{`{"URL":"https://b"}`, `input key "URL" differs from schema property "url" only by case`},
			{`{}`, `missing properties: ["url"]`},
			{`{"url":1}`, `want "string"`},
			{`null`, `want "object"`},
			{`{"url":"https://b"}`, ""},
		} {
			over := chathooks.PreToolUseExecutionResult{
				Allowed:   []fantasy.ToolCallContent{{ToolCallID: "ov", ToolName: "fetch", Input: tc.in}},
				Overrides: map[string]json.RawMessage{"ov": json.RawMessage(tc.in)},
			}
			err := validateOverriddenToolInputs(builtinEnv, over)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "hook input override for tool fetch:")
				require.ErrorContains(t, err, tc.wantErr)
			}
			require.NoError(t, validateOverriddenToolInputs(builtinEnv, chathooks.PreToolUseExecutionResult{Allowed: over.Allowed}))
		}
	})
}

func TestBuiltinToolSchemasDescribeTheirInputs(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	user, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	prov := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "test-key")
	mc := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "gpt-4o-mini", AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, OrganizationID: org.ID}, func(p *database.InsertChatModelConfigParams) { p.Enabled = true })
	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: mc.ID, Title: "schemas", ClientType: database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{{Role: database.ChatMessageRoleUser, Content: mustMarshalText(t, "hi"), Visibility: database.ChatMessageVisibilityBoth, ModelConfigID: uuid.NullUUID{UUID: mc.ID, Valid: true}, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, ContentVersion: chatprompt.CurrentContentVersion}},
	})
	require.NoError(t, err)
	prepared, err := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{})).buildTurnEnvironment(ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
	require.NoError(t, err)
	t.Cleanup(prepared.Close)

	noInput := map[string]bool{"process_list": true, "stop_workspace": true, "list_subagent_models": true}
	var unvalidated []string
	require.NotEmpty(t, prepared.BuiltinToolNames)
	for _, tl := range prepared.Tools {
		info := tl.Info()
		if prepared.BuiltinToolNames[info.Name] && len(info.Parameters) == 0 && !noInput[info.Name] {
			unvalidated = append(unvalidated, info.Name)
		}
	}
	require.Empty(t, unvalidated)
}
