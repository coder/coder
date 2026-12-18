package chatprovider

import (
	"testing"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasygoogle "charm.land/fantasy/providers/google"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/modelcaps"
	"github.com/coder/coder/v2/codersdk"
)

func TestApplyReasoningEffort(t *testing.T) {
	t.Parallel()

	t.Run("CreatesOpenAIResponsesEntry", func(t *testing.T) {
		t.Parallel()

		got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-5"}, nil), nil, new(codersdk.ChatModelReasoningEffortHigh))
		providerOptions, ok := got[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
		require.True(t, ok, "%T", got[fantasyopenai.Name])
		require.NotNil(t, providerOptions.ReasoningEffort)
		require.Equal(t, fantasyopenai.ReasoningEffortHigh, *providerOptions.ReasoningEffort)
	})

	t.Run("PreservesOpenAIResponsesEntry", func(t *testing.T) {
		t.Parallel()

		options := fantasy.ProviderOptions{
			fantasyopenai.Name: &fantasyopenai.ResponsesProviderOptions{
				Instructions: new("answer briefly"),
				Store:        new(true),
			},
		}
		got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-5"}, nil), options, new(codersdk.ChatModelReasoningEffortHigh))
		providerOptions, ok := got[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
		require.True(t, ok, "%T", got[fantasyopenai.Name])
		require.Same(t, options[fantasyopenai.Name], providerOptions)
		require.Equal(t, "answer briefly", *providerOptions.Instructions)
		require.True(t, *providerOptions.Store)
		require.Equal(t, fantasyopenai.ReasoningEffortHigh, *providerOptions.ReasoningEffort)
	})

	t.Run("PreservesOpenAILegacyEntry", func(t *testing.T) {
		t.Parallel()

		options := fantasy.ProviderOptions{
			fantasyopenai.Name: &fantasyopenai.ProviderOptions{
				User:              new("user"),
				ParallelToolCalls: new(true),
			},
		}
		got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-4"}, nil), options, new(codersdk.ChatModelReasoningEffortHigh))
		providerOptions, ok := got[fantasyopenai.Name].(*fantasyopenai.ProviderOptions)
		require.True(t, ok, "%T", got[fantasyopenai.Name])
		require.Same(t, options[fantasyopenai.Name], providerOptions)
		require.Equal(t, "user", *providerOptions.User)
		require.True(t, *providerOptions.ParallelToolCalls)
		require.Equal(t, fantasyopenai.ReasoningEffortHigh, *providerOptions.ReasoningEffort)
	})

	tests := []struct {
		name     string
		provider string
		options  fantasy.ProviderOptions
		assert   func(*testing.T, fantasy.ProviderOptions)
	}{
		{
			name:     "CreatesAnthropicEntry",
			provider: fantasyanthropic.Name,
			assert: func(t *testing.T, got fantasy.ProviderOptions) {
				providerOptions, ok := got[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions)
				require.True(t, ok, "%T", got[fantasyanthropic.Name])
				require.NotNil(t, providerOptions.Effort)
				require.Equal(t, fantasyanthropic.EffortHigh, *providerOptions.Effort)
			},
		},
		{
			name:     "PreservesAnthropicEntry",
			provider: fantasyanthropic.Name,
			options:  fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ProviderOptions{SendReasoning: new(true)}},
			assert: func(t *testing.T, got fantasy.ProviderOptions) {
				providerOptions := got[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions)
				require.True(t, *providerOptions.SendReasoning)
				require.Equal(t, fantasyanthropic.EffortHigh, *providerOptions.Effort)
			},
		},
		{
			name:     "CreatesOpenAICompatEntry",
			provider: fantasyopenaicompat.Name,
			assert: func(t *testing.T, got fantasy.ProviderOptions) {
				providerOptions, ok := got[fantasyopenaicompat.Name].(*fantasyopenaicompat.ProviderOptions)
				require.True(t, ok, "%T", got[fantasyopenaicompat.Name])
				require.NotNil(t, providerOptions.ReasoningEffort)
				require.Equal(t, fantasyopenai.ReasoningEffortHigh, *providerOptions.ReasoningEffort)
			},
		},
		{
			name:     "PreservesOpenAICompatEntry",
			provider: fantasyopenaicompat.Name,
			options:  fantasy.ProviderOptions{fantasyopenaicompat.Name: &fantasyopenaicompat.ProviderOptions{User: new("user")}},
			assert: func(t *testing.T, got fantasy.ProviderOptions) {
				providerOptions := got[fantasyopenaicompat.Name].(*fantasyopenaicompat.ProviderOptions)
				require.Equal(t, "user", *providerOptions.User)
				require.Equal(t, fantasyopenai.ReasoningEffortHigh, *providerOptions.ReasoningEffort)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: tt.provider}, nil), tt.options, new(codersdk.ChatModelReasoningEffortHigh))
			tt.assert(t, got)
		})
	}
}

func TestReasoningEfforts_AcceptedLevels(t *testing.T) {
	t.Parallel()

	scale := codersdk.ChatModelReasoningEffortValues()
	row := func(capabilities modelcaps.Capabilities) modelReasoning {
		return modelReasoning{Capabilities: capabilities, Known: true}
	}
	gemini := func(model modelReasoning) modelReasoning {
		model.Gemini = true
		return model
	}
	lowAndHigh := row(modelcaps.Capabilities{Reasoning: true, ReasoningEfforts: []string{"low", "high"}})
	doesNotReason := row(modelcaps.Capabilities{})
	budget := func(minTokens int64) modelReasoning {
		return row(modelcaps.Capabilities{Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{Min: minTokens}})
	}

	tests := []struct {
		name         string
		model        modelReasoning
		capabilities codersdk.ChatModelCapabilities
		want         []string
	}{
		{name: "RowLevelsOfGeminiModel", model: gemini(lowAndHigh), want: []string{"low", "high"}},
		{name: "RowWithNoLevelsTakesTheScale", model: budget(1024), want: scale},
		{name: "ModelThatDoesNotReason", model: doesNotReason},
		{name: "GeminiModelThatDoesNotReason", model: gemini(doesNotReason)},
		{
			name:         "ReasoningOnOverTheRow",
			model:        doesNotReason,
			capabilities: codersdk.ChatModelCapabilities{Reasoning: new(true)},
			want:         scale,
		},
		{
			name:         "ReasoningOnOverTheRowOfGeminiModel",
			model:        gemini(doesNotReason),
			capabilities: codersdk.ChatModelCapabilities{Reasoning: new(true)},
			want:         []string{"low", "medium", "high"},
		},
		{
			name:         "ListOverRowThatDoesNotReason",
			model:        doesNotReason,
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"medium"}},
			want:         []string{"medium"},
		},
		{
			name:         "ListOverRowLevels",
			model:        lowAndHigh,
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"medium"}},
			want:         []string{"medium"},
		},
		{name: "GeminiBudgetFromZero", model: gemini(budget(0)), want: []string{"none", "low", "medium", "high"}},
		{name: "GeminiBudgetAboveZero", model: gemini(budget(128)), want: []string{"low", "medium", "high"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := reasoningEfforts(tt.model, codersdk.ChatModelCallConfig{
				ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("none"), Max: new("max")},
				Capabilities:    tt.capabilities,
			})
			require.Equal(t, tt.want, got.Selectable)
		})
	}
}

func TestGoogleThinkingLevel(t *testing.T) {
	t.Parallel()

	want := map[string]fantasygoogle.ThinkingLevel{
		codersdk.ChatModelReasoningEffortNone:    fantasygoogle.ThinkingLevelMinimal,
		codersdk.ChatModelReasoningEffortMinimal: fantasygoogle.ThinkingLevelMinimal,
		codersdk.ChatModelReasoningEffortLow:     fantasygoogle.ThinkingLevelLow,
		codersdk.ChatModelReasoningEffortMedium:  fantasygoogle.ThinkingLevelMedium,
		codersdk.ChatModelReasoningEffortHigh:    fantasygoogle.ThinkingLevelHigh,
		codersdk.ChatModelReasoningEffortXHigh:   fantasygoogle.ThinkingLevelXHigh,
		codersdk.ChatModelReasoningEffortMax:     fantasygoogle.ThinkingLevelXHigh,
	}
	for _, effort := range codersdk.ChatModelReasoningEffortValues() {
		require.Contains(t, want, effort, "effort %q missing an expected Google thinking level", effort)
		require.Equal(t, want[effort], googleThinkingLevel(effort), "effort %q", effort)
	}
}
