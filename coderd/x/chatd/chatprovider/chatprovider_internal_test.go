package chatprovider

import (
	"encoding/json"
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

	high := new(codersdk.ChatModelReasoningEffortHigh)
	mk := func(prov, name string) Model {
		return NewModel(&chattest.FakeModel{ProviderName: prov, ModelName: name}, nil)
	}

	// OpenAI Responses: create & preserve.
	rNew := applyReasoningEffort(mk(fantasyopenai.Name, "gpt-5"), nil, nil, high)[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
	require.Equal(t, fantasyopenai.ReasoningEffortHigh, *rNew.ReasoningEffort)

	rOpts := fantasy.ProviderOptions{fantasyopenai.Name: &fantasyopenai.ResponsesProviderOptions{Instructions: new("brief"), Store: new(true)}}
	rGot := applyReasoningEffort(mk(fantasyopenai.Name, "gpt-5"), rOpts, nil, high)[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
	require.Same(t, rOpts[fantasyopenai.Name], rGot)
	require.Equal(t, "brief", *rGot.Instructions)
	require.Equal(t, fantasyopenai.ReasoningEffortHigh, *rGot.ReasoningEffort)

	// OpenAI legacy: preserve.
	lOpts := fantasy.ProviderOptions{fantasyopenai.Name: &fantasyopenai.ProviderOptions{User: new("u"), ParallelToolCalls: new(true)}}
	lGot := applyReasoningEffort(mk(fantasyopenai.Name, "gpt-4"), lOpts, nil, high)[fantasyopenai.Name].(*fantasyopenai.ProviderOptions)
	require.Same(t, lOpts[fantasyopenai.Name], lGot)
	require.Equal(t, fantasyopenai.ReasoningEffortHigh, *lGot.ReasoningEffort)

	// GPT-6 floor clamp & non-GPT-6 passthrough.
	for _, id := range []string{"gpt-6-astra", "gpt-6.1-sol", "gpt-6.2-astra", "gpt-6.2-sol", "GPT-6-Astra-2026-09-03"} {
		for eff, want := range map[string]fantasyopenai.ReasoningEffort{
			codersdk.ChatModelReasoningEffortNone:    fantasyopenai.ReasoningEffortLow,
			codersdk.ChatModelReasoningEffortMinimal: fantasyopenai.ReasoningEffortLow,
			codersdk.ChatModelReasoningEffortLow:     fantasyopenai.ReasoningEffortLow,
			codersdk.ChatModelReasoningEffortMax:     fantasyopenai.ReasoningEffortMax,
		} {
			got := applyReasoningEffort(mk(fantasyopenai.Name, id), nil, nil, &eff)[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
			require.Equal(t, want, *got.ReasoningEffort, id+"/"+eff)
		}
	}
	for _, id := range []string{"gpt-5.6-sol", "gpt-6-sol", "gpt-6.1-terra"} {
		got := applyReasoningEffort(mk(fantasyopenai.Name, id), nil, nil, new(codersdk.ChatModelReasoningEffortNone))[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
		require.Equal(t, fantasyopenai.ReasoningEffortNone, *got.ReasoningEffort, id)
	}

	// Claude 5.5 floor clamp & Opus 5 passthrough.
	for _, id := range []string{"claude-opus-5-5", "global.anthropic.claude-opus-5-5", "claude-sonnet-5-5", "global.anthropic.claude-sonnet-5-5"} {
		for eff, want := range map[string]fantasyanthropic.Effort{
			codersdk.ChatModelReasoningEffortNone: fantasyanthropic.EffortLow,
			codersdk.ChatModelReasoningEffortLow:  fantasyanthropic.EffortLow,
			codersdk.ChatModelReasoningEffortMax:  fantasyanthropic.EffortMax,
		} {
			got := applyReasoningEffort(mk(fantasyanthropic.Name, id), nil, nil, &eff)[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions)
			require.Equal(t, want, *got.Effort, id+"/"+eff)
		}
	}
	require.Equal(t, fantasyanthropic.EffortNone, *applyReasoningEffort(mk(fantasyanthropic.Name, "claude-opus-5"), nil, nil, new(codersdk.ChatModelReasoningEffortNone))[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions).Effort)

	// Anthropic & OpenAICompat create/preserve + Gemini compat clamp.
	aNew := applyReasoningEffort(mk(fantasyanthropic.Name, ""), nil, nil, high)[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions)
	require.Equal(t, fantasyanthropic.EffortHigh, *aNew.Effort)
	aPres := applyReasoningEffort(mk(fantasyanthropic.Name, ""), fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ProviderOptions{SendReasoning: new(true)}}, nil, high)[fantasyanthropic.Name].(*fantasyanthropic.ProviderOptions)
	require.True(t, *aPres.SendReasoning)
	require.Equal(t, fantasyanthropic.EffortHigh, *aPres.Effort)

	cNew := applyReasoningEffort(mk(fantasyopenaicompat.Name, ""), nil, nil, high)[fantasyopenaicompat.Name].(*fantasyopenaicompat.ProviderOptions)
	require.Equal(t, fantasyopenai.ReasoningEffortHigh, *cNew.ReasoningEffort)
	cPres := applyReasoningEffort(mk(fantasyopenaicompat.Name, ""), fantasy.ProviderOptions{fantasyopenaicompat.Name: &fantasyopenaicompat.ProviderOptions{User: new("u")}}, nil, high)[fantasyopenaicompat.Name].(*fantasyopenaicompat.ProviderOptions)
	require.Equal(t, "u", *cPres.User)
	require.Equal(t, fantasyopenai.ReasoningEffortHigh, *cPres.ReasoningEffort)
	cClamp := applyReasoningEffort(mk(fantasyopenaicompat.Name, "gemini-3-pro-preview"), nil, nil, new(codersdk.ChatModelReasoningEffortMedium))[fantasyopenaicompat.Name].(*fantasyopenaicompat.ProviderOptions)
	require.Equal(t, fantasyopenai.ReasoningEffortHigh, *cClamp.ReasoningEffort)
}

func TestGoogleThinkingLevelsAndCompatEffort(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		model     string
		reasoning *bool
		effort    string
		want      string
		wantOK    bool
	}{
		{"gemini-3.1-pro-preview", nil, "none", "low", true},
		{"gemini-3.1-pro-preview", nil, "minimal", "low", true},
		{"gemini-3.1-pro-preview", nil, "low", "low", true},
		{"gemini-3.1-pro-preview", nil, "medium", "medium", true},
		{"gemini-3.1-pro-preview", nil, "high", "high", true},
		{"gemini-3.1-pro-preview", nil, "xhigh", "high", true},
		{"gemini-3.1-pro-preview", nil, "max", "high", true},
		{"gemini-3-pro-preview", nil, "medium", "high", true},
		{"gemini-3-pro-preview", nil, "minimal", "low", true},
		{"gemini-3-flash-preview", nil, "minimal", "minimal", true},
		{"gemini-3-flash-preview", nil, "medium", "medium", true},
		{"gemini-3-flash-preview", nil, "max", "high", true},
		{"gemini-3.6-flash", nil, "none", "minimal", true},
		{"gemini-3.7-flash", nil, "none", "low", true},
		{"gemini-3.7-flash", nil, "minimal", "low", true},
		{"gemini-3.7-flash", nil, "medium", "medium", true},
		{"gemini-2.5-flash", nil, "none", "none", true},
		{"gemini-2.5-flash", nil, "minimal", "low", true},
		{"gemini-2.5-flash", nil, "medium", "medium", true},
		{"gemini-2.5-flash", nil, "xhigh", "high", true},
		{"gemini-2.5-pro", nil, "none", "low", true},
		{"gemini-2.5-pro", nil, "high", "high", true},
		{"gemini-4-neon", nil, "high", "high", true},
		{"gemini-4-neon", nil, "xhigh", "xhigh", true},
		{"google/gemini-4-neon", nil, "max", "xhigh", true},
		{"gemini-4-hydrogen", nil, "xhigh", "xhigh", true},
		{"gemini-4-argon", nil, "xhigh", "high", true},
		{"gemini-4-carbon", nil, "xhigh", "high", true},
		{"gemini-4-neon", nil, "unknown", "high", true},
		{"gemini-robotics-er-2-preview", nil, "none", "none", true},
		{"gemini-robotics-er-2-preview", new(true), "none", "low", true},
		{"models/gemini-3.1-pro-preview", nil, "xhigh", "high", true},
		{"google/gemini-3.1-pro-preview", nil, "xhigh", "high", true},
		{"gpt-5", nil, "xhigh", "", false},
		{"deepseek/deepseek-v4", nil, "high", "", false},
		{"", nil, "high", "", false},
	} {
		got, ok := googleCompatReasoningEffort(tc.model, tc.reasoning, tc.effort)
		require.Equal(t, tc.wantOK, ok, tc.model+"/"+tc.effort)
		require.Equal(t, tc.want, got, tc.model+"/"+tc.effort)
	}

	min, low, med, high, xh := fantasygoogle.ThinkingLevelMinimal, fantasygoogle.ThinkingLevelLow, fantasygoogle.ThinkingLevelMedium, fantasygoogle.ThinkingLevelHigh, fantasygoogle.ThinkingLevelXHigh
	all4 := []fantasygoogle.ThinkingLevel{min, low, med, high}
	lmh := []fantasygoogle.ThinkingLevel{low, med, high}
	lmhx := []fantasygoogle.ThinkingLevel{low, med, high, xh}
	lh := []fantasygoogle.ThinkingLevel{low, high}
	for _, tc := range []struct {
		id   string
		want []fantasygoogle.ThinkingLevel
	}{
		{"gemini-3-flash-preview", all4}, {"gemini-3.5-flash", all4}, {"gemini-3.5-flash-lite", all4}, {"gemini-3.6-flash", all4},
		{"gemini-3.7-flash", lmh}, {"models/gemini-3.7-flash", lmh}, {" Gemini-4-Flash ", lmh}, {"gemini-flash-latest", lmh}, {"gemini-flash-lite-latest", lmh},
		{"gemini-3-pro-preview", lh}, {"gemini-3.1-pro-preview", lmh}, {"gemini-4-argon", lmh}, {"gemini-4-carbon", lmh},
		{"gemini-4-neon", lmhx}, {"gemini-4-hydrogen", lmhx}, {"gemini-10.5-pro", lmh}, {"gemini-pro-latest", lmh},
		{"gemini-3-pro-image-preview", []fantasygoogle.ThinkingLevel{high}}, {"gemini-3.1-flash-image", []fantasygoogle.ThinkingLevel{min, high}},
		{"gemini-3.1-pro-preview-customtools", lmh}, {"gemini-3-ultra", lh},
		{"gemini-3.1-flash-live-preview", nil}, {"gemini-3.1-flash-tts-preview", nil}, {"gemini-3.5-transcribe", nil},
		{"gemini-3.5-flash-native-audio-preview", nil}, {"gemini-4-translate", nil}, {"gemini-4-embedding", nil},
		{"gemini-omni-flash-preview", nil}, {"gemini-2.5-flash", nil}, {"gemini-2.0-flash", nil}, {"gemini-1.5-flash-latest", nil},
		{"gemini-exp-1206", nil}, {"gemma-3-27b-it", nil}, {"learnlm-2.0-flash", nil}, {"", nil},
	} {
		require.Equal(t, tc.want, googleSupportedThinkingLevels(tc.id), tc.id)
	}

	wantMap := map[string]fantasygoogle.ThinkingLevel{
		codersdk.ChatModelReasoningEffortNone: min, codersdk.ChatModelReasoningEffortMinimal: min,
		codersdk.ChatModelReasoningEffortLow: low, codersdk.ChatModelReasoningEffortMedium: med,
		codersdk.ChatModelReasoningEffortHigh: high, codersdk.ChatModelReasoningEffortXHigh: xh, codersdk.ChatModelReasoningEffortMax: xh,
	}
	for _, eff := range codersdk.ChatModelReasoningEffortValues() {
		require.Equal(t, wantMap[eff], googleThinkingLevel(eff), eff)
	}
}

func TestGoogleCompatThinkingConfig(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		model     string
		reasoning *bool
		effort    *string
		pinned    *codersdk.ChatModelGoogleThinkingConfig
		want      map[string]any
	}{
		{"Gemini3Level", "gemini-3-flash-preview", nil, new("medium"), nil, map[string]any{"include_thoughts": true, "thinking_level": "medium"}},
		{"Gemini3ProClamp", "gemini-3.0-pro", nil, new("minimal"), nil, map[string]any{"include_thoughts": true, "thinking_level": "low"}},
		{"Gemini25FlashBudget", "gemini-2.5-flash-preview-09-2025", nil, new("medium"), nil, map[string]any{"include_thoughts": true, "thinking_budget": 8192}},
		{"Gemini25ProBudget", "gemini-2.5-pro-preview-06-05", nil, new("xhigh"), nil, map[string]any{"include_thoughts": true, "thinking_budget": 24576}},
		{"EffortNoneFlash", "gemini-2.5-flash", nil, new("none"), nil, map[string]any{"include_thoughts": true, "thinking_budget": 0}},
		{"EffortNonePro", "gemini-2.5-pro", nil, new("none"), nil, map[string]any{"include_thoughts": true, "thinking_budget": 1024}},
		{"NoEffortIncludesThoughts", "gemini-2.5-flash-lite", nil, nil, nil, map[string]any{"include_thoughts": true}},
		{"ProviderPrefixed", "google/gemini-3.1-pro-preview", nil, new("high"), nil, map[string]any{"include_thoughts": true, "thinking_level": "high"}},
		{"NonGeminiNil", "gpt-4o", nil, new("high"), nil, nil},
		{"PinnedLevelClamped", "gemini-3.0-pro", nil, nil, &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("minimal")}, map[string]any{"include_thoughts": true, "thinking_level": "low"}},
		{"PinnedBudgetThoughtsOff", "gemini-2.5-flash", nil, nil, &codersdk.ChatModelGoogleThinkingConfig{ThinkingBudget: new(int64(2048)), IncludeThoughts: new(false)}, map[string]any{"include_thoughts": false, "thinking_budget": int64(2048)}},
		{"PinnedLevelDroppedForBudget", "gemini-2.5-flash", nil, nil, &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high")}, map[string]any{"include_thoughts": true}},
		{"PinnedNonThinkingNil", "gemini-2.5-flash-image", nil, nil, &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high")}, nil},
		{"EffortOverridesPinnedLevel", "gemini-3-flash-preview", nil, new("low"), &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high"), IncludeThoughts: new(false)}, map[string]any{"include_thoughts": false, "thinking_level": "low"}},
		{"PinnedBudgetWinsOverEffort", "gemini-2.5-pro", nil, new("high"), &codersdk.ChatModelGoogleThinkingConfig{ThinkingBudget: new(int64(128))}, map[string]any{"include_thoughts": true, "thinking_budget": int64(128)}},
		{"EffortAddsBudgetToPinnedThoughts", "gemini-2.5-flash", nil, new("medium"), &codersdk.ChatModelGoogleThinkingConfig{IncludeThoughts: new(true)}, map[string]any{"include_thoughts": true, "thinking_budget": 8192}},
		{"UnknownReasoningClampLow", "gemini-robotics-er-2-preview", new(true), new("none"), nil, map[string]any{"include_thoughts": true, "thinking_level": "low"}},
		{"UnknownReasoningMedium", "gemini-robotics-er-2-preview", new(true), new("medium"), nil, map[string]any{"include_thoughts": true, "thinking_level": "medium"}},
		{"UnknownReasoningClampHigh", "gemini-robotics-er-2-preview", new(true), new("max"), nil, map[string]any{"include_thoughts": true, "thinking_level": "high"}},
		{"ReasoningNonGeminiNil", "qwen/qwen3", new(true), new("high"), nil, nil},
		{"ReasoningKeepsBudgetModel", "gemini-2.5-flash", new(true), new("medium"), nil, map[string]any{"include_thoughts": true, "thinking_budget": 8192}},
	} {
		require.Equal(t, tc.want, googleCompatThinkingConfig(tc.model, tc.reasoning, tc.effort, tc.pinned), tc.name)
	}

	for _, id := range []string{
		"gemini-1.5-flash", "gemini-2.0-flash", "gemini-exp-1206",
		"gemini-2.5-flash-image", "gemini-2.5-flash-image-preview", "gemini-2.5-flash-preview-tts",
		"gemini-2.5-flash-native-audio-preview-09-2025", "gemini-2.5-computer-use-preview-10-2025",
		"gemini-3.1-flash-live-preview", "gemini-3.1-flash-tts-preview", "gemini-omni-flash-preview",
	} {
		require.Nil(t, googleCompatThinkingConfig(id, nil, nil, nil), id)
		require.Nil(t, googleCompatThinkingConfig(id, nil, new("low"), nil), id)
	}
}

func TestPatchOpenAICompatChatCompletionsBody_Guards(t *testing.T) {
	t.Parallel()

	fnTool := func(name string) map[string]any {
		return map[string]any{"type": "function", "function": map[string]any{"name": name}}
	}
	patch := func(payload map[string]any) map[string]any {
		b, err := json.Marshal(payload)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(patchChatCompletionsBody(b), &out))
		return out
	}

	multi := patch(map[string]any{
		"tools":       []any{fnTool("first_tool"), fnTool("second_tool")},
		"tool_choice": map[string]any{"type": "function", "function": map[string]any{"name": "first_tool"}},
	})
	require.Equal(t, "first_tool", multi["tool_choice"].(map[string]any)["function"].(map[string]any)["name"])

	auto := patch(map[string]any{"tools": []any{fnTool("first_tool")}, "tool_choice": "auto"})
	require.Equal(t, "auto", auto["tool_choice"])
}
