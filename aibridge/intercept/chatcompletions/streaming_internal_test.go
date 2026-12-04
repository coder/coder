package chatcompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"syscall"
	"testing"

	"github.com/google/uuid"
	"github.com/openai/openai-go/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"
	"go.opentelemetry.io/otel"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/aibridge/credential"
	aibheaders "github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/mcp"
	"github.com/coder/coder/v2/aibridge/recorder"
)

func TestStreamProcessorUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                 string
		chunks               []string
		wantPromptTokens     int64
		wantCompletionTokens int64
		wantTotalTokens      int64
		wantServiceTier      string
		wantModel            string
	}{
		{
			name: "cumulative snapshots with trailing usage-less chunk",
			chunks: []string{
				`{"id":"chatcmpl-cumulative","choices":[{"index":0,"delta":{"content":"one"}}],"usage":{"prompt_tokens":6000,"completion_tokens":10,"total_tokens":6010}}`,
				`{"id":"chatcmpl-cumulative","choices":[{"index":0,"delta":{"content":" two"}}],"usage":{"prompt_tokens":6000,"completion_tokens":20,"total_tokens":6020}}`,
				`{"id":"chatcmpl-cumulative","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":6000,"completion_tokens":30,"total_tokens":6030}}`,
				`{"id":"chatcmpl-cumulative","choices":[]}`,
			},
			wantPromptTokens:     6000,
			wantCompletionTokens: 30,
			wantTotalTokens:      6030,
		},
		{
			name: "usage only on final chunk",
			chunks: []string{
				`{"id":"chatcmpl-final","choices":[{"index":0,"delta":{"content":"one"}}]}`,
				`{"id":"chatcmpl-final","choices":[{"index":0,"delta":{"content":" two"}}]}`,
				`{"id":"chatcmpl-final","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":6000,"completion_tokens":30,"total_tokens":6030}}`,
			},
			wantPromptTokens:     6000,
			wantCompletionTokens: 30,
			wantTotalTokens:      6030,
		},
		{
			name: "service tier retained from earlier chunk",
			chunks: []string{
				`{"id":"chatcmpl-tier","service_tier":"priority","choices":[{"index":0,"delta":{"content":"one"}}]}`,
				`{"id":"chatcmpl-tier","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":6000,"completion_tokens":30,"total_tokens":6030}}`,
			},
			wantPromptTokens:     6000,
			wantCompletionTokens: 30,
			wantTotalTokens:      6030,
			wantServiceTier:      "priority",
		},
		{
			name: "model reported by the provider",
			chunks: []string{
				`{"id":"chatcmpl-model","model":"provider-model","choices":[{"index":0,"delta":{"content":"one"}}]}`,
				`{"id":"chatcmpl-model","model":"provider-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":6000,"completion_tokens":30,"total_tokens":6030}}`,
			},
			wantPromptTokens:     6000,
			wantCompletionTokens: 30,
			wantTotalTokens:      6030,
			wantModel:            "provider-model",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: false}).Leveled(slog.LevelDebug)
			interceptor := NewStreamingInterceptor(uuid.New(), nil, intercept.Config{}, nil, nil, otel.Tracer("test"))
			processor := newStreamProcessor(t.Context(), logger, nil)

			var relayed []byte
			for _, rawChunk := range tt.chunks {
				var chunk openai.ChatCompletionChunk
				require.NoError(t, json.Unmarshal([]byte(rawChunk), &chunk))
				require.True(t, processor.process(chunk))
				if chunk.JSON.Usage.Valid() {
					var err error
					relayed, err = interceptor.marshalChunk(&chunk, interceptor.ID(), processor, openai.CompletionUsage{})
					require.NoError(t, err)
				}
			}

			var payload struct {
				Usage openai.CompletionUsage `json:"usage"`
			}
			relayed = bytes.TrimSuffix(bytes.TrimPrefix(relayed, []byte("data: ")), []byte("\n\n"))
			require.NoError(t, json.Unmarshal(relayed, &payload))
			assert.Equal(t, tt.wantPromptTokens, payload.Usage.PromptTokens)
			assert.Equal(t, tt.wantCompletionTokens, payload.Usage.CompletionTokens)
			assert.Equal(t, tt.wantTotalTokens, payload.Usage.TotalTokens)

			usage := processor.lastUsage
			assert.Equal(t, tt.wantPromptTokens, usage.PromptTokens)
			assert.Equal(t, tt.wantCompletionTokens, usage.CompletionTokens)
			assert.Equal(t, tt.wantTotalTokens, usage.TotalTokens)
			assert.Equal(t, tt.wantServiceTier, processor.serviceTier)
			assert.Equal(t, tt.wantModel, processor.getModel())
		})
	}
}

func TestStreamProcessorToolCallIndices(t *testing.T) {
	t.Parallel()

	type toolCall struct {
		ID   string
		Name string
		Args string
	}

	tests := []struct {
		name   string
		chunks []string
		want   []toolCall
	}{
		{
			name: "index-less whole calls",
			chunks: []string{
				`{"id":"chatcmpl-whole","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]}}]}`,
				`{"id":"chatcmpl-whole","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_2","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}}]}}]}`,
				`{"id":"chatcmpl-whole","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_3","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Lima\"}"}}]}}]}`,
				`{"id":"chatcmpl-whole","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "get_weather", Args: `{"city":"Paris"}`},
				{ID: "call_2", Name: "get_weather", Args: `{"city":"Tokyo"}`},
				{ID: "call_3", Name: "get_weather", Args: `{"city":"Lima"}`},
			},
		},
		{
			name: "two index-less calls in one delta",
			chunks: []string{
				`{"id":"chatcmpl-pair","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}},{"id":"call_2","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b\"}"}}]}}]}`,
				`{"id":"chatcmpl-pair","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "read_file", Args: `{"path":"a"}`},
				{ID: "call_2", Name: "read_file", Args: `{"path":"b"}`},
			},
		},
		{
			name: "index-less whole calls with empty ids",
			chunks: []string{
				`{"id":"chatcmpl-empty-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]}}]}`,
				`{"id":"chatcmpl-empty-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}}]}}]}`,
				`{"id":"chatcmpl-empty-id","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			},
			want: []toolCall{
				{Name: "get_weather", Args: `{"city":"Paris"}`},
				{Name: "get_weather", Args: `{"city":"Tokyo"}`},
			},
		},
		{
			name: "index-less fragments after an opener",
			chunks: []string{
				`{"id":"chatcmpl-frag","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
				`{"id":"chatcmpl-frag","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"th\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-frag","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "read_file", Args: `{"path":"a"}`},
			},
		},
		{
			name: "index-less fragments repeating the id",
			chunks: []string{
				`{"id":"chatcmpl-repeat","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
				`{"id":"chatcmpl-repeat","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","function":{"arguments":"th\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-repeat","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "read_file", Args: `{"path":"a"}`},
			},
		},
		{
			name: "index-less fragments after an indexed opener",
			chunks: []string{
				`{"id":"chatcmpl-indexed-opener","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
				`{"id":"chatcmpl-indexed-opener","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"th\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-indexed-opener","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "read_file", Args: `{"path":"a"}`},
			},
		},
		{
			name: "different id while the latest arguments are incomplete",
			chunks: []string{
				`{"id":"chatcmpl-new-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-new-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_2","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-new-id","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"{\"path\":\"b\"}"}}]}}]}`,
				`{"id":"chatcmpl-new-id","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "read_file"},
				{ID: "call_2", Name: "read_file", Args: `{"path":"b"}`},
			},
		},
		{
			name: "index-less empty-id call after revisiting an indexed call",
			chunks: []string{
				`{"id":"chatcmpl-revisit","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"f0","arguments":"{\"a\":"}}]}}]}`,
				`{"id":"chatcmpl-revisit","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"f1","arguments":"{\"b\":1}"}}]}}]}`,
				`{"id":"chatcmpl-revisit","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
				`{"id":"chatcmpl-revisit","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"name":"f2","arguments":"{\"c\":2}"}}]}}]}`,
				`{"id":"chatcmpl-revisit","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_a", Name: "f0", Args: `{"a":1}`},
				{ID: "call_b", Name: "f1", Args: `{"b":1}`},
				{Name: "f2", Args: `{"c":2}`},
			},
		},
		{
			name: "index-less same-id fragment after revisiting an indexed call",
			chunks: []string{
				`{"id":"chatcmpl-revisit-id","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"f0","arguments":"{\"a\":"}}]}}]}`,
				`{"id":"chatcmpl-revisit-id","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"f1","arguments":"{\"b\":1}"}}]}}]}`,
				`{"id":"chatcmpl-revisit-id","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1"}}]}}]}`,
				`{"id":"chatcmpl-revisit-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"}"}}]}}]}`,
				`{"id":"chatcmpl-revisit-id","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_a", Name: "f0", Args: `{"a":1}`},
				{ID: "call_b", Name: "f1", Args: `{"b":1}`},
			},
		},
		{
			name: "index-less call after a negative index",
			chunks: []string{
				`{"id":"chatcmpl-negative-next","choices":[{"index":0,"delta":{"tool_calls":[{"index":-1,"id":"call_1","function":{"name":"f1","arguments":"{\"x\":1}"}}]}}]}`,
				`{"id":"chatcmpl-negative-next","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"name":"f2","arguments":"{\"y\":2}"}}]}}]}`,
				`{"id":"chatcmpl-negative-next","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "f1", Args: `{"x":1}`},
				{Name: "f2", Args: `{"y":2}`},
			},
		},
		{
			name: "empty indexed delta does not move the latest call",
			chunks: []string{
				`{"id":"chatcmpl-empty-delta","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"a","arguments":"{\"x\":"}}]}}]}`,
				`{"id":"chatcmpl-empty-delta","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"b","arguments":"{\"y\":"}}]}}]}`,
				`{"id":"chatcmpl-empty-delta","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":""}}]}}]}`,
				`{"id":"chatcmpl-empty-delta","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"2}"}}]}}]}`,
				`{"id":"chatcmpl-empty-delta","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_a", Name: "a", Args: `{"x":`},
				{ID: "call_b", Name: "b", Args: `{"y":2}`},
			},
		},
		{
			name: "nameless delta with a different id continues the latest call",
			chunks: []string{
				`{"id":"chatcmpl-nameless-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
				`{"id":"chatcmpl-nameless-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"frag1","function":{"arguments":"\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-nameless-id","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "frag1", Name: "read_file", Args: `{"path":"a"}`},
			},
		},
		{
			name: "nameless delta after a complete call continues it",
			chunks: []string{
				`{"id":"chatcmpl-nameless-complete","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-nameless-complete","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":" "}}]}}]}`,
				`{"id":"chatcmpl-nameless-complete","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "read_file", Args: `{"path":"a"} `},
			},
		},
		{
			name: "named delta with the same id continues a nameless opener",
			chunks: []string{
				`{"id":"chatcmpl-named-same-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"arguments":"{\"path\":"}}]}}]}`,
				`{"id":"chatcmpl-named-same-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","function":{"name":"read_file","arguments":"\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-named-same-id","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Name: "read_file", Args: `{"path":"a"}`},
			},
		},
		{
			name: "named empty-id delta after a nameless opener starts a new call",
			chunks: []string{
				`{"id":"chatcmpl-named-empty-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"arguments":"{\"path\":"}}]}}]}`,
				`{"id":"chatcmpl-named-empty-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"","function":{"name":"read_file","arguments":"\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-named-empty-id","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1", Args: `{"path":`},
				{Name: "read_file", Args: `"a"}`},
			},
		},
		{
			name: "nameless deltas route to their call by id",
			chunks: []string{
				`{"id":"chatcmpl-by-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-by-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-by-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","function":{"arguments":"{\"path\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-by-id","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_b","function":{"arguments":"{\"path\":\"b\"}"}}]}}]}`,
				`{"id":"chatcmpl-by-id","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_a", Name: "read_file", Args: `{"path":"a"}`},
				{ID: "call_b", Name: "read_file", Args: `{"path":"b"}`},
			},
		},
		{
			name: "named id-less calls with empty arguments stay separate",
			chunks: []string{
				`{"id":"chatcmpl-empty-args","choices":[{"index":0,"delta":{"tool_calls":[{"type":"function","function":{"name":"list_workspaces","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-empty-args","choices":[{"index":0,"delta":{"tool_calls":[{"type":"function","function":{"name":"list_templates","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-empty-args","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{Name: "list_workspaces"},
				{Name: "list_templates"},
			},
		},
		{
			// PROSE: pins the documented limit: ID-less fragments that repeat the
			// name on every chunk split into separate calls (never observed).
			name: "id-less fragments repeating the name split",
			chunks: []string{
				`{"id":"chatcmpl-repeat-name","choices":[{"index":0,"delta":{"tool_calls":[{"type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
				`{"id":"chatcmpl-repeat-name","choices":[{"index":0,"delta":{"tool_calls":[{"type":"function","function":{"name":"read_file","arguments":"\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-repeat-name","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{Name: "read_file", Args: `{"path":`},
				{Name: "read_file", Args: `"a"}`},
			},
		},
		{
			name: "id-only delta for a lower slot does not move the latest call",
			chunks: []string{
				`{"id":"chatcmpl-id-only-lower","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_a","type":"function","function":{"name":"list_files","arguments":"{\"path\":"}}]}}]}`,
				`{"id":"chatcmpl-id-only-lower","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"arguments":""}}]}}]}`,
				`{"id":"chatcmpl-id-only-lower","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-id-only-lower","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_b"},
				{ID: "call_a", Name: "list_files", Args: `{"path":"a"}`},
			},
		},
		{
			name: "id-only delta for a higher slot does not move the latest call",
			chunks: []string{
				`{"id":"chatcmpl-id-only-higher","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"list_files","arguments":"{\"path\":"}}]}}]}`,
				`{"id":"chatcmpl-id-only-higher","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"arguments":""}}]}}]}`,
				`{"id":"chatcmpl-id-only-higher","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-id-only-higher","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_a", Name: "list_files", Args: `{"path":"a"}`},
				{ID: "call_b"},
			},
		},
		{
			name: "nameless delta after an id-only first delta gets a new slot",
			chunks: []string{
				`{"id":"chatcmpl-id-only-first","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_1","type":"function","function":{"arguments":""}}]}}]}`,
				`{"id":"chatcmpl-id-only-first","choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"{\"path\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-id-only-first","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			want: []toolCall{
				{ID: "call_1"},
				{Args: `{"path":"a"}`},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: false}).Leveled(slog.LevelDebug)
			interceptor := NewStreamingInterceptor(uuid.New(), nil, intercept.Config{}, nil, nil, otel.Tracer("test"))
			processor := newStreamProcessor(t.Context(), logger, func(string) *mcp.Tool { return nil })

			for _, rawChunk := range tt.chunks {
				var chunk openai.ChatCompletionChunk
				require.NoError(t, json.Unmarshal([]byte(rawChunk), &chunk))
				require.True(t, processor.process(chunk))

				relayed, err := interceptor.marshalChunk(&chunk, interceptor.ID(), processor, openai.CompletionUsage{})
				require.NoError(t, err)
				wantRelayed, err := sjson.Set(rawChunk, "id", interceptor.ID().String())
				require.NoError(t, err)
				assert.Equal(t, "data: "+wantRelayed+"\n\n", string(relayed))
			}

			var got []toolCall
			for _, tc := range processor.recordedToolCalls() {
				got = append(got, toolCall{ID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments})
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestStreamingInterceptionRecordsClientToolCalls(t *testing.T) {
	t.Parallel()

	type toolUsage struct {
		ID   string
		Name string
		Args recorder.ToolArgs
	}

	tests := []struct {
		name   string
		chunks []string
		want   []toolUsage
	}{
		{
			name: "indexed parallel calls",
			chunks: []string{
				`{"id":"chatcmpl-parallel","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-parallel","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-parallel","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
				`{"id":"chatcmpl-parallel","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"path\":\"b\"}"}}]}}]}`,
				`{"id":"chatcmpl-parallel","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":2,"id":"call_3","type":"function","function":{"name":"list_files","arguments":"{}"}}]}}]}`,
				`{"id":"chatcmpl-parallel","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			},
			want: []toolUsage{
				{ID: "call_1", Name: "read_file", Args: map[string]any{"path": "a"}},
				{ID: "call_2", Name: "read_file", Args: map[string]any{"path": "b"}},
				{ID: "call_3", Name: "list_files", Args: map[string]any{}},
			},
		},
		{
			name: "indices starting at 1",
			chunks: []string{
				`{"id":"chatcmpl-offset","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":1,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-offset","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":2,"id":"call_2","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b\"}"}}]}}]}`,
				`{"id":"chatcmpl-offset","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			},
			want: []toolUsage{
				{ID: "call_1", Name: "read_file", Args: map[string]any{"path": "a"}},
				{ID: "call_2", Name: "read_file", Args: map[string]any{"path": "b"}},
			},
		},
		{
			name: "negative index",
			chunks: []string{
				`{"id":"chatcmpl-negative","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":-1,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-negative","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			},
			want: []toolUsage{
				{ID: "call_1", Name: "read_file", Args: map[string]any{"path": "a"}},
			},
		},
		{
			// Mid-call interruption policy: every accumulated call is
			// recorded, and a call cut off mid-arguments gets nil args.
			name: "stream interrupted mid-call",
			chunks: []string{
				`{"id":"chatcmpl-interrupted","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
				`{"id":"chatcmpl-interrupted","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
			},
			want: []toolUsage{
				{ID: "call_1", Name: "read_file", Args: map[string]any{"path": "a"}},
				{ID: "call_2", Name: "read_file", Args: nil},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, chunk := range tt.chunks {
					_, _ = w.Write([]byte("data: " + chunk + "\n\n"))
				}
			}))
			t.Cleanup(upstream.Close)

			req := &ChatCompletionNewParamsWrapper{
				ChatCompletionNewParams: openai.ChatCompletionNewParams{
					Model: "gpt-4",
					Messages: []openai.ChatCompletionMessageParamUnion{
						openai.UserMessage("hello"),
					},
				},
				Stream: true,
			}
			httpReq := httptest.NewRequest(http.MethodPost, "/chat/completions", nil)
			interceptor := NewStreamingInterceptor(
				uuid.New(),
				req,
				intercept.Config{BaseURL: upstream.URL},
				credential.BYOK{Secret: "test-key", Header: aibheaders.AuthHeaderAuthorization},
				httpReq.Header,
				otel.Tracer("test"),
			)
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: false}).Leveled(slog.LevelDebug)
			rec := &testutil.MockRecorder{}
			interceptor.Setup(logger, rec, nil)

			require.NoError(t, interceptor.ProcessRequest(httptest.NewRecorder(), httpReq))

			var got []toolUsage
			for _, usage := range rec.RecordedToolUsages() {
				assert.False(t, usage.Injected)
				got = append(got, toolUsage{ID: usage.ToolCallID, Name: usage.Tool, Args: usage.Args})
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestStreamingInterceptionSkipsToolCallsAfterClientDisconnect verifies that a
// client disconnect on the first downstream write, before the tool call
// completes, records no tool usage.
func TestStreamingInterceptionSkipsToolCallsAfterClientDisconnect(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	disconnected := make(chan struct{})
	var disconnectOnce sync.Once
	disconnect := func() {
		disconnectOnce.Do(func() {
			cancel()
			close(disconnected)
		})
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"id":"chatcmpl-disconnect","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":""}}]}}]}` + "\n\n"))
		w.(http.Flusher).Flush()

		select {
		case <-disconnected:
		case <-r.Context().Done():
		}
		_, _ = w.Write([]byte(`data: {"id":"chatcmpl-disconnect","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a\"}"}}]}}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"id":"chatcmpl-disconnect","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(upstream.Close)

	req := &ChatCompletionNewParamsWrapper{
		ChatCompletionNewParams: openai.ChatCompletionNewParams{
			Model: "gpt-4",
			Messages: []openai.ChatCompletionMessageParamUnion{
				openai.UserMessage("hello"),
			},
		},
		Stream: true,
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/chat/completions", nil).WithContext(ctx)
	interceptor := NewStreamingInterceptor(
		uuid.New(),
		req,
		intercept.Config{BaseURL: upstream.URL},
		credential.BYOK{Secret: "test-key", Header: aibheaders.AuthHeaderAuthorization},
		httpReq.Header,
		otel.Tracer("test"),
	)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: false}).Leveled(slog.LevelDebug)
	rec := &testutil.MockRecorder{}
	interceptor.Setup(logger, rec, nil)

	_ = interceptor.ProcessRequest(&disconnectingWriter{header: http.Header{}, disconnect: disconnect}, httpReq)

	assert.Empty(t, rec.RecordedToolUsages())
}

type disconnectingWriter struct {
	header     http.Header
	disconnect func()
}

func (w *disconnectingWriter) Header() http.Header { return w.header }

func (*disconnectingWriter) WriteHeader(int) {}

func (w *disconnectingWriter) Write([]byte) (int, error) {
	w.disconnect()
	return 0, syscall.EPIPE
}

func (*disconnectingWriter) Flush() {}

func TestStreamingInterceptionRecordsLatestUsageWithZeroCompletionTokens(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-zero-completion\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"one\"}}],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":0,\"total_tokens\":40,\"prompt_tokens_details\":{\"cached_tokens\":5,\"cache_write_tokens\":3}}}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-zero-completion\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":0,\"total_tokens\":50,\"prompt_tokens_details\":{\"cached_tokens\":10,\"cache_write_tokens\":5}}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(upstream.Close)

	req := &ChatCompletionNewParamsWrapper{
		ChatCompletionNewParams: openai.ChatCompletionNewParams{
			Model: "gpt-4",
			Messages: []openai.ChatCompletionMessageParamUnion{
				openai.UserMessage("hello"),
			},
		},
		Stream: true,
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/chat/completions", nil)
	interceptor := NewStreamingInterceptor(
		uuid.New(),
		req,
		intercept.Config{BaseURL: upstream.URL},
		credential.BYOK{Secret: "test-key", Header: aibheaders.AuthHeaderAuthorization},
		httpReq.Header,
		otel.Tracer("test"),
	)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: false}).Leveled(slog.LevelDebug)
	rec := &testutil.MockRecorder{}
	interceptor.Setup(logger, rec, nil)

	w := httptest.NewRecorder()
	require.NoError(t, interceptor.ProcessRequest(w, httpReq))

	usages := rec.RecordedTokenUsages()
	require.Len(t, usages, 1)
	require.Equal(t, &recorder.TokenUsageRecord{
		InterceptionID:        interceptor.ID().String(),
		MsgID:                 "chatcmpl-zero-completion",
		Input:                 35,
		Output:                0,
		CacheReadInputTokens:  10,
		CacheWriteInputTokens: 5,
		CreatedAt:             usages[0].CreatedAt,
		ExtraTokenTypes: map[string]int64{
			"prompt_audio":                   0,
			"completion_accepted_prediction": 0,
			"completion_rejected_prediction": 0,
			"completion_audio":               0,
			"completion_reasoning":           0,
		},
	}, usages[0])
}

// Test that when the upstream provider returns an error before streaming starts,
// the error status code and body are correctly relayed to the client.
func TestStreamingInterception_RelaysUpstreamErrorToClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		statusCode     int
		responseBody   string
		expectedErrStr string
		expectedBody   string
	}{
		{
			name:           "bad request error",
			statusCode:     http.StatusBadRequest,
			responseBody:   `{"error":{"message":"Invalid request","type":"invalid_request_error","code":"invalid_request"}}`,
			expectedErrStr: "Invalid request",
			expectedBody:   "invalid_request",
		},
		{
			name:           "rate limit error",
			statusCode:     http.StatusTooManyRequests,
			responseBody:   `{"error":{"message":"Rate limit exceeded","type":"rate_limit_error","code":"rate_limit_exceeded"}}`,
			expectedErrStr: "Rate limit exceeded",
			expectedBody:   "rate_limit",
		},
		{
			name:           "internal server error",
			statusCode:     http.StatusInternalServerError,
			responseBody:   `{"error":{"message":"Internal server error","type":"server_error","code":"internal_error"}}`,
			expectedErrStr: "Internal server error",
			expectedBody:   "server_error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup a mock server that returns an error immediately (before any streaming)
			mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("x-should-retry", "false")
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.responseBody))
			}))
			t.Cleanup(mockServer.Close)

			// Create interceptor with mock server URL
			cfg := intercept.Config{
				BaseURL: mockServer.URL,
			}
			cred := credential.BYOK{Secret: "test-key", Header: aibheaders.AuthHeaderAuthorization}

			req := &ChatCompletionNewParamsWrapper{
				ChatCompletionNewParams: openai.ChatCompletionNewParams{
					Model: "gpt-4",
					Messages: []openai.ChatCompletionMessageParamUnion{
						openai.UserMessage("hello"),
					},
				},
				Stream: true,
			}

			// Create test request
			w := httptest.NewRecorder()
			httpReq := httptest.NewRequest(http.MethodPost, "/chat/completions", nil)

			tracer := otel.Tracer("test")
			interceptor := NewStreamingInterceptor(uuid.New(), req, cfg, cred, httpReq.Header, tracer)

			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: false}).Leveled(slog.LevelDebug)
			interceptor.Setup(logger, &testutil.MockRecorder{}, nil)

			// Process the request
			err := interceptor.ProcessRequest(w, httpReq)

			// Verify error was returned
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.expectedErrStr)

			// Verify status code was written to response
			assert.Equal(t, tc.statusCode, w.Code, "expected status code to be relayed to client")

			// Verify error body contains expected error info
			body := w.Body.String()
			assert.Contains(t, body, tc.expectedBody, "expected error type in response body")
		})
	}
}
