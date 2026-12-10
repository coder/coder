package toolschema_test

import (
	"context"
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/toolschema"
)

func TestValidateUnambiguous(t *testing.T) {
	t.Parallel()

	readFile := chattool.ReadFile(chattool.ReadFileOptions{})
	editFiles := chattool.EditFiles(chattool.EditFilesOptions{})
	createWS := chattool.CreateWorkspace(nil, uuid.Nil, uuid.Nil, chattool.CreateWorkspaceOptions{})
	type target struct {
		Path string `json:"path"`
	}
	type ffInput struct {
		Targets map[string]target `json:"targets"`
	}
	ffTool := fantasy.NewAgentTool("ff", "", func(context.Context, ffInput, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.ToolResponse{}, nil
	})

	for _, tt := range []struct {
		name    string
		tool    fantasy.AgentTool
		input   string
		wantErr string
	}{
		{"case beside canonical", readFile, `{"path":"/allowed","PATH":"/secret"}`, `input key "PATH" differs from schema property "path" only by case`},
		{"case alone", readFile, `{"PATH":"/secret"}`, `input key "PATH" differs from schema property "path" only by case`},
		{"repeated key", readFile, `{"path":"/allowed","path":"/secret"}`, `input repeats the key "path"`},
		{"array element", editFiles, `{"files":[{"path":"a","PATH":"b","edits":[{"old_text":"x","new_text":"y"}]}]}`, `input key "files[].PATH" differs from schema property "path" only by case`},
		{"nested array object", editFiles, `{"files":[{"path":"a","edits":[{"old_text":"x","NEW_TEXT":"y"}]}]}`, `input key "files[].edits[].NEW_TEXT" differs from schema property "new_text" only by case`},
		{"free-form map case", createWS, `{"template_id":"t","parameters":{"foo":"1","FOO":"2"}}`, ""},
		{"free-form map dup", createWS, `{"parameters":{"foo":"1","foo":"2"}}`, `input repeats the key "parameters.foo"`},
		{"free-form map value case", ffTool, `{"targets":{"first":{"PATH":"/secret"}}}`, `input key "targets.first.PATH" differs from schema property "path" only by case`},
		{"unknown key", readFile, `{"path":"/allowed","xyzzy":"b"}`, ""},
		{"exact keys", editFiles, `{"files":[{"path":"a","edits":[{"old_text":"x","new_text":"y","replace_all":true}]}]}`, ""},
		{"malformed", readFile, `{"path":`, ""},
		{"empty", readFile, ``, ""},
	} {
		err := toolschema.ValidateUnambiguous(tt.tool.Info().Parameters, []byte(tt.input))
		if tt.wantErr == "" {
			require.NoError(t, err, tt.name)
		} else {
			require.ErrorContains(t, err, tt.wantErr, tt.name)
		}
	}

	// Pin Go's case-insensitive JSON decoding that this validator guards against.
	var args chattool.ReadFileArgs
	require.NoError(t, json.Unmarshal([]byte(`{"PATH":"/secret"}`), &args))
	require.Equal(t, "/secret", args.Path)
	require.NoError(t, json.Unmarshal([]byte(`{"path":"/allowed","PATH":"/secret"}`), &args))
	require.Equal(t, "/secret", args.Path)
}

func TestValidateUnambiguousComposedSchemas(t *testing.T) {
	t.Parallel()

	pathObj := map[string]any{"properties": map[string]any{"path": map[string]any{"type": "string"}}}
	sessObj := map[string]any{"properties": map[string]any{"session_id": map[string]any{"type": "string"}}}
	for _, kw := range []string{"anyOf", "oneOf", "allOf"} {
		t.Run(kw, func(t *testing.T) {
			t.Parallel()
			props := map[string]any{
				"target": map[string]any{
					"properties": map[string]any{"common": pathObj},
					kw: []any{
						map[string]any{"type": "null"},
						map[string]any{"properties": map[string]any{
							"path": map[string]any{"type": "string"}, "label": map[string]any{"type": "string"},
							"options": pathObj, "targets": map[string]any{"properties": map[string]any{"*": pathObj}},
						}},
						map[string]any{kw: []any{
							map[string]any{"properties": map[string]any{"session_id": map[string]any{"type": "string"}, "LABEL": map[string]any{"type": "string"}, "options": sessObj}},
							map[string]any{"type": "array", "items": map[string]any{kw: []any{pathObj, sessObj}}},
						}},
					},
				},
			}
			for _, tt := range []struct{ input, wantErr string }{
				{`{"target":{"PATH":"s"}}`, `input key "target.PATH" differs from schema property "path" only by case`},
				{`{"target":{"SESSION_ID":"s"}}`, `input key "target.SESSION_ID" differs from schema property "session_id" only by case`},
				{`{"target":{"common":{"PATH":"s"}}}`, `input key "target.common.PATH" differs from schema property "path" only by case`},
				{`{"target":{"options":{"PATH":"s"}}}`, `input key "target.options.PATH" differs from schema property "path" only by case`},
				{`{"target":{"options":{"SESSION_ID":"s"}}}`, `input key "target.options.SESSION_ID" differs from schema property "session_id" only by case`},
				{`{"target":[{"PATH":"s"}]}`, `input key "target[].PATH" differs from schema property "path" only by case`},
				{`{"target":[{"SESSION_ID":"s"}]}`, `input key "target[].SESSION_ID" differs from schema property "session_id" only by case`},
				{`{"target":{"targets":{"first":{"PATH":"s"}}}}`, `input key "target.targets.first.PATH" differs from schema property "path" only by case`},
				{`{"target":{"options":{"path":"a","path":"b"}}}`, `input repeats the key "target.options.path"`},
				{`{"target":{"label":"a"}}`, `input key "target.label" differs from schema property "LABEL" only by case`},
				{`{"target":{"LABEL":"b"}}`, `input key "target.LABEL" differs from schema property "label" only by case`},
				{`{"target":{"label":"a","LABEL":"b"}}`, `input key "target.label" differs from schema property "LABEL" only by case`},
				{`{"target":{"LABEL":"b","label":"a"}}`, `input key "target.LABEL" differs from schema property "label" only by case`},
				{`{"target":{"path":"a","session_id":"b","options":{"path":"a","session_id":"b"}}}`, ""},
				{`{"target":{"other":"value"}}`, ""},
				{`{"target":{"targets":{"first":{"path":"a"},"FIRST":{"path":"b"}}}}`, ""},
				{`{"target":null}`, ""},
			} {
				err := toolschema.ValidateUnambiguous(props, []byte(tt.input))
				if tt.wantErr == "" {
					require.NoError(t, err, tt.input)
				} else {
					require.EqualError(t, err, tt.wantErr, tt.input)
				}
			}
		})
	}
}
