package chattest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/testutil"
)

func helloCall() fantasy.Call {
	return fantasy.Call{Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}}}
}

func newAnthropicModel(t *testing.T, url string) fantasy.LanguageModel {
	t.Helper()
	c, err := fantasyanthropic.New(fantasyanthropic.WithAPIKey("k"), fantasyanthropic.WithBaseURL(url))
	require.NoError(t, err)
	m, err := c.LanguageModel(context.Background(), "claude-3-opus-20240229")
	require.NoError(t, err)
	return m
}

func newOpenAIModel(t *testing.T, url string, responses bool) fantasy.LanguageModel {
	t.Helper()
	opts := []fantasyopenai.Option{fantasyopenai.WithAPIKey("k"), fantasyopenai.WithBaseURL(url)}
	if responses {
		opts = append(opts, fantasyopenai.WithUseResponsesAPI())
	}
	c, err := fantasyopenai.New(opts...)
	require.NoError(t, err)
	m, err := c.LanguageModel(context.Background(), "gpt-4")
	require.NoError(t, err)
	return m
}

func TestAnthropicFakeServer(t *testing.T) {
	t.Parallel()

	t.Run("StreamingAndCacheUsage", func(t *testing.T) {
		t.Parallel()
		url := chattest.NewAnthropic(t, func(*chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{
				InputTokens: 200, OutputTokens: 75, CacheCreationInputTokens: 30, CacheReadInputTokens: 150,
			}, "Hello", " world", "!")...)
		})
		stream, err := newAnthropicModel(t, url).Stream(context.Background(), helloCall())
		require.NoError(t, err)
		var deltas []string
		var finish fantasy.StreamPart
		for p := range stream {
			switch p.Type {
			case fantasy.StreamPartTypeTextDelta:
				deltas = append(deltas, p.Delta)
			case fantasy.StreamPartTypeFinish:
				finish = p
			}
		}
		require.Equal(t, []string{"Hello", " world", "!"}, deltas)
		require.Equal(t, fantasy.Usage{InputTokens: 200, OutputTokens: 75, TotalTokens: 455, CacheCreationTokens: 30, CacheReadTokens: 150}, finish.Usage)
	})

	t.Run("ToolCalls", func(t *testing.T) {
		t.Parallel()
		var reqs, calls atomic.Int32
		url := chattest.NewAnthropic(t, func(*chattest.AnthropicRequest) chattest.AnthropicResponse {
			if reqs.Add(1) == 1 {
				return chattest.AnthropicStreamingResponse(chattest.AnthropicToolCallChunks("get_weather", `{"location":"San Francisco"}`)...)
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("72F")...)
		})
		type weatherIn struct {
			Location string `json:"location"`
		}
		tool := fantasy.NewAgentTool("get_weather", "Get weather", func(_ context.Context, in weatherIn, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			calls.Add(1)
			require.Equal(t, "San Francisco", in.Location)
			return fantasy.NewTextResponse("72F"), nil
		})
		res, err := fantasy.NewAgent(newAnthropicModel(t, url), fantasy.WithTools(tool)).Stream(context.Background(), fantasy.AgentStreamCall{Prompt: "SF?"})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, int32(1), calls.Load())
		require.GreaterOrEqual(t, reqs.Load(), int32(2))
	})

	t.Run("NonStreamingAndMismatches", func(t *testing.T) {
		t.Parallel()
		nonStreamURL := chattest.NewAnthropic(t, func(*chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicNonStreamingResponse("Response text")
		})
		resp, err := newAnthropicModel(t, nonStreamURL).Generate(context.Background(), helloCall())
		require.NoError(t, err)
		require.NotNil(t, resp)

		stream, err := newAnthropicModel(t, nonStreamURL).Stream(context.Background(), helloCall())
		require.NoError(t, err)
		var streamErr error
		for p := range stream {
			if p.Type == fantasy.StreamPartTypeError {
				streamErr = p.Error
			}
		}
		require.ErrorContains(t, streamErr, "500 Internal Server Error")

		streamURL := chattest.NewAnthropic(t, func(*chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("wrong")...)
		})
		_, err = newAnthropicModel(t, streamURL).Generate(context.Background(), helloCall())
		require.ErrorContains(t, err, "500 Internal Server Error")
	})
}

func TestOpenAIFakeServer(t *testing.T) {
	t.Parallel()

	for _, responses := range []bool{false, true} {
		name := "Completions"
		if responses {
			name = "Responses"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("First response")
				}
				return chattest.OpenAIStreamingResponse(append(chattest.OpenAITextChunks("Hello", "Hi"), chattest.OpenAITextChunks("!", "!")...)...)
			})
			m := newOpenAIModel(t, url, responses)

			resp, err := m.Generate(context.Background(), helloCall())
			require.NoError(t, err)
			require.Equal(t, "First response", resp.Content.Text())

			stream, err := m.Stream(context.Background(), helloCall())
			require.NoError(t, err)
			var deltas []string
			for p := range stream {
				require.NotEqual(t, fantasy.StreamPartTypeError, p.Type, "stream error: %v", p.Error)
				if p.Type == fantasy.StreamPartTypeTextDelta {
					deltas = append(deltas, p.Delta)
				}
			}
			require.Equal(t, []string{"Hello", "Hi", "!", "!"}, deltas)

			var reqs, calls atomic.Int32
			tURL := chattest.NewOpenAI(t, func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
				if reqs.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("get_weather", `{"location":"San Francisco"}`))
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("72F")...)
			})
			type weatherIn struct {
				Location string `json:"location"`
			}
			tool := fantasy.NewAgentTool("get_weather", "Get weather", func(_ context.Context, in weatherIn, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				calls.Add(1)
				require.Equal(t, "San Francisco", in.Location)
				return fantasy.NewTextResponse("72F"), nil
			})
			res, err := fantasy.NewAgent(newOpenAIModel(t, tURL, responses), fantasy.WithTools(tool)).Stream(context.Background(), fantasy.AgentStreamCall{Prompt: "SF?"})
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, int32(1), calls.Load())

			// Non-streaming request getting streaming response.
			sURL := chattest.NewOpenAI(t, func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("wrong")...)
			})
			_, err = newOpenAIModel(t, sURL, responses).Generate(context.Background(), helloCall())
			require.ErrorContains(t, err, "streaming response for non-streaming request")
		})
	}

	t.Run("StreamingMismatchReturnsErrorPart", func(t *testing.T) {
		t.Parallel()
		url := chattest.NewOpenAI(t, func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			return chattest.OpenAINonStreamingResponse("wrong")
		})
		stream, err := newOpenAIModel(t, url, false).Stream(context.Background(), helloCall())
		require.NoError(t, err)
		var streamErr error
		for p := range stream {
			if p.Type == fantasy.StreamPartTypeError {
				streamErr = p.Error
			}
		}
		require.ErrorContains(t, streamErr, "non-streaming response for streaming request")
	})

	t.Run("ResponsesUnstoredItemReference", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			store      bool
			refs       []string
			typed      bool
			wantStatus int
		}{
			{"UnstoredReasoning", false, []string{"rs_served"}, false, http.StatusNotFound},
			{"UnstoredWebSearch", false, []string{"ws_served"}, false, http.StatusNotFound},
			{"UnstoredTyped", false, []string{"ws_served"}, true, http.StatusNotFound},
			{"Stored", true, []string{"rs_served", "ws_served"}, false, http.StatusOK},
		} {
			url := chattest.NewOpenAI(t, func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
				r := chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				r.Reasoning = &chattest.OpenAIReasoningItem{ID: "rs_served", EncryptedContent: "encrypted"}
				r.WebSearch = &chattest.OpenAIWebSearchCall{ID: "ws_served", Queries: []string{"go"}}
				return r
			})
			post := func(store bool, input []any) int {
				b, err := json.Marshal(map[string]any{"model": "gpt-4", "stream": true, "store": store, "input": input})
				require.NoError(t, err)
				req, err := http.NewRequestWithContext(testutil.Context(t, testutil.WaitShort), http.MethodPost, url+"/responses", bytes.NewReader(b))
				require.NoError(t, err)
				resp, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				return resp.StatusCode
			}
			user := map[string]any{"role": "user", "content": "search"}
			require.Equal(t, http.StatusOK, post(tc.store, []any{user}), tc.name)
			in := []any{user}
			for _, id := range tc.refs {
				ref := map[string]any{"id": id}
				if tc.typed {
					ref["type"] = "item_reference"
				}
				in = append(in, ref)
			}
			require.Equal(t, tc.wantStatus, post(true, in), tc.name)
		}
	})
}

func TestValidateResponsesAPIInputAndShapeErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, wantErr string
		input         []any
	}{
		{"valid refs", "", []any{map[string]any{"type": "item_reference", "id": "rs_v"}, map[string]any{"type": "item_reference", "id": "ws_v"}}},
		{"prefix only", "", []any{map[string]any{"id": "rs_p"}, map[string]any{"id": "ws_p"}}},
		{"inline ws no id", "", []any{map[string]any{"type": "web_search_call", "status": "completed"}}},
		{"valid fn pair", "", []any{map[string]any{"type": "function_call", "call_id": "c1"}, map[string]any{"type": "function_call_output", "call_id": "c1"}}},
		{"ws without reasoning", "reasoning", []any{map[string]any{"type": "item_reference", "id": "ws_o"}}},
		{"ws inline id without reasoning", "reasoning", []any{map[string]any{"type": "web_search_call", "id": "ws_i", "status": "completed"}}},
		{"fn without output", "No tool output found for function call c_o", []any{map[string]any{"type": "function_call", "call_id": "c_o"}}},
		{"output before fn", "Tool output found without preceding function call c_l", []any{map[string]any{"type": "function_call_output", "call_id": "c_l"}, map[string]any{"type": "function_call", "call_id": "c_l"}}},
		{"dup fn call", "Duplicate function call found for call_id c_d", []any{map[string]any{"type": "function_call", "call_id": "c_d"}, map[string]any{"type": "function_call", "call_id": "c_d"}, map[string]any{"type": "function_call_output", "call_id": "c_d"}}},
		{"dup fn output", "Duplicate tool output found for function call c_do", []any{map[string]any{"type": "function_call", "call_id": "c_do"}, map[string]any{"type": "function_call_output", "call_id": "c_do"}, map[string]any{"type": "function_call_output", "call_id": "c_do"}}},
	} {
		errResp := chattest.ValidateResponsesAPIInput(tc.input)
		if tc.wantErr == "" {
			require.Nil(t, errResp, tc.name)
		} else {
			require.NotNil(t, errResp, tc.name)
			require.Equal(t, 400, errResp.StatusCode, tc.name)
			require.Contains(t, errResp.Message, tc.wantErr, tc.name)
		}
	}

	openAIURL := func(path string, both bool) string {
		return chattest.NewOpenAI(t, func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !both {
				return chattest.OpenAIResponse{}
			}
			r := chattest.OpenAINonStreamingResponse("")
			r.StreamingChunks = chattest.OpenAIStreamingResponse().StreamingChunks
			return r
		}) + path
	}
	anthropicURL := func(both bool) string {
		return chattest.NewAnthropic(t, func(*chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !both {
				return chattest.AnthropicResponse{}
			}
			r := chattest.AnthropicNonStreamingResponse("")
			r.StreamingChunks = chattest.AnthropicStreamingResponse().StreamingChunks
			return r
		}) + "/v1/messages"
	}
	for _, both := range []bool{false, true} {
		want := "handler returned empty response\n"
		if both {
			want = "handler returned both streaming and non-streaming responses\n"
		}
		for _, url := range []string{openAIURL("/chat/completions", both), openAIURL("/responses", both), anthropicURL(both)} {
			req, err := http.NewRequestWithContext(testutil.Context(t, testutil.WaitShort), http.MethodPost, url, strings.NewReader("{}"))
			require.NoError(t, err)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
			require.Equal(t, want, string(body))
		}
	}
}
