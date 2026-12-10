package chatopenai_test

import (
	"reflect"
	"strings"
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chatopenai"
	"github.com/coder/coder/v2/codersdk"
)

func ptr[T any](v T) *T { return &v }

func TestProviderOptionsFromChatConfig(t *testing.T) {
	t.Parallel()

	t.Run("ChatCompletions", func(t *testing.T) {
		t.Parallel()
		opts := &codersdk.ChatModelOpenAIProviderOptions{
			LogitBias: map[string]int64{"50256": -10}, LogProbs: ptr(true), TopLogProbs: ptr(int64(3)),
			ParallelToolCalls: ptr(true), User: ptr(" user-1 "), MaxCompletionTokens: ptr(int64(4096)),
			TextVerbosity: ptr(" High "), Prediction: map[string]any{"type": "content"},
			Store: ptr(false), Metadata: map[string]any{"feature": "chat"},
			PromptCacheKey: ptr(" cache-key "), SafetyIdentifier: ptr(" safety-id "),
			ServiceTier: ptr(" priority "), StructuredOutputs: ptr(true),
		}
		got := chatopenai.ProviderOptionsFromChatConfig(chatopenai.TransportChatCompletions, opts).(*fantasyopenai.ProviderOptions)
		require.Equal(t, opts.LogitBias, got.LogitBias)
		require.Same(t, opts.LogProbs, got.LogProbs)
		require.Same(t, opts.TopLogProbs, got.TopLogProbs)
		require.Same(t, opts.ParallelToolCalls, got.ParallelToolCalls)
		require.Equal(t, "user-1", *got.User)
		require.Nil(t, got.ReasoningEffort)
		require.Same(t, opts.MaxCompletionTokens, got.MaxCompletionTokens)
		require.Equal(t, "High", *got.TextVerbosity)
		require.Equal(t, opts.Prediction, got.Prediction)
		require.Same(t, opts.Store, got.Store)
		require.Equal(t, opts.Metadata, got.Metadata)
		require.Equal(t, "cache-key", *got.PromptCacheKey)
		require.Equal(t, "safety-id", *got.SafetyIdentifier)
		require.Equal(t, "priority", *got.ServiceTier)
		require.Same(t, opts.StructuredOutputs, got.StructuredOutputs)
	})

	t.Run("Responses", func(t *testing.T) {
		t.Parallel()
		opts := &codersdk.ChatModelOpenAIProviderOptions{
			Include:      []string{string(fantasyopenai.IncludeFileSearchCallResults), "unsupported"},
			Instructions: ptr(" instructions "), LogProbs: ptr(true), TopLogProbs: ptr(int64(5)),
			MaxToolCalls: ptr(int64(8)), Metadata: map[string]any{"scope": "unit"},
			ParallelToolCalls: ptr(false), PromptCacheKey: ptr(" prompt-cache "),
			ReasoningSummary: ptr(" auto "), SafetyIdentifier: ptr(" safety "),
			ServiceTier: ptr(" FLEX "), StrictJSONSchema: ptr(true),
			TextVerbosity: ptr(" MEDIUM "), User: ptr(" user-2 "),
		}
		got := chatopenai.ProviderOptionsFromChatConfig(chatopenai.TransportResponses, opts).(*fantasyopenai.ResponsesProviderOptions)
		require.Equal(t, []fantasyopenai.IncludeType{fantasyopenai.IncludeFileSearchCallResults, fantasyopenai.IncludeReasoningEncryptedContent}, got.Include)
		require.Equal(t, "instructions", *got.Instructions)
		require.Equal(t, int64(5), got.Logprobs)
		require.Same(t, opts.MaxToolCalls, got.MaxToolCalls)
		require.Equal(t, opts.Metadata, got.Metadata)
		require.Same(t, opts.ParallelToolCalls, got.ParallelToolCalls)
		require.Equal(t, "prompt-cache", *got.PromptCacheKey)
		require.Nil(t, got.ReasoningEffort)
		require.Equal(t, "auto", *got.ReasoningSummary)
		require.Equal(t, "safety", *got.SafetyIdentifier)
		require.Equal(t, fantasyopenai.ServiceTierFlex, *got.ServiceTier)
		require.Same(t, opts.StrictJSONSchema, got.StrictJSONSchema)
		require.True(t, *got.Store)
		require.Equal(t, fantasyopenai.TextVerbosityMedium, *got.TextVerbosity)
		require.Equal(t, "user-2", *got.User)
	})

	t.Run("TransportParity", func(t *testing.T) {
		t.Parallel()
		support := map[string][2]bool{ // [responses, chatCompletions]
			"include": {true, false}, "instructions": {true, false}, "logit_bias": {false, true},
			"log_probs": {true, true}, "top_log_probs": {true, true}, "max_tool_calls": {true, false},
			"parallel_tool_calls": {true, true}, "user": {true, true}, "reasoning_summary": {true, false},
			"reasoning_mode": {false, false}, "max_completion_tokens": {false, true},
			"text_verbosity": {true, true}, "prediction": {false, true}, "store": {true, true},
			"metadata": {true, true}, "prompt_cache_key": {true, true}, "safety_identifier": {true, true},
			"service_tier": {true, true}, "structured_outputs": {false, true}, "strict_json_schema": {true, false},
			"web_search_enabled": {false, false}, "search_context_size": {false, false}, "allowed_domains": {false, false},
		}
		sampled := codersdk.ChatModelOpenAIProviderOptions{
			Include: []string{string(fantasyopenai.IncludeFileSearchCallResults)}, Instructions: ptr("instructions"),
			LogitBias: map[string]int64{"50256": -10}, LogProbs: ptr(true), TopLogProbs: ptr(int64(3)),
			MaxToolCalls: ptr(int64(8)), ParallelToolCalls: ptr(true), User: ptr("u1"),
			ReasoningSummary: ptr("auto"), ReasoningMode: ptr("pro"), MaxCompletionTokens: ptr(int64(4096)),
			TextVerbosity: ptr("high"), Prediction: map[string]any{"type": "content"}, Store: ptr(false),
			Metadata: map[string]any{"scope": "unit"}, PromptCacheKey: ptr("k"), SafetyIdentifier: ptr("s"),
			ServiceTier: ptr("default"), StructuredOutputs: ptr(true), StrictJSONSchema: ptr(true),
			WebSearchEnabled: ptr(true), SearchContextSize: ptr("low"), AllowedDomains: []string{"example.com"},
		}
		typ := reflect.TypeOf(sampled)
		require.Len(t, support, typ.NumField())
		baseResp := chatopenai.ProviderOptionsFromChatConfig(chatopenai.TransportResponses, &codersdk.ChatModelOpenAIProviderOptions{})
		baseComp := chatopenai.ProviderOptionsFromChatConfig(chatopenai.TransportChatCompletions, &codersdk.ChatModelOpenAIProviderOptions{})
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			want, ok := support[name]
			require.True(t, ok, "missing field %s", name)
			sample := reflect.ValueOf(sampled).Field(i)
			require.False(t, sample.IsZero(), "zero sample for %s", name)
			o := &codersdk.ChatModelOpenAIProviderOptions{}
			reflect.ValueOf(o).Elem().Field(i).Set(sample)
			require.Equal(t, want[0], !reflect.DeepEqual(baseResp, chatopenai.ProviderOptionsFromChatConfig(chatopenai.TransportResponses, o)), "responses:%s", name)
			require.Equal(t, want[1], !reflect.DeepEqual(baseComp, chatopenai.ProviderOptionsFromChatConfig(chatopenai.TransportChatCompletions, o)), "completions:%s", name)
		}
	})
}

func TestOptionHelpersAndTransport(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		v    *string
		want *fantasyopenai.TextVerbosity
	}{
		{nil, nil}, {ptr("  "), nil}, {ptr("verbose"), nil},
		{ptr(" low "), ptr(fantasyopenai.TextVerbosityLow)},
		{ptr(" MEDIUM "), ptr(fantasyopenai.TextVerbosityMedium)},
		{ptr("high"), ptr(fantasyopenai.TextVerbosityHigh)},
	} {
		require.Equal(t, tc.want, chatopenai.TextVerbosityFromChat(tc.v))
	}

	require.Nil(t, chatopenai.IncludeFromChat(nil))
	require.Equal(t, []fantasyopenai.IncludeType{}, chatopenai.IncludeFromChat([]string{}))
	require.Equal(t, []fantasyopenai.IncludeType{
		fantasyopenai.IncludeReasoningEncryptedContent, fantasyopenai.IncludeFileSearchCallResults, fantasyopenai.IncludeMessageOutputTextLogprobs,
	}, chatopenai.IncludeFromChat([]string{
		" " + string(fantasyopenai.IncludeReasoningEncryptedContent) + " ",
		string(fantasyopenai.IncludeFileSearchCallResults), "unsupported", string(fantasyopenai.IncludeMessageOutputTextLogprobs),
	}))

	require.Equal(t, []fantasyopenai.IncludeType{fantasyopenai.IncludeReasoningEncryptedContent}, chatopenai.EnsureResponseIncludes(nil))
	require.Equal(t, []fantasyopenai.IncludeType{fantasyopenai.IncludeReasoningEncryptedContent}, chatopenai.EnsureResponseIncludes([]fantasyopenai.IncludeType{}))
	require.Equal(t, []fantasyopenai.IncludeType{fantasyopenai.IncludeFileSearchCallResults, fantasyopenai.IncludeReasoningEncryptedContent},
		chatopenai.EnsureResponseIncludes([]fantasyopenai.IncludeType{fantasyopenai.IncludeFileSearchCallResults}))
	require.Equal(t, []fantasyopenai.IncludeType{fantasyopenai.IncludeReasoningEncryptedContent, fantasyopenai.IncludeFileSearchCallResults},
		chatopenai.EnsureResponseIncludes([]fantasyopenai.IncludeType{fantasyopenai.IncludeReasoningEncryptedContent, fantasyopenai.IncludeFileSearchCallResults}))

	for _, tc := range []struct {
		v    *string
		want *fantasyopenai.ServiceTier
	}{
		{nil, nil}, {ptr("  "), nil}, {ptr("fast"), nil},
		{ptr(" auto "), ptr(fantasyopenai.ServiceTierAuto)},
		{ptr(" FLEX "), ptr(fantasyopenai.ServiceTierFlex)},
		{ptr("priority"), ptr(fantasyopenai.ServiceTierPriority)},
		{ptr("default"), ptr(fantasyopenai.ServiceTier("default"))},
		{ptr(" Scale "), ptr(fantasyopenai.ServiceTier("scale"))},
	} {
		require.Equal(t, tc.want, chatopenai.ServiceTierFromChat(tc.v))
	}

	require.Nil(t, chatopenai.ResponsesLogProbsFromChatConfig(nil))
	require.Nil(t, chatopenai.ResponsesLogProbsFromChatConfig(&codersdk.ChatModelOpenAIProviderOptions{}))
	require.Equal(t, true, chatopenai.ResponsesLogProbsFromChatConfig(&codersdk.ChatModelOpenAIProviderOptions{LogProbs: ptr(true)}))
	require.Equal(t, int64(4), chatopenai.ResponsesLogProbsFromChatConfig(&codersdk.ChatModelOpenAIProviderOptions{TopLogProbs: ptr(int64(4))}))
	require.Equal(t, int64(4), chatopenai.ResponsesLogProbsFromChatConfig(&codersdk.ChatModelOpenAIProviderOptions{LogProbs: ptr(true), TopLogProbs: ptr(int64(4))}))

	for _, tc := range []struct {
		model string
		want  bool
	}{
		{"", false}, {"o", false}, {"o1", true}, {"o1-mini", true}, {"o3.5", true},
		{"o10-preview", true}, {"oabc", false}, {"ox", false}, {"o1preview", false}, {"gpt-5", false}, {"O1", false},
	} {
		require.Equal(t, tc.want, chatopenai.IsReasoningModel(tc.model), tc.model)
	}

	for _, tc := range []struct {
		prov, model string
		ovr         *bool
		want        chatopenai.Transport
	}{
		{fantasyopenai.Name, "gpt-4o", nil, chatopenai.TransportResponses},
		{fantasyopenai.Name, "babbage-002", nil, chatopenai.TransportChatCompletions},
		{fantasyopenai.Name, "babbage-002", ptr(true), chatopenai.TransportResponses},
		{fantasyopenai.Name, "gpt-4o", ptr(false), chatopenai.TransportChatCompletions},
		{fantasyopenai.Name, "gpt-6-astra", nil, chatopenai.TransportResponses},
		{fantasyopenai.Name, "gpt-6-astra-2026-09-03", nil, chatopenai.TransportResponses},
		{fantasyopenai.Name, "gpt-6-astra", ptr(false), chatopenai.TransportChatCompletions},
		{fantasyopenaicompat.Name, "gpt-4o", ptr(true), chatopenai.TransportChatCompletions},
		{"anthropic", "claude-sonnet-4-5", ptr(true), chatopenai.TransportNotApplicable},
	} {
		require.Equal(t, tc.want, chatopenai.TransportFor(tc.prov, tc.model, tc.ovr))
	}
	require.True(t, chatopenai.TransportResponses.UsesResponses())
	require.False(t, chatopenai.TransportChatCompletions.UsesResponses())
	require.False(t, chatopenai.TransportNotApplicable.UsesResponses())
	require.Panics(t, func() { _ = chatopenai.TransportInvalid.UsesResponses() })
}

func TestValidateReasoningModeAndWebSearchTool(t *testing.T) {
	t.Parallel()

	proCfg := func(oc *codersdk.ChatModelOpenAIConfig) *codersdk.ChatModelCallConfig {
		return &codersdk.ChatModelCallConfig{
			OpenAIConfig:    oc,
			ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ReasoningMode: ptr("pro")}},
		}
	}
	require.NoError(t, chatopenai.ValidateReasoningMode("openai", nil))
	require.NoError(t, chatopenai.ValidateReasoningMode("azure", &codersdk.ChatModelCallConfig{}))
	require.NoError(t, chatopenai.ValidateReasoningMode("anthropic", &codersdk.ChatModelCallConfig{ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{}}}))
	require.NoError(t, chatopenai.ValidateReasoningMode("openai", proCfg(nil)))
	require.NoError(t, chatopenai.ValidateReasoningMode("openai", proCfg(&codersdk.ChatModelOpenAIConfig{UseResponsesAPI: ptr(true)})))
	off := proCfg(nil)
	off.Capabilities.Reasoning = ptr(false)
	require.NoError(t, chatopenai.ValidateReasoningMode("openai", off))
	require.ErrorContains(t, chatopenai.ValidateReasoningMode("openai", proCfg(&codersdk.ChatModelOpenAIConfig{UseResponsesAPI: ptr(false)})), "requires the Responses API")
	for _, mode := range []string{"standard", "", "PRO", " pro ", "turbo"} {
		c := proCfg(nil)
		*c.ProviderOptions.OpenAI.ReasoningMode = mode
		require.ErrorContains(t, chatopenai.ValidateReasoningMode("openai", c), "must be pro")
	}
	for _, prov := range []string{"azure", "anthropic", "openai-compat", "bedrock", ""} {
		require.ErrorContains(t, chatopenai.ValidateReasoningMode(prov, proCfg(nil)), "requires an OpenAI provider")
	}

	for _, o := range []*codersdk.ChatModelOpenAIProviderOptions{nil, {}, {WebSearchEnabled: ptr(false)}} {
		tool, ok := chatopenai.WebSearchTool(o)
		require.False(t, ok)
		require.Nil(t, tool)
	}
	for _, tc := range []struct {
		opts *codersdk.ChatModelOpenAIProviderOptions
		want map[string]any
	}{
		{&codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: ptr(true)}, map[string]any{}},
		{&codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: ptr(true), SearchContextSize: ptr("high")}, map[string]any{"search_context_size": "high"}},
		{&codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: ptr(true), AllowedDomains: []string{"example.com", "coder.com"}}, map[string]any{"allowed_domains": []string{"example.com", "coder.com"}}},
		{&codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: ptr(true), SearchContextSize: ptr("high"), AllowedDomains: []string{"example.com", "coder.com"}}, map[string]any{"search_context_size": "high", "allowed_domains": []string{"example.com", "coder.com"}}},
	} {
		tool, ok := chatopenai.WebSearchTool(tc.opts)
		require.True(t, ok)
		pt := tool.(fantasy.ProviderDefinedTool)
		require.Equal(t, "web_search", pt.ID)
		require.Equal(t, "web_search", pt.Name)
		require.Equal(t, tc.want, pt.Args)
	}
}
