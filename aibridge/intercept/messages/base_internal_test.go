package messages

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/bedrock"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/shared/constant"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/awssig"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/mcp"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/quartz"
)

func TestScanForCorrelatingToolCallID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		requestBody string
		expected    *string
	}{
		{
			name:        "no messages field",
			requestBody: `{}`,
			expected:    nil,
		},
		{
			name:        "messages string",
			requestBody: `{"messages":"test"}`,
			expected:    nil,
		},
		{
			name:        "empty messages array",
			requestBody: `{"messages":[]}`,
			expected:    nil,
		},
		{
			name:        "last message has no tool result blocks",
			requestBody: `{"messages":[{"role":"user","content":"hello"}]}`,
			expected:    nil,
		},
		{
			name:        "single tool result block",
			requestBody: `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_abc","content":"result"}]}]}`,
			expected:    new("toolu_abc"),
		},
		{
			name:        "multiple tool result blocks returns last",
			requestBody: `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_first","content":"first"},{"type":"text","text":"ignored"},{"type":"tool_result","tool_use_id":"toolu_second","content":"second"}]}]}`,
			expected:    new("toolu_second"),
		},
		{
			name:        "last message is not a tool result",
			requestBody: `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_first","content":"first"}]},{"role":"user","content":"some text"}]}`,
			expected:    nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			base := &interceptionBase{
				reqPayload: mustMessagesPayload(t, tc.requestBody),
			}

			require.Equal(t, tc.expected, base.CorrelatingToolCallID())
		})
	}
}

func TestAWSBedrockValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		cfg         config.AWSBedrock
		expectError bool
		errorMsg    string
	}{
		// Valid cases: static credentials.
		{
			name: "static credentials with region",
			cfg: config.AWSBedrock{
				Region:          "us-east-1",
				AccessKey:       "test-key",
				AccessKeySecret: "test-secret",
				Model:           "test-model",
				SmallFastModel:  "test-small-model",
			},
		},
		{
			name: "static credentials with base url",
			cfg: config.AWSBedrock{
				BaseURL:         "http://bedrock.internal",
				AccessKey:       "test-key",
				AccessKeySecret: "test-secret",
				Model:           "test-model",
				SmallFastModel:  "test-small-model",
			},
		},
		{
			// There unfortunately isn't a way for us to determine precedence in a unit test,
			// since the produced options take a `requestconfig.RequestConfig` input value
			// which is internal to the anthropic SDK.
			//
			// See TestAWSBedrockIntegration which validates this.
			name: "static credentials with base url & region",
			cfg: config.AWSBedrock{
				Region:          "us-east-1",
				AccessKey:       "test-key",
				AccessKeySecret: "test-secret",
				Model:           "test-model",
				SmallFastModel:  "test-small-model",
			},
		},
		// Invalid cases.
		{
			name: "missing region & base url",
			cfg: config.AWSBedrock{
				Region:          "",
				AccessKey:       "test-key",
				AccessKeySecret: "test-secret",
				Model:           "test-model",
				SmallFastModel:  "test-small-model",
			},
			expectError: true,
			errorMsg:    "region or base url required",
		},
		{
			name: "missing model",
			cfg: config.AWSBedrock{
				Region:          "us-east-1",
				AccessKey:       "test-key",
				AccessKeySecret: "test-secret",
				Model:           "",
				SmallFastModel:  "test-small-model",
			},
			expectError: true,
			errorMsg:    "model required",
		},
		{
			name: "missing small fast model",
			cfg: config.AWSBedrock{
				Region:          "us-east-1",
				AccessKey:       "test-key",
				AccessKeySecret: "test-secret",
				Model:           "test-model",
				SmallFastModel:  "",
			},
			expectError: true,
			errorMsg:    "small fast model required",
		},
		{
			name:        "all fields empty",
			cfg:         config.AWSBedrock{},
			expectError: true,
			errorMsg:    "region or base url required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			base := &interceptionBase{
				bedrock: NewBedrockRuntime(tt.cfg, credentials.NewStaticCredentialsProvider("test-key", "test-secret", "")),
			}
			opts, err := base.withBedrockInvokeModelOptions(context.Background())

			if tt.expectError {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.errorMsg)
			} else {
				require.NotEmpty(t, opts)
				require.NoError(t, err)
			}
		})
	}
}

// TestAWSBedrockOptionsRequireRuntime verifies that option assembly fails when
// the Bedrock runtime was not set. This should never happen in practice, since
// withBedrockInvokeModelOptions is only called when i.bedrock != nil.
func TestAWSBedrockOptionsRequireRuntime(t *testing.T) {
	t.Parallel()

	base := &interceptionBase{}
	_, err := base.withBedrockInvokeModelOptions(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "nil bedrock runtime")
}

// TestModelForBedrockInvokeModel covers the split between the invocation target
// and the model identity used for capabilities, usage records, and metrics.
func TestModelForBedrockInvokeModel(t *testing.T) {
	t.Parallel()

	const (
		profileARN          = "arn:aws:bedrock:eu-west-2:123456789012:application-inference-profile/46u2vhiyo6z5"
		smallFastProfileARN = "arn:aws:bedrock:eu-west-2:123456789012:application-inference-profile/8x1qk20fzp3r"
	)

	runtime := NewBedrockRuntime(config.AWSBedrock{
		Model:                  profileARN,
		SmallFastModel:         smallFastProfileARN,
		ResolvedModel:          "anthropic.claude-opus-4-8",
		ResolvedSmallFastModel: "anthropic.claude-haiku-4-5",
	}, nil)

	tests := []struct {
		name             string
		smallFast        bool
		expectModel      string
		expectConfigured string
	}{
		{
			name:             "primary model",
			expectModel:      "anthropic.claude-opus-4-8",
			expectConfigured: profileARN,
		},
		{
			name:             "small fast model",
			smallFast:        true,
			expectModel:      "anthropic.claude-haiku-4-5",
			expectConfigured: smallFastProfileARN,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			i := &interceptionBase{
				reqPayload:       mustMessagesPayload(t, `{"model":"claude-opus-4-8","max_tokens":10000}`),
				bedrock:          runtime,
				isSmallFastModel: tt.smallFast,
				logger:           slog.Make(),
			}

			require.Equal(t, tt.expectModel, i.Model())

			i.augmentRequestForBedrockInvokeModel()
			require.Equal(t, tt.expectConfigured, gjson.GetBytes(i.reqPayload, "model").String())
			// The remap must not change how the interception identifies itself.
			require.Equal(t, tt.expectModel, i.Model())
		})
	}
}

// TestSmallFastModelCapturedAtConstruction covers the classification captured
// by the interceptor constructors. The configured identifiers are opaque
// profile ARNs, so the classification must come from the client payload as it
// arrives.
func TestSmallFastModelCapturedAtConstruction(t *testing.T) {
	t.Parallel()

	const (
		profileARN          = "arn:aws:bedrock:eu-west-2:123456789012:application-inference-profile/46u2vhiyo6z5"
		smallFastProfileARN = "arn:aws:bedrock:eu-west-2:123456789012:application-inference-profile/8x1qk20fzp3r"
	)

	runtime := NewBedrockRuntime(config.AWSBedrock{
		Model:                  profileARN,
		SmallFastModel:         smallFastProfileARN,
		ResolvedModel:          "anthropic.claude-opus-4-8",
		ResolvedSmallFastModel: "anthropic.claude-haiku-4-5",
	}, nil)

	const haikuPayload = `{"model":"claude-haiku-4-5","max_tokens":10000}`
	const opusPayload = `{"model":"claude-opus-4-8","max_tokens":10000}`

	constructors := []struct {
		name            string
		newInterception func(payload RequestPayload) *interceptionBase
	}{
		{name: "blocking", newInterception: func(payload RequestPayload) *interceptionBase {
			return &NewBlockingInterceptor(uuid.New(), payload, intercept.Config{}, nil, runtime, http.Header{}, nil).interceptionBase
		}},
		{name: "streaming", newInterception: func(payload RequestPayload) *interceptionBase {
			return &NewStreamingInterceptor(uuid.New(), payload, intercept.Config{}, nil, runtime, http.Header{}, nil).interceptionBase
		}},
	}

	tests := []struct {
		name             string
		payload          string
		expectModel      string
		expectConfigured string
	}{
		{
			name:             "small fast model",
			payload:          haikuPayload,
			expectModel:      "anthropic.claude-haiku-4-5",
			expectConfigured: smallFastProfileARN,
		},
		{
			name:             "primary model",
			payload:          opusPayload,
			expectModel:      "anthropic.claude-opus-4-8",
			expectConfigured: profileARN,
		},
	}

	for _, c := range constructors {
		for _, tt := range tests {
			t.Run(c.name+" "+tt.name, func(t *testing.T) {
				t.Parallel()

				payload := mustMessagesPayload(t, tt.payload)
				require.Equal(t, tt.expectConfigured, payload.InvocationModel(runtime))
				require.Equal(t, tt.payload, string(payload))
				i := c.newInterception(payload)
				require.Equal(t, tt.expectModel, i.Model())
				require.Equal(t, tt.expectConfigured, i.upstreamModel())
			})
		}
	}
}

// TestModelForPlainBedrockModelID covers Bedrock providers configured with
// plain model IDs, which resolve to themselves.
func TestModelForPlainBedrockModelID(t *testing.T) {
	t.Parallel()

	i := &interceptionBase{
		reqPayload: mustMessagesPayload(t, `{"model":"claude-opus-4-8","max_tokens":10000}`),
		bedrock: NewBedrockRuntime(config.AWSBedrock{
			Model:          "eu.anthropic.claude-opus-4-8",
			SmallFastModel: "anthropic.claude-haiku-4-5",
		}, nil),
		logger: slog.Make(),
	}

	require.Equal(t, "eu.anthropic.claude-opus-4-8", i.Model())
}

func TestAccumulateUsage(t *testing.T) {
	t.Parallel()

	t.Run("Usage to Usage", func(t *testing.T) {
		t.Parallel()
		dest := &anthropic.Usage{
			InputTokens:              10,
			OutputTokens:             20,
			CacheCreationInputTokens: 5,
			CacheReadInputTokens:     3,
			CacheCreation: anthropic.CacheCreation{
				Ephemeral1hInputTokens: 2,
				Ephemeral5mInputTokens: 1,
			},
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 1,
			},
		}

		source := anthropic.Usage{
			InputTokens:              15,
			OutputTokens:             25,
			CacheCreationInputTokens: 8,
			CacheReadInputTokens:     4,
			CacheCreation: anthropic.CacheCreation{
				Ephemeral1hInputTokens: 3,
				Ephemeral5mInputTokens: 2,
			},
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 2,
			},
		}

		accumulateUsage(dest, source)

		require.EqualValues(t, 25, dest.InputTokens)
		require.EqualValues(t, 45, dest.OutputTokens)
		require.EqualValues(t, 13, dest.CacheCreationInputTokens)
		require.EqualValues(t, 7, dest.CacheReadInputTokens)
		require.EqualValues(t, 5, dest.CacheCreation.Ephemeral1hInputTokens)
		require.EqualValues(t, 3, dest.CacheCreation.Ephemeral5mInputTokens)
		require.EqualValues(t, 3, dest.ServerToolUse.WebSearchRequests)
	})

	t.Run("MessageDeltaUsage to MessageDeltaUsage", func(t *testing.T) {
		t.Parallel()

		dest := &anthropic.MessageDeltaUsage{
			InputTokens:              10,
			OutputTokens:             20,
			CacheCreationInputTokens: 5,
			CacheReadInputTokens:     3,
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 1,
			},
		}

		source := anthropic.MessageDeltaUsage{
			InputTokens:              15,
			OutputTokens:             25,
			CacheCreationInputTokens: 8,
			CacheReadInputTokens:     4,
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 2,
			},
		}

		accumulateUsage(dest, source)

		require.EqualValues(t, 25, dest.InputTokens)
		require.EqualValues(t, 45, dest.OutputTokens)
		require.EqualValues(t, 13, dest.CacheCreationInputTokens)
		require.EqualValues(t, 7, dest.CacheReadInputTokens)
		require.EqualValues(t, 3, dest.ServerToolUse.WebSearchRequests)
	})

	t.Run("Usage to MessageDeltaUsage", func(t *testing.T) {
		t.Parallel()

		dest := &anthropic.MessageDeltaUsage{
			InputTokens:              10,
			OutputTokens:             20,
			CacheCreationInputTokens: 5,
			CacheReadInputTokens:     3,
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 1,
			},
		}

		source := anthropic.Usage{
			InputTokens:              15,
			OutputTokens:             25,
			CacheCreationInputTokens: 8,
			CacheReadInputTokens:     4,
			CacheCreation: anthropic.CacheCreation{
				Ephemeral1hInputTokens: 3, // These won't be accumulated to MessageDeltaUsage
				Ephemeral5mInputTokens: 2,
			},
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 2,
			},
		}

		accumulateUsage(dest, source)

		require.EqualValues(t, 25, dest.InputTokens)
		require.EqualValues(t, 45, dest.OutputTokens)
		require.EqualValues(t, 13, dest.CacheCreationInputTokens)
		require.EqualValues(t, 7, dest.CacheReadInputTokens)
		require.EqualValues(t, 3, dest.ServerToolUse.WebSearchRequests)
	})

	t.Run("MessageDeltaUsage to Usage", func(t *testing.T) {
		t.Parallel()

		dest := &anthropic.Usage{
			InputTokens:              10,
			OutputTokens:             20,
			CacheCreationInputTokens: 5,
			CacheReadInputTokens:     3,
			CacheCreation: anthropic.CacheCreation{
				Ephemeral1hInputTokens: 2,
				Ephemeral5mInputTokens: 1,
			},
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 1,
			},
		}

		source := anthropic.MessageDeltaUsage{
			InputTokens:              15,
			OutputTokens:             25,
			CacheCreationInputTokens: 8,
			CacheReadInputTokens:     4,
			ServerToolUse: anthropic.ServerToolUsage{
				WebSearchRequests: 2,
			},
		}

		accumulateUsage(dest, source)

		require.EqualValues(t, 25, dest.InputTokens)
		require.EqualValues(t, 45, dest.OutputTokens)
		require.EqualValues(t, 13, dest.CacheCreationInputTokens)
		require.EqualValues(t, 7, dest.CacheReadInputTokens)
		// Ephemeral tokens remain unchanged since MessageDeltaUsage doesn't have them
		require.EqualValues(t, 2, dest.CacheCreation.Ephemeral1hInputTokens)
		require.EqualValues(t, 1, dest.CacheCreation.Ephemeral5mInputTokens)
		require.EqualValues(t, 3, dest.ServerToolUse.WebSearchRequests)
	})

	t.Run("Nil or unsupported types", func(t *testing.T) {
		t.Parallel()

		// Test with nil dest
		var nilUsage *anthropic.Usage
		source := anthropic.Usage{InputTokens: 10}
		accumulateUsage(nilUsage, source) // Should not panic

		// Test with unsupported types
		var unsupported string
		accumulateUsage(&unsupported, source) // Should not panic, just do nothing
	})
}

func TestInjectTools_CacheBreakpoints(t *testing.T) {
	t.Parallel()

	t.Run("cache control preserved when no tools to inject", func(t *testing.T) {
		t.Parallel()

		// Request has existing tool with cache control, but no tools to inject.
		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tools":[`+
				`{"name":"existing_tool","type":"custom","input_schema":{"type":"object","properties":{}},"cache_control":{"type":"ephemeral"}}]}`),
			mcpProxy: &testutil.MockServerProxier{Tools: nil},
			logger:   slog.Make(),
		}

		i.injectTools()

		// Cache control should remain untouched since no tools were injected.
		toolItems := gjson.GetBytes(i.reqPayload, "tools").Array()
		require.Len(t, toolItems, 1)
		require.Equal(t, "existing_tool", toolItems[0].Get("name").String())
		require.Equal(t, string(constant.ValueOf[constant.Ephemeral]()), toolItems[0].Get("cache_control.type").String())
	})

	t.Run("cache control breakpoint is preserved by prepending injected tools", func(t *testing.T) {
		t.Parallel()

		// Request has existing tool with cache control.
		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tools":[`+
				`{"name":"existing_tool","type":"custom","input_schema":{"type":"object","properties":{}},"cache_control":{"type":"ephemeral"}}]}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{
					{ID: "injected_tool", Name: "injected", Description: "Injected tool"},
				},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		toolItems := gjson.GetBytes(i.reqPayload, "tools").Array()
		require.Len(t, toolItems, 2)
		// Injected tools are prepended.
		require.Equal(t, "injected_tool", toolItems[0].Get("name").String())
		require.Empty(t, toolItems[0].Get("cache_control.type").String())
		// Original tool's cache control should be preserved at the end.
		require.Equal(t, "existing_tool", toolItems[1].Get("name").String())
		require.Equal(t, string(constant.ValueOf[constant.Ephemeral]()), toolItems[1].Get("cache_control.type").String())
	})

	// The cache breakpoint SHOULD be on the final tool, but may not be; we must preserve that intention.
	t.Run("cache control breakpoint in non-standard location is preserved", func(t *testing.T) {
		t.Parallel()

		// Request has multiple tools with cache control breakpoints.
		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tools":[`+
				`{"name":"tool_with_cache_1","type":"custom","input_schema":{"type":"object","properties":{}},"cache_control":{"type":"ephemeral"}},`+
				`{"name":"tool_with_cache_2","type":"custom","input_schema":{"type":"object","properties":{}}}]}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{
					{ID: "injected_tool", Name: "injected", Description: "Injected tool"},
				},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		toolItems := gjson.GetBytes(i.reqPayload, "tools").Array()
		require.Len(t, toolItems, 3)
		// Injected tool is prepended without cache control.
		require.Equal(t, "injected_tool", toolItems[0].Get("name").String())
		require.Empty(t, toolItems[0].Get("cache_control.type").String())
		// Both original tools' cache controls should remain.
		require.Equal(t, "tool_with_cache_1", toolItems[1].Get("name").String())
		require.Equal(t, string(constant.ValueOf[constant.Ephemeral]()), toolItems[1].Get("cache_control.type").String())
		require.Equal(t, "tool_with_cache_2", toolItems[2].Get("name").String())
		require.Empty(t, toolItems[2].Get("cache_control.type").String())
	})

	t.Run("no cache control added when none originally set", func(t *testing.T) {
		t.Parallel()

		// Request has tools but none with cache control.
		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tools":[`+
				`{"name":"existing_tool_no_cache","type":"custom","input_schema":{"type":"object","properties":{}}}]}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{
					{ID: "injected_tool", Name: "injected", Description: "Injected tool"},
				},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		toolItems := gjson.GetBytes(i.reqPayload, "tools").Array()
		require.Len(t, toolItems, 2)
		// Injected tool is prepended without cache control.
		require.Equal(t, "injected_tool", toolItems[0].Get("name").String())
		require.Empty(t, toolItems[0].Get("cache_control.type").String())
		// Original tool remains at the end without cache control.
		require.Equal(t, "existing_tool_no_cache", toolItems[1].Get("name").String())
		require.Empty(t, toolItems[1].Get("cache_control.type").String())
	})
}

func TestInjectTools_ParallelToolCalls(t *testing.T) {
	t.Parallel()

	t.Run("does not modify tool choice when no tools to inject", func(t *testing.T) {
		t.Parallel()

		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tool_choice":{"type":"auto"}}`),
			mcpProxy:   &testutil.MockServerProxier{Tools: nil}, // No tools to inject.
			logger:     slog.Make(),
		}

		i.injectTools()

		// Tool choice should remain unchanged - DisableParallelToolUse should not be set.
		toolChoice := gjson.GetBytes(i.reqPayload, "tool_choice")
		require.Equal(t, string(constant.ValueOf[constant.Auto]()), toolChoice.Get("type").String())
		require.False(t, toolChoice.Get("disable_parallel_tool_use").Exists())
	})

	t.Run("disables parallel tool use for empty tool choice (default)", func(t *testing.T) {
		t.Parallel()

		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{{ID: "test_tool", Name: "test", Description: "Test"}},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		toolChoice := gjson.GetBytes(i.reqPayload, "tool_choice")
		require.Equal(t, string(constant.ValueOf[constant.Auto]()), toolChoice.Get("type").String())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Exists())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Bool())
	})

	t.Run("disables parallel tool use for explicit auto tool choice", func(t *testing.T) {
		t.Parallel()

		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tool_choice":{"type":"auto"}}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{{ID: "test_tool", Name: "test", Description: "Test"}},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		toolChoice := gjson.GetBytes(i.reqPayload, "tool_choice")
		require.Equal(t, string(constant.ValueOf[constant.Auto]()), toolChoice.Get("type").String())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Exists())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Bool())
	})

	t.Run("disables parallel tool use for any tool choice", func(t *testing.T) {
		t.Parallel()

		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tool_choice":{"type":"any"}}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{{ID: "test_tool", Name: "test", Description: "Test"}},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		toolChoice := gjson.GetBytes(i.reqPayload, "tool_choice")
		require.Equal(t, string(constant.ValueOf[constant.Any]()), toolChoice.Get("type").String())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Exists())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Bool())
	})

	t.Run("disables parallel tool use for tool choice type", func(t *testing.T) {
		t.Parallel()

		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tool_choice":{"type":"tool","name":"specific_tool"}}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{{ID: "test_tool", Name: "test", Description: "Test"}},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		toolChoice := gjson.GetBytes(i.reqPayload, "tool_choice")
		require.Equal(t, string(constant.ValueOf[constant.Tool]()), toolChoice.Get("type").String())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Exists())
		require.True(t, toolChoice.Get("disable_parallel_tool_use").Bool())
	})

	t.Run("no-op for none tool choice type", func(t *testing.T) {
		t.Parallel()

		i := &interceptionBase{
			reqPayload: mustMessagesPayload(t, `{"tool_choice":{"type":"none"}}`),
			mcpProxy: &testutil.MockServerProxier{
				Tools: []*mcp.Tool{{ID: "test_tool", Name: "test", Description: "Test"}},
			},
			logger: slog.Make(),
		}

		i.injectTools()

		// Tools are still injected.
		require.Len(t, gjson.GetBytes(i.reqPayload, "tools").Array(), 1)
		// But no parallel tool use modification for "none" type.
		toolChoice := gjson.GetBytes(i.reqPayload, "tool_choice")
		require.Equal(t, string(constant.ValueOf[constant.None]()), toolChoice.Get("type").String())
		require.False(t, toolChoice.Get("disable_parallel_tool_use").Exists())
	})
}

func TestAugmentRequestForBedrock_AdaptiveThinking(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		bedrockModel    string
		resolvedModel   string // underlying model ID when bedrockModel is an application inference profile ARN
		requestBody     string
		clientBetaFlags string

		expectThinkingType  string
		expectBudgetTokens  int64  // 0 means budget_tokens should not be present
		expectEffort        string // expected output_config.effort; "" means must not be present
		expectRemovedFields []string
		expectKeptFields    []string
		expectBetaValues    []string // expected separate Anthropic-Beta header values
	}{
		{
			name:               "non_4_6_model_with_adaptive_thinking_gets_converted",
			bedrockModel:       "anthropic.claude-sonnet-4-5-20250929-v1:0",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"}}`,
			expectThinkingType: "enabled",
			expectBudgetTokens: 8000, // 10000 * 0.8 (default/high effort)
		},
		{
			name:               "non_4_6_model_with_adaptive_thinking_and_small_max_tokens_disables_thinking",
			bedrockModel:       "anthropic.claude-sonnet-4-5-20250929-v1:0",
			requestBody:        `{"max_tokens":1000,"thinking":{"type":"adaptive"}}`,
			expectThinkingType: "disabled",
		},
		{
			name:               "opus_4_6_model_with_adaptive_thinking_is_not_converted",
			bedrockModel:       "anthropic.claude-opus-4-6-v1",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "sonnet_4_6_model_with_adaptive_thinking_is_not_converted",
			bedrockModel:       "anthropic.claude-sonnet-4-6",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:         "non_4_6_model_with_no_thinking_field_is_unchanged",
			bedrockModel: "anthropic.claude-sonnet-4-5-20250929-v1:0",
			requestBody:  `{"max_tokens":10000}`,
		},
		{
			name:               "non_4_6_model_with_enabled_thinking_is_unchanged",
			bedrockModel:       "anthropic.claude-sonnet-4-5-20250929-v1:0",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "enabled",
			expectBudgetTokens: 5000,
		},
		{
			name:                "output_config_stripped_without_beta_flag_and_effort_used_for_budget",
			bedrockModel:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			requestBody:         `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}}`,
			expectThinkingType:  "enabled",
			expectBudgetTokens:  2000, // 10000 * 0.2 (low effort)
			expectRemovedFields: []string{"output_config"},
		},
		{
			name:             "output_config_kept_when_effort_beta_flag_present_on_opus_4_5",
			bedrockModel:     "anthropic.claude-opus-4-5-20250929-v1:0",
			clientBetaFlags:  "effort-2025-11-24,interleaved-thinking-2025-05-14",
			requestBody:      `{"max_tokens":10000,"output_config":{"effort":"high"}}`,
			expectEffort:     "high",
			expectKeptFields: []string{"output_config"},
			expectBetaValues: []string{"effort-2025-11-24", "interleaved-thinking-2025-05-14"},
		},
		{
			name:                "output_config_stripped_for_non_opus_4_5_even_with_effort_beta_flag",
			bedrockModel:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			clientBetaFlags:     "effort-2025-11-24,interleaved-thinking-2025-05-14",
			requestBody:         `{"max_tokens":10000,"output_config":{"effort":"high"}}`,
			expectRemovedFields: []string{"output_config"},
			expectBetaValues:    []string{"interleaved-thinking-2025-05-14"},
		},
		{
			name:             "context_management_kept_when_beta_flag_present",
			bedrockModel:     "anthropic.claude-sonnet-4-5-20250929-v1:0",
			clientBetaFlags:  "context-management-2025-06-27",
			requestBody:      `{"max_tokens":10000,"context_management":{"type":"auto"}}`,
			expectKeptFields: []string{"context_management"},
			expectBetaValues: []string{"context-management-2025-06-27"},
		},
		{
			name:                "context_management_stripped_without_beta_flag",
			bedrockModel:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			requestBody:         `{"max_tokens":10000,"context_management":{"type":"auto"}}`,
			expectRemovedFields: []string{"context_management"},
		},
		{
			name:                "context_management_stripped_for_unsupported_model_even_with_beta_flag",
			bedrockModel:        "anthropic.claude-opus-4-6-v1",
			clientBetaFlags:     "context-management-2025-06-27",
			requestBody:         `{"max_tokens":10000,"thinking":{"type":"adaptive"},"context_management":{"type":"auto"}}`,
			expectThinkingType:  "adaptive",
			expectRemovedFields: []string{"context_management"},
		},
		{
			name:             "unsupported_beta_flags_are_filtered_out",
			bedrockModel:     "anthropic.claude-sonnet-4-5-20250929-v1:0",
			clientBetaFlags:  "claude-code-20250219,interleaved-thinking-2025-05-14,prompt-caching-scope-2026-01-05",
			requestBody:      `{"max_tokens":10000}`,
			expectBetaValues: []string{"interleaved-thinking-2025-05-14"},
		},
		{
			name:                "all_unsupported_fields_stripped_and_beta_flags_filtered",
			bedrockModel:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			clientBetaFlags:     "claude-code-20250219,prompt-caching-scope-2026-01-05",
			requestBody:         `{"max_tokens":10000,"output_config":{"effort":"high"},"metadata":{"user_id":"u123"},"service_tier":"auto","container":"ctr_abc","inference_geo":"us","context_management":{"type":"auto"}}`,
			expectRemovedFields: []string{"output_config", "metadata", "service_tier", "container", "inference_geo", "context_management"},
		},

		// Adaptive-only models, see coder/aibridge#280. The
		// conversion drops budget_tokens and flips the type; an explicit
		// output_config.effort from the caller is preserved, but none is
		// fabricated when absent.
		{
			name:               "opus_4_7_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "us.anthropic.claude-opus-4-7",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "opus_4_7_model_with_adaptive_thinking_is_unchanged",
			bedrockModel:       "us.anthropic.claude-opus-4-7",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:         "opus_4_7_model_without_thinking_field_is_unchanged",
			bedrockModel: "us.anthropic.claude-opus-4-7",
			requestBody:  `{"max_tokens":10000}`,
		},
		{
			name:               "opus_4_7_model_preserves_explicit_output_config_effort",
			bedrockModel:       "us.anthropic.claude-opus-4-7",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":2000},"output_config":{"effort":"max"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "max",
			expectKeptFields:   []string{"output_config"},
		},
		{
			name:               "opus_4_7_model_keeps_output_config_without_effort_beta_flag",
			bedrockModel:       "us.anthropic.claude-opus-4-7",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "high",
			expectKeptFields:   []string{"output_config"},
		},
		{
			name:               "arn_style_opus_4_7_application_inference_profile_is_treated_as_adaptive_only",
			bedrockModel:       "arn:aws:bedrock:us-east-1:123:application-inference-profile/global.anthropic.claude-opus-4-7",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":8000}}`,
			expectThinkingType: "adaptive",
		},
		{
			// Application inference profile ARNs are opaque, so capability
			// detection runs against the model resolved through AWS.
			name:               "opaque_application_inference_profile_uses_resolved_model_for_enabled_thinking",
			bedrockModel:       "arn:aws:bedrock:eu-west-2:123456789012:application-inference-profile/46u2vhiyo6z5",
			resolvedModel:      "anthropic.claude-opus-4-8",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":8000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "opaque_application_inference_profile_keeps_adaptive_thinking_and_output_config",
			bedrockModel:       "arn:aws:bedrock:eu-west-2:123456789012:application-inference-profile/46u2vhiyo6z5",
			resolvedModel:      "anthropic.claude-opus-4-8",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "high",
			expectKeptFields:   []string{"output_config"},
		},
		{
			name:               "opus_4_8_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "eu.anthropic.claude-opus-4-8",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "sonnet_5_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "anthropic.claude-sonnet-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:                "regional_sonnet_5_model_keeps_adaptive_thinking_and_effort_and_strips_output_config_format",
			bedrockModel:        "us.anthropic.claude-sonnet-5",
			requestBody:         `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"medium","format":{"type":"json_schema","schema":{"type":"object"}}}}`,
			expectThinkingType:  "adaptive",
			expectEffort:        "medium",
			expectKeptFields:    []string{"output_config", "output_config.effort"},
			expectRemovedFields: []string{"output_config.format"},
		},
		{
			name:               "global_sonnet_5_5_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "global.anthropic.claude-sonnet-5-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "opus_5_5_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "anthropic.claude-opus-5-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "global_opus_5_5_model_keeps_adaptive_thinking_and_output_config_effort",
			bedrockModel:       "global.anthropic.claude-opus-5-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "low",
			expectKeptFields:   []string{"output_config"},
		},
		{
			name:               "opus_5_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "anthropic.claude-opus-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "global_opus_5_model_keeps_adaptive_thinking_and_output_config_effort",
			bedrockModel:       "global.anthropic.claude-opus-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"medium"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "medium",
			expectKeptFields:   []string{"output_config"},
		},
		{
			name:               "haiku_5_5_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "anthropic.claude-haiku-5-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "regional_haiku_5_5_model_keeps_adaptive_thinking_and_output_config_effort",
			bedrockModel:       "us.anthropic.claude-haiku-5-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "low",
			expectKeptFields:   []string{"output_config"},
		},
		{
			name:               "fable_5_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "anthropic.claude-fable-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "global_fable_5_1_model_keeps_adaptive_thinking_and_output_config_effort",
			bedrockModel:       "global.anthropic.claude-fable-5-1",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "high",
			expectKeptFields:   []string{"output_config"},
		},
		{
			name:               "mythos_5_model_with_enabled_thinking_is_converted_to_adaptive_and_drops_budget",
			bedrockModel:       "anthropic.claude-mythos-5",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"enabled","budget_tokens":5000}}`,
			expectThinkingType: "adaptive",
		},
		{
			name:               "global_mythos_5_1_model_keeps_adaptive_thinking_and_output_config_effort",
			bedrockModel:       "global.anthropic.claude-mythos-5-1",
			requestBody:        `{"max_tokens":10000,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`,
			expectThinkingType: "adaptive",
			expectEffort:       "high",
			expectKeptFields:   []string{"output_config"},
		},
		{
			// Opus 4.7 on Bedrock rejects output_config.format (structured
			// outputs) with a 400 even though it accepts output_config.effort.
			name:                "opus_4_7_model_strips_output_config_format_but_keeps_effort",
			bedrockModel:        "us.anthropic.claude-opus-4-7",
			requestBody:         `{"max_tokens":10000,"output_config":{"effort":"high","format":{"type":"json_schema","schema":{"type":"object"}}}}`,
			expectEffort:        "high",
			expectKeptFields:    []string{"output_config", "output_config.effort"},
			expectRemovedFields: []string{"output_config.format"},
		},
		{
			name:                "unknown_model_keeps_thinking_block_binding_with_beta_flag",
			bedrockModel:        "us.anthropic.claude-fable-6",
			requestBody:         `{"max_tokens":10000,"thinking":{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"drop_block"}}}`,
			clientBetaFlags:     "interleaved-thinking-2025-05-14,thinking-binding-controls-2026-08-01",
			expectThinkingType:  "enabled",
			expectBudgetTokens:  8000,
			expectKeptFields:    []string{"thinking.block_binding.mismatch_behavior"},
			expectRemovedFields: []string{"thinking.block_binding.prefix_mismatch_behavior"},
			expectBetaValues:    []string{"interleaved-thinking-2025-05-14", "thinking-binding-controls-2026-08-01"},
		},
		{
			name:                "opus_5_5_strips_thinking_block_binding_without_beta_flag",
			bedrockModel:        "anthropic.claude-opus-5-5",
			requestBody:         `{"max_tokens":10000,"thinking":{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"drop_block"}}}`,
			expectThinkingType:  "adaptive",
			expectKeptFields:    []string{"thinking"},
			expectRemovedFields: []string{"thinking.block_binding"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var clientHeaders http.Header
			if tc.clientBetaFlags != "" {
				clientHeaders = http.Header{
					"Anthropic-Beta": {tc.clientBetaFlags},
				}
			}

			// Plain model IDs resolve to themselves; an application inference
			i := &interceptionBase{
				reqPayload: mustMessagesPayload(t, tc.requestBody),
				bedrock: NewBedrockRuntime(config.AWSBedrock{
					Model:                  tc.bedrockModel,
					SmallFastModel:         "anthropic.claude-haiku-3-5",
					ResolvedModel:          tc.resolvedModel,
					ResolvedSmallFastModel: "anthropic.claude-haiku-3-5",
				}, nil),
				clientHeaders: clientHeaders,
				logger:        slog.Make(),
			}

			i.augmentRequestForBedrockInvokeModel()

			thinkingType := gjson.GetBytes(i.reqPayload, "thinking.type")
			if tc.expectThinkingType == "" {
				require.False(t, thinkingType.Exists())
			} else {
				require.Equal(t, tc.expectThinkingType, thinkingType.String())
			}

			budgetTokens := gjson.GetBytes(i.reqPayload, "thinking.budget_tokens")
			if tc.expectBudgetTokens == 0 {
				require.False(t, budgetTokens.Exists(), "budget_tokens should not be set")
			} else {
				require.Equal(t, tc.expectBudgetTokens, budgetTokens.Int())
			}

			// The request always targets the configured identifier, which may be
			// an application inference profile ARN.
			require.Equal(t, tc.bedrockModel, gjson.GetBytes(i.reqPayload, "model").String())

			// Verify expected fields are removed.
			for _, field := range tc.expectRemovedFields {
				require.False(t, gjson.GetBytes(i.reqPayload, field).Exists(), "%s should be removed", field)
			}

			// Verify expected fields are kept.
			for _, field := range tc.expectKeptFields {
				require.True(t, gjson.GetBytes(i.reqPayload, field).Exists(), "%s should be kept", field)
			}

			effort := gjson.GetBytes(i.reqPayload, "output_config.effort")
			if tc.expectEffort == "" {
				require.False(t, effort.Exists(), "output_config.effort should not be set")
			} else {
				require.Equal(t, tc.expectEffort, effort.String())
			}

			got := clientHeaders.Values("Anthropic-Beta")
			require.Equal(t, tc.expectBetaValues, got)
		})
	}
}

func mustMessagesPayload(t *testing.T, requestBody string) RequestPayload {
	t.Helper()

	payload, err := NewRequestPayload([]byte(requestBody))
	require.NoError(t, err)

	return payload
}

func TestFilterBedrockBetaFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		model        string
		inputValues  []string // header values to set (each element is a separate header value)
		expectValues []string // expected separate header values after filtering
	}{
		{
			name:         "empty header",
			model:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			inputValues:  nil,
			expectValues: nil,
		},
		{
			name:         "all supported flags kept",
			model:        "anthropic.claude-opus-4-5-20250929-v1:0",
			inputValues:  []string{"interleaved-thinking-2025-05-14,effort-2025-11-24"},
			expectValues: []string{"interleaved-thinking-2025-05-14", "effort-2025-11-24"},
		},
		{
			name:         "unsupported flags removed",
			model:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			inputValues:  []string{"claude-code-20250219,interleaved-thinking-2025-05-14,prompt-caching-scope-2026-01-05"},
			expectValues: []string{"interleaved-thinking-2025-05-14"},
		},
		{
			name:         "header removed when all flags unsupported",
			model:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			inputValues:  []string{"claude-code-20250219,prompt-caching-scope-2026-01-05"},
			expectValues: nil,
		},
		{
			name:         "effort flag removed for non opus 4.5 model",
			model:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			inputValues:  []string{"effort-2025-11-24,interleaved-thinking-2025-05-14"},
			expectValues: []string{"interleaved-thinking-2025-05-14"},
		},
		{
			name:         "effort flag kept for opus 4.5 model",
			model:        "anthropic.claude-opus-4-5-20250929-v1:0",
			inputValues:  []string{"effort-2025-11-24,interleaved-thinking-2025-05-14"},
			expectValues: []string{"effort-2025-11-24", "interleaved-thinking-2025-05-14"},
		},
		{
			name:         "context management kept for sonnet 4.5",
			model:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			inputValues:  []string{"context-management-2025-06-27"},
			expectValues: []string{"context-management-2025-06-27"},
		},
		{
			name:         "context management kept for haiku 4.5",
			model:        "anthropic.claude-haiku-4-5-20250929-v1:0",
			inputValues:  []string{"context-management-2025-06-27"},
			expectValues: []string{"context-management-2025-06-27"},
		},
		{
			name:         "context management removed for unsupported model",
			model:        "anthropic.claude-opus-4-6-v1",
			inputValues:  []string{"context-management-2025-06-27,interleaved-thinking-2025-05-14"},
			expectValues: []string{"interleaved-thinking-2025-05-14"},
		},
		{
			name:         "computer use flag kept",
			model:        "anthropic.claude-opus-4-6-v1",
			inputValues:  []string{"computer-use-2025-11-24,claude-code-20250219"},
			expectValues: []string{"computer-use-2025-11-24"},
		},
		{
			name:         "separate header values are handled correctly",
			model:        "anthropic.claude-sonnet-4-5-20250929-v1:0",
			inputValues:  []string{"interleaved-thinking-2025-05-14", "context-management-2025-06-27"},
			expectValues: []string{"interleaved-thinking-2025-05-14", "context-management-2025-06-27"},
		},
		{
			name:         "mixed comma-joined and separate header values",
			model:        "anthropic.claude-opus-4-5-20250929-v1:0",
			inputValues:  []string{"interleaved-thinking-2025-05-14,effort-2025-11-24", "token-efficient-tools-2025-02-19"},
			expectValues: []string{"interleaved-thinking-2025-05-14", "effort-2025-11-24", "token-efficient-tools-2025-02-19"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			headers := http.Header{}
			for _, v := range tc.inputValues {
				headers.Add("Anthropic-Beta", v)
			}

			filterBedrockBetaFlags(headers, tc.model)

			// Each kept flag should be a separate header value.
			got := headers.Values("Anthropic-Beta")
			require.Equal(t, tc.expectValues, got)
		})
	}
}

func TestResponseErrorFromKeyPool(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		keyPoolErr         *keypool.Error
		expectedStatus     int
		expectedRetryAfter time.Duration
	}{
		{
			name:       "nil_returns_nil",
			keyPoolErr: nil,
		},
		{
			// Rate-limited with no cooldown: 429, no Retry-After.
			name:               "rate_limited_zero_retry_after",
			keyPoolErr:         &keypool.Error{Kind: keypool.ErrorKindRateLimited},
			expectedStatus:     http.StatusTooManyRequests,
			expectedRetryAfter: 0,
		},
		{
			// Rate-limited with cooldown: 429, Retry-After set.
			name:               "rate_limited_with_retry_after",
			keyPoolErr:         &keypool.Error{Kind: keypool.ErrorKindRateLimited, RetryAfter: 5 * time.Second},
			expectedStatus:     http.StatusTooManyRequests,
			expectedRetryAfter: 5 * time.Second,
		},
		{
			// Permanent: 502 api_error.
			name:           "permanent_returns_502",
			keyPoolErr:     &keypool.Error{Kind: keypool.ErrorKindPermanent},
			expectedStatus: http.StatusBadGateway,
		},
		{
			// Auth-failure exhaustion: 502, no Retry-After.
			name:               "unauthorized_returns_502_without_retry_after",
			keyPoolErr:         &keypool.Error{Kind: keypool.ErrorKindUnauthorized, RetryAfter: 60 * time.Second},
			expectedStatus:     http.StatusBadGateway,
			expectedRetryAfter: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ResponseErrorFromKeyPool(tc.keyPoolErr)
			if tc.keyPoolErr == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tc.expectedStatus, got.StatusCode)
			assert.Equal(t, tc.expectedRetryAfter, got.RetryAfter)
		})
	}
}

func TestMarkKeyOnError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		err            error
		expectedReturn bool
		expectedState  keypool.KeyState
	}{
		{
			// Not an *anthropic.Error: no status code to act on.
			name:           "non_api_error_returns_false",
			err:            xerrors.New("network failure"),
			expectedReturn: false,
			expectedState:  keypool.KeyStateValid,
		},
		{
			// Rate-limited: temporary cooldown.
			name:           "429_marks_temporary",
			err:            &anthropic.Error{StatusCode: http.StatusTooManyRequests, Response: &http.Response{StatusCode: http.StatusTooManyRequests}},
			expectedReturn: true,
			expectedState:  keypool.KeyStateTemporary,
		},
		{
			// Auth failure: temporary cooldown so the key recovers.
			name:           "401_marks_temporary",
			err:            &anthropic.Error{StatusCode: http.StatusUnauthorized, Response: &http.Response{StatusCode: http.StatusUnauthorized}},
			expectedReturn: true,
			expectedState:  keypool.KeyStateTemporary,
		},
		{
			// Forbidden is per-request, not key-specific.
			name:           "403_does_not_mark",
			err:            &anthropic.Error{StatusCode: http.StatusForbidden, Response: &http.Response{StatusCode: http.StatusForbidden}},
			expectedReturn: false,
			expectedState:  keypool.KeyStateValid,
		},
		{
			// Server errors are not key-specific.
			name:           "500_does_not_mark",
			err:            &anthropic.Error{StatusCode: http.StatusInternalServerError, Response: &http.Response{StatusCode: http.StatusInternalServerError}},
			expectedReturn: false,
			expectedState:  keypool.KeyStateValid,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pool, err := keypool.New(config.ProviderAnthropic, []string{"key-0"}, quartz.NewMock(t), nil)
			require.NoError(t, err)
			key, keyPoolErr := pool.Walker().Next()
			require.Nil(t, keyPoolErr)

			base := &interceptionBase{cred: &credential.CentralizedPool{Pool: pool}, logger: slog.Make()}

			got := base.markKeyOnError(context.Background(), key, tc.err)
			assert.Equal(t, tc.expectedReturn, got)
			assert.Equal(t, tc.expectedState, key.State())
		})
	}
}

func TestWriteUpstreamError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		respErr      *ResponseError
		expectStatus int
		// Empty string means the header should be absent.
		expectRetryAfter string
		// Substring expected in the marshaled body. Empty means no body check.
		expectBodyContains string
	}{
		{
			// Standard error: status and JSON body written.
			name:               "writes_status_and_body",
			respErr:            newResponseError("upstream failed", "api_error", http.StatusBadGateway, 0),
			expectStatus:       http.StatusBadGateway,
			expectBodyContains: `"upstream failed"`,
		},
		{
			// Whole-second retryAfter: emitted as integer seconds.
			name:             "retry_after_in_seconds",
			respErr:          newResponseError("rate limited", "rate_limit_error", http.StatusTooManyRequests, 60*time.Second),
			expectStatus:     http.StatusTooManyRequests,
			expectRetryAfter: "60",
		},
		{
			// 500ms rounds up to Retry-After: 1.
			name:             "retry_after_500ms_rounds_up_to_one",
			respErr:          newResponseError("rate limited", "rate_limit_error", http.StatusTooManyRequests, 500*time.Millisecond),
			expectStatus:     http.StatusTooManyRequests,
			expectRetryAfter: "1",
		},
		{
			// 200ms rounds up to Retry-After: 1.
			name:             "retry_after_200ms_rounds_up_to_one",
			respErr:          newResponseError("rate limited", "rate_limit_error", http.StatusTooManyRequests, 200*time.Millisecond),
			expectStatus:     http.StatusTooManyRequests,
			expectRetryAfter: "1",
		},
		{
			// Negative retryAfter: header omitted.
			name:             "negative_retry_after_omits_header",
			respErr:          newResponseError("rate limited", "rate_limit_error", http.StatusTooManyRequests, -1*time.Second),
			expectStatus:     http.StatusTooManyRequests,
			expectRetryAfter: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := &interceptionBase{logger: slog.Make()}

			w := httptest.NewRecorder()
			base.writeUpstreamError(w, tc.respErr)

			assert.Equal(t, tc.expectStatus, w.Code, "status code")
			assert.Equal(t, "application/json", w.Header().Get("Content-Type"), "Content-Type header")
			assert.Equal(t, tc.expectRetryAfter, w.Header().Get("Retry-After"), "Retry-After header")
			assert.Contains(t, w.Body.String(), `"type":"error"`, "outer error envelope")
			if tc.expectBodyContains != "" {
				assert.Contains(t, w.Body.String(), tc.expectBodyContains, "response body")
			}
		})
	}
}

// TestBedrockMantleIsPassthrough verifies a mantle provider reports the mantle
// protocol, that Model() returns the client's model, and that building the
// upstream service leaves the request body untouched.
func TestBedrockMantleIsPassthrough(t *testing.T) {
	t.Parallel()

	i := &interceptionBase{
		reqPayload: mustMessagesPayload(t,
			`{"model":"anthropic.claude-opus-4-8","max_tokens":10000,"thinking":{"type":"adaptive"},"metadata":{"user_id":"u123"},"context_management":{"type":"auto"}}`),
		bedrock: NewBedrockRuntime(config.AWSBedrock{
			Region:   "us-east-1",
			BaseURL:  "https://bedrock-mantle.us-east-1.api.aws/anthropic",
			Protocol: config.BedrockProtocolMantle,
		}, credentials.NewStaticCredentialsProvider("test-key", "test-secret", "")),
		logger: slog.Make(),
	}

	require.True(t, i.isBedrockMantle())
	require.False(t, i.isBedrockInvokeModel())
	require.Equal(t, "anthropic.claude-opus-4-8", i.Model())

	// newMessagesService dispatches InvokeModel augmentation but skips it for
	// mantle. Building the service must not rewrite the body, and the signing
	// middleware it installs only runs at request time, so reqPayload stays
	// byte-identical here.
	before := string(i.reqPayload)
	_, err := i.newMessagesService(t.Context())
	require.NoError(t, err)
	require.Equal(t, before, string(i.reqPayload))
}

// TestCredentialResolutionContext verifies Bedrock credential resolution is bounded
// and that a streaming response remains live after the resolution bound expires.
func TestCredentialResolutionContext(t *testing.T) {
	t.Parallel()

	t.Run("cancellation and deadline", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name          string
			callerTimeout time.Duration
			cancel        bool
			wantErr       error
		}{
			{name: "caller cancellation", cancel: true, wantErr: context.Canceled},
			{name: "resolution deadline", wantErr: context.DeadlineExceeded},
			{name: "earlier caller deadline", callerTimeout: 5 * time.Second, wantErr: context.DeadlineExceeded},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					called := make(chan context.Context, 1)
					creds := aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
						called <- ctx
						<-ctx.Done()
						return aws.Credentials{}, ctx.Err()
					})
					i := &interceptionBase{bedrock: NewBedrockRuntime(config.AWSBedrock{
						Region:         "us-east-1",
						BaseURL:        "https://bedrock.example",
						Model:          "anthropic.claude-opus-4-8",
						SmallFastModel: "anthropic.claude-haiku-4-5",
					}, creds)}
					ctx := context.Background()
					var cancel context.CancelFunc
					if tt.callerTimeout > 0 {
						//nolint:gocritic // Simulated deadline tests precedence over the credential timeout.
						ctx, cancel = context.WithTimeout(ctx, tt.callerTimeout)
					} else {
						ctx, cancel = context.WithCancel(ctx)
					}
					defer cancel()
					result := make(chan error, 1)
					go func() {
						_, err := i.newMessagesService(ctx)
						result <- err
					}()
					resolvedCtx := <-called
					deadline, ok := resolvedCtx.Deadline()
					require.True(t, ok, "credential resolution must have a deadline")
					remaining := time.Until(deadline)
					require.Greater(t, remaining, time.Duration(0))
					require.LessOrEqual(t, remaining, 30*time.Second)
					if tt.callerTimeout > 0 {
						require.LessOrEqual(t, remaining, tt.callerTimeout)
					}
					switch {
					case tt.cancel:
						cancel()
					case tt.callerTimeout > 0:
						<-time.NewTimer(tt.callerTimeout).C
					default:
						<-time.NewTimer(30 * time.Second).C
					}
					require.ErrorIs(t, <-result, tt.wantErr)
				})
			})
		}
	})

	t.Run("stream survives resolution deadline", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name string
			base func(string, aws.CredentialsProvider) *interceptionBase
		}{
			{
				name: "bedrock invoke model",
				base: func(url string, creds aws.CredentialsProvider) *interceptionBase {
					return &interceptionBase{bedrock: NewBedrockRuntime(config.AWSBedrock{
						Region:         "us-east-1",
						BaseURL:        url,
						Model:          "anthropic.claude-opus-4-8",
						SmallFastModel: "anthropic.claude-haiku-4-5",
					}, creds)}
				},
			},
			{
				name: "bedrock mantle",
				base: func(url string, creds aws.CredentialsProvider) *interceptionBase {
					return &interceptionBase{bedrock: NewBedrockRuntime(config.AWSBedrock{
						Region:   "us-east-1",
						BaseURL:  url,
						Protocol: config.BedrockProtocolMantle,
					}, creds)}
				},
			},
		} {
			t.Run(tt.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					reader, writer := io.Pipe()
					defer reader.Close()
					defer writer.Close()
					var requestCtx context.Context
					transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
						requestCtx = req.Context()
						if req.Body != nil {
							_ = req.Body.Close()
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
							Body:       reader,
						}, nil
					})
					i := tt.base("https://upstream.example", credentials.NewStaticCredentialsProvider("test-key", "test-secret", ""))
					service, err := i.newMessagesService(context.Background(), option.WithHTTPClient(&http.Client{Transport: transport}))
					require.NoError(t, err)
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					stream := service.NewStreaming(ctx, anthropic.MessageNewParams{
						Model: "claude-opus-4-8", MaxTokens: 1,
						Messages: []anthropic.MessageParam{{Role: anthropic.MessageParamRoleUser, Content: []anthropic.ContentBlockParamUnion{anthropic.NewTextBlock("hello")}}},
					})
					done := make(chan bool, 1)
					go func() { done <- stream.Next() }()
					<-time.NewTimer(31 * time.Second).C
					synctest.Wait()
					require.NotNil(t, requestCtx)
					require.NoError(t, requestCtx.Err(), "outgoing streaming request context must remain live")
					_, err = writer.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{}}\n\n"))
					require.NoError(t, err)
					require.True(t, <-done)
					require.NoError(t, stream.Err())
					require.NoError(t, stream.Close())
				})
			})
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// TestAWSMantleOptionsValidation verifies the mantle protocol requires a
// region (it scopes the SigV4 signature) but NOT model fields.
func TestAWSMantleOptionsValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		cfg      config.AWSBedrock
		errorMsg string
	}{
		{
			name: "valid without model fields",
			cfg: config.AWSBedrock{
				Region:   "us-east-1",
				BaseURL:  "https://bedrock-mantle.us-east-1.api.aws/anthropic",
				Protocol: config.BedrockProtocolMantle,
			},
		},
		{
			name: "missing region even with base url",
			cfg: config.AWSBedrock{
				BaseURL:  "https://proxy.internal",
				Protocol: config.BedrockProtocolMantle,
			},
			errorMsg: "region required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			base := &interceptionBase{
				bedrock: NewBedrockRuntime(tt.cfg, credentials.NewStaticCredentialsProvider("test-key", "test-secret", "")),
			}
			opts, err := base.withBedrockMantleOptions(t.Context())
			if tt.errorMsg != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.errorMsg)
			} else {
				require.NoError(t, err)
				require.NotEmpty(t, opts)
			}
		})
	}
}

func TestUnrecordedUsage(t *testing.T) {
	t.Parallel()

	delta := func(t *testing.T, raw string) anthropic.MessageDeltaUsage {
		t.Helper()
		var u anthropic.MessageDeltaUsage
		require.NoError(t, json.Unmarshal([]byte(raw), &u))
		return u
	}

	t.Run("output only", func(t *testing.T) {
		t.Parallel()

		// message_start reported output_tokens 5, message_delta reports the
		// cumulative 61: 56 are left to record.
		recorded := anthropic.Usage{InputTokens: 2, OutputTokens: 5}
		got := unrecordedUsage(&recorded, delta(t, `{"output_tokens":61}`))
		require.Equal(t, anthropic.Usage{OutputTokens: 56}, got)
		require.EqualValues(t, 61, recorded.OutputTokens)
		require.EqualValues(t, 2, recorded.InputTokens, "absent fields are left alone")
	})

	t.Run("server tool turn", func(t *testing.T) {
		t.Parallel()

		// Values from the web search example in Anthropic's streaming docs.
		recorded := anthropic.Usage{InputTokens: 2679, OutputTokens: 3}
		got := unrecordedUsage(&recorded, delta(t, `{"input_tokens":10682,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":510,"server_tool_use":{"web_search_requests":1}}`))
		require.EqualValues(t, 10682-2679, got.InputTokens)
		require.EqualValues(t, 510-3, got.OutputTokens)
		require.EqualValues(t, 1, got.ServerToolUse.WebSearchRequests)
	})

	t.Run("repeated deltas are not summed", func(t *testing.T) {
		t.Parallel()

		var recorded anthropic.Usage
		first := unrecordedUsage(&recorded, delta(t, `{"output_tokens":10}`))
		second := unrecordedUsage(&recorded, delta(t, `{"output_tokens":25}`))
		third := unrecordedUsage(&recorded, delta(t, `{"output_tokens":25}`))
		require.EqualValues(t, 10, first.OutputTokens)
		require.EqualValues(t, 15, second.OutputTokens)
		require.EqualValues(t, 0, third.OutputTokens)
		require.EqualValues(t, 25, recorded.OutputTokens)
	})

	t.Run("a lower cumulative value is ignored", func(t *testing.T) {
		t.Parallel()

		recorded := anthropic.Usage{InputTokens: 100}
		got := unrecordedUsage(&recorded, delta(t, `{"input_tokens":40}`))
		require.EqualValues(t, 0, got.InputTokens)
		require.EqualValues(t, 100, recorded.InputTokens)
	})
}

func TestRecordTokenUsage(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	tests := []struct {
		name          string
		msgID         string
		providerModel anthropic.Model
		usage         anthropic.Usage
		expected      *recorder.TokenUsageRecord
	}{
		{
			name:          "without service tier or extra tokens",
			msgID:         "msg_basic",
			providerModel: "provider-model",
			usage: anthropic.Usage{
				InputTokens:              10,
				OutputTokens:             20,
				CacheReadInputTokens:     3,
				CacheCreationInputTokens: 4,
				ServiceTier:              anthropic.UsageServiceTierStandard,
			},
			expected: &recorder.TokenUsageRecord{
				InterceptionID:        id.String(),
				MsgID:                 "msg_basic",
				ProviderModel:         "provider-model",
				Input:                 10,
				Output:                20,
				CacheReadInputTokens:  3,
				CacheWriteInputTokens: 4,
				Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "standard"},
			},
		},
		{
			name:          "with service tier and all extra tokens",
			msgID:         "msg_full",
			providerModel: "provider-model",
			usage: anthropic.Usage{
				InputTokens:              100,
				OutputTokens:             200,
				CacheReadInputTokens:     30,
				CacheCreationInputTokens: 40,
				ServiceTier:              anthropic.UsageServiceTierPriority,
				ServerToolUse: anthropic.ServerToolUsage{
					WebSearchRequests: 5,
				},
				CacheCreation: anthropic.CacheCreation{
					Ephemeral1hInputTokens: 6,
					Ephemeral5mInputTokens: 7,
				},
			},
			expected: &recorder.TokenUsageRecord{
				InterceptionID:        id.String(),
				MsgID:                 "msg_full",
				ProviderModel:         "provider-model",
				Input:                 100,
				Output:                200,
				CacheReadInputTokens:  30,
				CacheWriteInputTokens: 40,
				ExtraTokenTypes: map[string]int64{
					"web_search_requests":      5,
					"cache_ephemeral_1h_input": 6,
					"cache_ephemeral_5m_input": 7,
				},
				Metadata: recorder.Metadata{
					recorder.MetadataKeyServiceTier: "priority",
				},
			},
		},
		{
			name:  "omits zero extra tokens, service tier and provider model",
			msgID: "msg_partial_extra",
			usage: anthropic.Usage{
				ServerToolUse: anthropic.ServerToolUsage{
					WebSearchRequests: 8,
				},
			},
			expected: &recorder.TokenUsageRecord{
				InterceptionID: id.String(),
				MsgID:          "msg_partial_extra",
				ExtraTokenTypes: map[string]int64{
					"web_search_requests": 8,
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &testutil.MockRecorder{}
			base := &interceptionBase{
				id:       id,
				recorder: rec,
			}
			base.recordTokenUsage(t.Context(), tc.msgID, tc.providerModel, tc.usage)

			usages := rec.RecordedTokenUsages()
			require.Len(t, usages, 1)

			// The record carries the time it was created; the rest of the
			// record is compared verbatim.
			require.False(t, usages[0].CreatedAt.IsZero(), "token usage was not stamped")
			usages[0].CreatedAt = time.Time{}
			require.Equal(t, tc.expected, usages[0])
		})
	}
}

// capturedRequest holds the request seen by a captureNext MiddlewareNext and a
// fully buffered copy of its body.
type capturedRequest struct {
	req  *http.Request
	body []byte
}

// captureNext returns a MiddlewareNext that records the request it receives into
// c, then returns a minimal 200 response.
func captureNext(t *testing.T, c *capturedRequest) option.MiddlewareNext {
	t.Helper()
	return func(r *http.Request) (*http.Response, error) {
		c.req = r
		if r.Body != nil {
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			c.body = b
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
}

// TestBedrockInvokeModelBearerMiddleware verifies that a user-supplied Bedrock
// API key authenticates via Authorization: Bearer, without SigV4 signing, while
// still applying the InvokeModel wire transform (path rewrite, anthropic_version
// injection, anthropic-beta header relocation, model/stream stripping).
func TestBedrockInvokeModelBearerMiddleware(t *testing.T) {
	t.Parallel()

	const token = "bedrock-api-key-abc123" //nolint:gosec // G101: test-only fake credential.

	tests := []struct {
		name       string
		stream     bool
		wantMethod string
	}{
		{name: "blocking", stream: false, wantMethod: "invoke"},
		{name: "streaming", stream: true, wantMethod: "invoke-with-response-stream"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, err := sjson.SetBytes([]byte(`{"max_tokens":1}`), "model", "anthropic.claude-x")
			require.NoError(t, err)
			body, err = sjson.SetBytes(body, "stream", tt.stream)
			require.NoError(t, err)

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
				"https://bedrock-runtime.us-east-1.amazonaws.com/v1/messages", bytes.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("anthropic-beta", "interleaved-thinking-2025-05-14")
			req.Header.Set("User-Agent", "test-agent")

			var c capturedRequest
			//nolint:bodyclose // captureNext returns a synthetic no-op response body.
			_, err = bedrockInvokeModelBearerMiddleware(token)(req, captureNext(t, &c))
			require.NoError(t, err)
			captured, capturedBody := c.req, c.body
			require.NotNil(t, captured)

			// Bearer auth, not SigV4.
			require.Equal(t, "Bearer "+token, captured.Header.Get("Authorization"))
			require.NotContains(t, captured.Header.Get("Authorization"), "AWS4-HMAC-SHA256")
			require.Empty(t, captured.Header.Get("X-Amz-Date"))
			require.Empty(t, captured.Header.Get("X-Amz-Security-Token"))

			// InvokeModel path rewrite.
			require.Equal(t, "/model/anthropic.claude-x/"+tt.wantMethod, captured.URL.Path)

			// Body transform: model & stream stripped, anthropic_version added,
			// anthropic-beta relocated to the body.
			require.False(t, gjson.GetBytes(capturedBody, "model").Exists())
			require.False(t, gjson.GetBytes(capturedBody, "stream").Exists())
			require.Equal(t, bedrock.DefaultVersion, gjson.GetBytes(capturedBody, "anthropic_version").String())
			require.Equal(t, "interleaved-thinking-2025-05-14", gjson.GetBytes(capturedBody, "anthropic_beta.0").String())
			require.Empty(t, captured.Header.Get("anthropic-beta"))

			// PRM attribution appended.
			require.Contains(t, captured.Header.Get("User-Agent"), awssig.PRMUserAgent)
		})
	}
}

// TestWithBedrockBYOKOptions verifies option assembly and validation for the
// BYOK (bearer token) Bedrock paths.
func TestWithBedrockBYOKOptions(t *testing.T) {
	t.Parallel()

	t.Run("InvokeModelOK", func(t *testing.T) {
		t.Parallel()
		base := &interceptionBase{bedrock: &BedrockRuntime{Cfg: config.AWSBedrock{
			Region:         "us-east-1",
			Model:          "anthropic.claude-x",
			SmallFastModel: "anthropic.claude-haiku",
		}}}
		opts, err := base.withBedrockInvokeModelBYOKOptions("tok")
		require.NoError(t, err)
		require.NotEmpty(t, opts)
	})

	t.Run("MantleOK", func(t *testing.T) {
		t.Parallel()
		base := &interceptionBase{bedrock: &BedrockRuntime{Cfg: config.AWSBedrock{
			Region:   "us-east-1",
			BaseURL:  "https://bedrock-mantle.us-east-1.api.aws/anthropic",
			Protocol: config.BedrockProtocolMantle,
		}}}
		opts, err := base.withBedrockMantleBYOKOptions("tok")
		require.NoError(t, err)
		require.NotEmpty(t, opts)
	})

	t.Run("NilRuntime", func(t *testing.T) {
		t.Parallel()
		base := &interceptionBase{}
		_, err := base.withBedrockInvokeModelBYOKOptions("tok")
		require.ErrorContains(t, err, "nil bedrock runtime")
		_, err = base.withBedrockMantleBYOKOptions("tok")
		require.ErrorContains(t, err, "nil bedrock runtime")
	})

	t.Run("InvalidConfig", func(t *testing.T) {
		t.Parallel()
		base := &interceptionBase{bedrock: &BedrockRuntime{Cfg: config.AWSBedrock{}}}
		_, err := base.withBedrockInvokeModelBYOKOptions("tok")
		require.Error(t, err)
	})
}
