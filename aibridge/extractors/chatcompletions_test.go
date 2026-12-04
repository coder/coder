package extractors_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/aibridge/extractors"
	"github.com/coder/coder/v2/aibridge/recorder"
)

func TestChatCompletionsExtractRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		body           string
		wantErr        string
		wantModel      string
		wantToolCallID *string
	}{
		{
			name:           "ToolResult",
			body:           `{"model":"gpt-test","stream":true,"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"}]}`,
			wantModel:      "gpt-test",
			wantToolCallID: new("call_1"),
		},
		{
			name:      "NoMessages",
			body:      `{"model":"gpt-test","messages":[]}`,
			wantErr:   "read last user prompt",
			wantModel: "gpt-test",
		},
		{
			name:    "InvalidBody",
			body:    `not JSON`,
			wantErr: "parse chat completions request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := extractors.NewChatCompletions()
			start := &recorder.InterceptionRecord{}
			err := e.ExtractRequest([]byte(tc.body), start)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantModel, start.Model)
			require.Equal(t, tc.wantToolCallID, start.CorrelatingToolCallID)
		})
	}
}
