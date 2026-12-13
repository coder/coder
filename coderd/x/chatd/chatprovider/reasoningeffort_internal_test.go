//nolint:testpackage // These tests cover the unexported applyReasoningEffort.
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
	"github.com/coder/coder/v2/codersdk"
)

func TestApplyReasoningEffort(t *testing.T) {
	t.Parallel()

	t.Run("CreatesOpenAIResponsesEntry", func(t *testing.T) {
		t.Parallel()

		got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-5"}, nil), nil, nil, new(codersdk.ChatModelReasoningEffortHigh))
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
		got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-5"}, nil), options, nil, new(codersdk.ChatModelReasoningEffortHigh))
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
		got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-4"}, nil), options, nil, new(codersdk.ChatModelReasoningEffortHigh))
		providerOptions, ok := got[fantasyopenai.Name].(*fantasyopenai.ProviderOptions)
		require.True(t, ok, "%T", got[fantasyopenai.Name])
		require.Same(t, options[fantasyopenai.Name], providerOptions)
		require.Equal(t, "user", *providerOptions.User)
		require.True(t, *providerOptions.ParallelToolCalls)
		require.Equal(t, fantasyopenai.ReasoningEffortHigh, *providerOptions.ReasoningEffort)
	})

	t.Run("ClampsUnsupportedGPT6Efforts", func(t *testing.T) {
		t.Parallel()

		for _, model := range []Model{
			NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-6-astra"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-6.1-sol"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-6.2-astra"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-6.2-sol"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "gpt-6.3-astra"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: "GPT-6-Astra-2026-09-03"}, nil),
		} {
			for effort, want := range map[string]fantasyopenai.ReasoningEffort{
				codersdk.ChatModelReasoningEffortNone:    fantasyopenai.ReasoningEffortLow,
				codersdk.ChatModelReasoningEffortMinimal: fantasyopenai.ReasoningEffortLow,
				codersdk.ChatModelReasoningEffortLow:     fantasyopenai.ReasoningEffortLow,
				codersdk.ChatModelReasoningEffortMax:     fantasyopenai.ReasoningEffortMax,
			} {
				got := applyReasoningEffort(model, nil, nil, &effort)
				providerOptions, ok := got[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
				require.True(t, ok, "%T", got[fantasyopenai.Name])
				require.Equal(t, want, *providerOptions.ReasoningEffort, "model %q effort %q", model.ModelID(), effort)
			}
		}

		// Other OpenAI models keep the caller's value.
		for _, modelID := range []string{"gpt-5.6-sol", "gpt-6-sol", "gpt-6.1-terra"} {
			model := NewModel(&chattest.FakeModel{ProviderName: fantasyopenai.Name, ModelName: modelID}, nil)
			got := applyReasoningEffort(model, nil, nil, new(codersdk.ChatModelReasoningEffortNone))
			require.Equal(t, fantasyopenai.ReasoningEffortNone, *got[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions).ReasoningEffort, "model %q", modelID)
		}
	})

	t.Run("ClampsNoneForClaude55Models", func(t *testing.T) {
		t.Parallel()

		for _, model := range []Model{
			NewModel(&chattest.FakeModel{ProviderName: fantasyanthropic.Name, ModelName: "claude-opus-5-5"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyanthropic.Name, ModelName: "global.anthropic.claude-opus-5-5"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyanthropic.Name, ModelName: "claude-sonnet-5-5"}, nil),
			NewModel(&chattest.FakeModel{ProviderName: fantasyanthropic.Name, ModelName: "global.anthropic.claude-sonnet-5-5"}, nil),
		} {
			for effort, want := range map[string]fantasyanthropic.Effort{
				codersdk.ChatModelReasoningEffortNone: fantasyanthropic.EffortLow,
				codersdk.ChatModelReasoningEffortLow:  fantasyanthropic.EffortLow,
				codersdk.ChatModelReasoningEffortMax:  fantasyanthropic.EffortMax,
			} {
				got := applyReasoningEffort(model, nil, nil, &effort)
				providerOptions, ok := got[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions)
				require.True(t, ok, "%T", got[fantasyanthropic.Name])
				require.Equal(t, want, *providerOptions.Effort, "model %q effort %q", model.ModelID(), effort)
			}
		}

		// Other Claude models keep none.
		opus5 := NewModel(&chattest.FakeModel{ProviderName: fantasyanthropic.Name, ModelName: "claude-opus-5"}, nil)
		got := applyReasoningEffort(opus5, nil, nil, new(codersdk.ChatModelReasoningEffortNone))
		require.Equal(t, fantasyanthropic.EffortNone, *got[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions).Effort)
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
			got := applyReasoningEffort(NewModel(&chattest.FakeModel{ProviderName: tt.provider}, nil), tt.options, nil, new(codersdk.ChatModelReasoningEffortHigh))
			tt.assert(t, got)
		})
	}

	t.Run("OpenAICompatClampsGeminiEffort", func(t *testing.T) {
		t.Parallel()

		got := applyReasoningEffort(
			NewModel(&chattest.FakeModel{ProviderName: fantasyopenaicompat.Name, ModelName: "gemini-3-pro-preview"}, nil),
			nil,
			nil,
			new(codersdk.ChatModelReasoningEffortMedium),
		)
		providerOptions, ok := got[fantasyopenaicompat.Name].(*fantasyopenaicompat.ProviderOptions)
		require.True(t, ok, "%T", got[fantasyopenaicompat.Name])
		require.NotNil(t, providerOptions.ReasoningEffort)
		require.Equal(t, fantasyopenai.ReasoningEffortHigh, *providerOptions.ReasoningEffort)
	})
}

func TestGoogleCompatReasoningEffort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		modelID   string
		reasoning *bool
		effort    string
		want      string
		wantOK    bool
	}{
		// Gemini 3.1 Pro supports LOW/MEDIUM/HIGH; Google rejects
		// out-of-range values instead of clamping.
		{modelID: "gemini-3.1-pro-preview", effort: "none", want: "low", wantOK: true},
		{modelID: "gemini-3.1-pro-preview", effort: "minimal", want: "low", wantOK: true},
		{modelID: "gemini-3.1-pro-preview", effort: "low", want: "low", wantOK: true},
		{modelID: "gemini-3.1-pro-preview", effort: "medium", want: "medium", wantOK: true},
		{modelID: "gemini-3.1-pro-preview", effort: "high", want: "high", wantOK: true},
		{modelID: "gemini-3.1-pro-preview", effort: "xhigh", want: "high", wantOK: true},
		{modelID: "gemini-3.1-pro-preview", effort: "max", want: "high", wantOK: true},
		// Gemini 3.0 Pro supports only LOW/HIGH.
		{modelID: "gemini-3-pro-preview", effort: "medium", want: "high", wantOK: true},
		{modelID: "gemini-3-pro-preview", effort: "minimal", want: "low", wantOK: true},
		// The Gemini 3 Flash family supports all four levels through 3.6.
		{modelID: "gemini-3-flash-preview", effort: "minimal", want: "minimal", wantOK: true},
		{modelID: "gemini-3-flash-preview", effort: "medium", want: "medium", wantOK: true},
		{modelID: "gemini-3-flash-preview", effort: "max", want: "high", wantOK: true},
		{modelID: "gemini-3.6-flash", effort: "none", want: "minimal", wantOK: true},
		// Gemini 3.7 Flash dropped MINIMAL, so the lowest efforts clamp
		// up to low instead of failing the request.
		{modelID: "gemini-3.7-flash", effort: "none", want: "low", wantOK: true},
		{modelID: "gemini-3.7-flash", effort: "minimal", want: "low", wantOK: true},
		{modelID: "gemini-3.7-flash", effort: "medium", want: "medium", wantOK: true},
		// Pre-Gemini-3 models accept none/low/medium/high; none stays
		// usable on Flash but clamps to low on Pro, which cannot
		// disable thinking.
		{modelID: "gemini-2.5-flash", effort: "none", want: "none", wantOK: true},
		{modelID: "gemini-2.5-flash", effort: "minimal", want: "low", wantOK: true},
		{modelID: "gemini-2.5-flash", effort: "medium", want: "medium", wantOK: true},
		{modelID: "gemini-2.5-flash", effort: "xhigh", want: "high", wantOK: true},
		{modelID: "gemini-2.5-pro", effort: "none", want: "low", wantOK: true},
		{modelID: "gemini-2.5-pro", effort: "high", want: "high", wantOK: true},
		// Gemini 4 Neon and Hydrogen add XHIGH, which both xhigh and max
		// reach; Argon and Carbon reject XHIGH and stay clamped to high.
		{modelID: "gemini-4-neon", effort: "high", want: "high", wantOK: true},
		{modelID: "gemini-4-neon", effort: "xhigh", want: "xhigh", wantOK: true},
		{modelID: "google/gemini-4-neon", effort: "max", want: "xhigh", wantOK: true},
		{modelID: "gemini-4-hydrogen", effort: "xhigh", want: "xhigh", wantOK: true},
		{modelID: "gemini-4-argon", effort: "xhigh", want: "high", wantOK: true},
		{modelID: "gemini-4-carbon", effort: "xhigh", want: "high", wantOK: true},
		// An unknown effort keeps the HIGH fallback instead of reaching XHIGH.
		{modelID: "gemini-4-neon", effort: "unknown", want: "high", wantOK: true},
		// A Gemini model the name rules do not know takes the pre-Gemini-3
		// values. Once the admin says it reasons, none clamps up to low.
		{modelID: "gemini-robotics-er-2-preview", effort: "none", want: "none", wantOK: true},
		{modelID: "gemini-robotics-er-2-preview", reasoning: new(true), effort: "none", want: "low", wantOK: true},
		// Model ID prefixes used by gateways and the Google API.
		{modelID: "models/gemini-3.1-pro-preview", effort: "xhigh", want: "high", wantOK: true},
		{modelID: "google/gemini-3.1-pro-preview", effort: "xhigh", want: "high", wantOK: true},
		// Non-Gemini models keep the caller's effort untouched.
		{modelID: "gpt-5", effort: "xhigh", wantOK: false},
		{modelID: "deepseek/deepseek-v4", effort: "high", wantOK: false},
		{modelID: "", effort: "high", wantOK: false},
	}

	for _, tt := range tests {
		name := tt.modelID + "/" + tt.effort
		if tt.reasoning != nil {
			name += "/reasoning"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := googleCompatReasoningEffort(tt.modelID, tt.reasoning, tt.effort)
			require.Equal(t, tt.wantOK, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestGoogleSupportedThinkingLevels(t *testing.T) {
	t.Parallel()

	minimal := fantasygoogle.ThinkingLevelMinimal
	low := fantasygoogle.ThinkingLevelLow
	medium := fantasygoogle.ThinkingLevelMedium
	high := fantasygoogle.ThinkingLevelHigh
	xhigh := fantasygoogle.ThinkingLevelXHigh

	tests := []struct {
		modelID string
		want    []fantasygoogle.ThinkingLevel
	}{
		{modelID: "gemini-3-flash-preview", want: []fantasygoogle.ThinkingLevel{minimal, low, medium, high}},
		{modelID: "gemini-3.5-flash", want: []fantasygoogle.ThinkingLevel{minimal, low, medium, high}},
		{modelID: "gemini-3.5-flash-lite", want: []fantasygoogle.ThinkingLevel{minimal, low, medium, high}},
		{modelID: "gemini-3.6-flash", want: []fantasygoogle.ThinkingLevel{minimal, low, medium, high}},
		{modelID: "gemini-3.7-flash", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "models/gemini-3.7-flash", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: " Gemini-4-Flash ", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-flash-latest", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-flash-lite-latest", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-3-pro-preview", want: []fantasygoogle.ThinkingLevel{low, high}},
		{modelID: "gemini-3.1-pro-preview", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-4-argon", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-4-carbon", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-4-neon", want: []fantasygoogle.ThinkingLevel{low, medium, high, xhigh}},
		{modelID: "gemini-4-hydrogen", want: []fantasygoogle.ThinkingLevel{low, medium, high, xhigh}},
		{modelID: "gemini-10.5-pro", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-pro-latest", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-3-pro-image-preview", want: []fantasygoogle.ThinkingLevel{high}},
		{modelID: "gemini-3.1-flash-image", want: []fantasygoogle.ThinkingLevel{minimal, high}},
		{modelID: "gemini-3.1-pro-preview-customtools", want: []fantasygoogle.ThinkingLevel{low, medium, high}},
		{modelID: "gemini-3-ultra", want: []fantasygoogle.ThinkingLevel{low, high}},
		// Specialized variants reject thinking_level or generateContent
		// outright.
		{modelID: "gemini-3.1-flash-live-preview", want: nil},
		{modelID: "gemini-3.1-flash-tts-preview", want: nil},
		{modelID: "gemini-3.5-transcribe", want: nil},
		{modelID: "gemini-3.5-flash-native-audio-preview", want: nil},
		{modelID: "gemini-4-translate", want: nil},
		{modelID: "gemini-4-embedding", want: nil},
		{modelID: "gemini-omni-flash-preview", want: nil},
		{modelID: "gemini-2.5-flash", want: nil},
		{modelID: "gemini-2.0-flash", want: nil},
		{modelID: "gemini-1.5-flash-latest", want: nil},
		{modelID: "gemini-exp-1206", want: nil},
		{modelID: "gemma-3-27b-it", want: nil},
		{modelID: "learnlm-2.0-flash", want: nil},
		{modelID: "", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.modelID, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, googleSupportedThinkingLevels(tt.modelID))
		})
	}
}

func TestClampGoogleThinkingLevel(t *testing.T) {
	t.Parallel()

	gemini3Pro := googleSupportedThinkingLevels("gemini-3-pro-preview")
	proImage := googleSupportedThinkingLevels("gemini-3-pro-image-preview")
	flash := googleSupportedThinkingLevels("gemini-3.6-flash")

	tests := []struct {
		name      string
		desired   fantasygoogle.ThinkingLevel
		supported []fantasygoogle.ThinkingLevel
		want      fantasygoogle.ThinkingLevel
	}{
		{name: "MinimalRoundsUpToLowOnPro", desired: fantasygoogle.ThinkingLevelMinimal, supported: gemini3Pro, want: fantasygoogle.ThinkingLevelLow},
		{name: "MediumRoundsUpToHighOnPro", desired: fantasygoogle.ThinkingLevelMedium, supported: gemini3Pro, want: fantasygoogle.ThinkingLevelHigh},
		{name: "HighExactOnPro", desired: fantasygoogle.ThinkingLevelHigh, supported: gemini3Pro, want: fantasygoogle.ThinkingLevelHigh},
		{name: "LowRoundsUpToHighOnProImage", desired: fantasygoogle.ThinkingLevelLow, supported: proImage, want: fantasygoogle.ThinkingLevelHigh},
		{name: "MediumExactOnFlash", desired: fantasygoogle.ThinkingLevelMedium, supported: flash, want: fantasygoogle.ThinkingLevelMedium},
		{name: "MinimalExactOnFlash", desired: fantasygoogle.ThinkingLevelMinimal, supported: flash, want: fantasygoogle.ThinkingLevelMinimal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, clampGoogleThinkingLevel(tt.desired, tt.supported))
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
