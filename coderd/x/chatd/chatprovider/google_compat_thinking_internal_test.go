package chatprovider

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
)

func TestGoogleCompatThinkingConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		modelID   string
		reasoning *bool
		effort    *string
		pinned    *codersdk.ChatModelGoogleThinkingConfig
		want      map[string]any
	}{
		{
			name:    "Gemini3EffortBecomesThinkingLevel",
			modelID: "gemini-3-flash-preview",
			effort:  new("medium"),
			want:    map[string]any{"include_thoughts": true, "thinking_level": "medium"},
		},
		{
			name:    "Gemini3ProClampsUnsupportedLevel",
			modelID: "gemini-3.0-pro",
			effort:  new("minimal"),
			want:    map[string]any{"include_thoughts": true, "thinking_level": "low"},
		},
		{
			name:    "PreGemini3EffortBecomesThinkingBudget",
			modelID: "gemini-2.5-flash-preview-09-2025",
			effort:  new("medium"),
			want:    map[string]any{"include_thoughts": true, "thinking_budget": 8192},
		},
		{
			name:    "PreGemini3ProEffortBecomesThinkingBudget",
			modelID: "gemini-2.5-pro-preview-06-05",
			effort:  new("xhigh"),
			want:    map[string]any{"include_thoughts": true, "thinking_budget": 24576},
		},
		{
			// Flash can disable thinking; Pro rejects budget 0 ("This model
			// only works in thinking mode", verified live) so none clamps to
			// low.
			name:    "EffortNoneBudgetFlash",
			modelID: "gemini-2.5-flash",
			effort:  new("none"),
			want:    map[string]any{"include_thoughts": true, "thinking_budget": 0},
		},
		{
			name:    "EffortNoneBudgetPro",
			modelID: "gemini-2.5-pro",
			effort:  new("none"),
			want:    map[string]any{"include_thoughts": true, "thinking_budget": 1024},
		},
		{
			name:    "NoEffortStillIncludesThoughts",
			modelID: "gemini-2.5-flash-lite",
			want:    map[string]any{"include_thoughts": true},
		},
		{
			name:    "ProviderPrefixedModelID",
			modelID: "google/gemini-3.1-pro-preview",
			effort:  new("high"),
			want:    map[string]any{"include_thoughts": true, "thinking_level": "high"},
		},
		{
			name:    "NonGeminiNil",
			modelID: "gpt-4o",
			effort:  new("high"),
		},
		{
			name:    "PinnedLevelClampedWithThoughtsDefaultOn",
			modelID: "gemini-3.0-pro",
			pinned:  &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("minimal")},
			want:    map[string]any{"include_thoughts": true, "thinking_level": "low"},
		},
		{
			name:    "PinnedBudgetWithExplicitThoughtsOff",
			modelID: "gemini-2.5-flash",
			pinned: &codersdk.ChatModelGoogleThinkingConfig{
				ThinkingBudget:  new(int64(2048)),
				IncludeThoughts: new(false),
			},
			want: map[string]any{"include_thoughts": false, "thinking_budget": int64(2048)},
		},
		{
			name:    "PinnedLevelDroppedForBudgetModels",
			modelID: "gemini-2.5-flash",
			pinned:  &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high")},
			want:    map[string]any{"include_thoughts": true},
		},
		{
			name:    "PinnedConfigNonThinkingModelNil",
			modelID: "gemini-2.5-flash-image",
			pinned:  &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high")},
		},
		{
			name:    "EffortOverridesPinnedLevel",
			modelID: "gemini-3-flash-preview",
			effort:  new("low"),
			pinned: &codersdk.ChatModelGoogleThinkingConfig{
				ThinkingLevel:   new("high"),
				IncludeThoughts: new(false),
			},
			want: map[string]any{"include_thoughts": false, "thinking_level": "low"},
		},
		{
			name:    "PinnedBudgetWinsOverEffort",
			modelID: "gemini-2.5-pro",
			effort:  new("high"),
			pinned:  &codersdk.ChatModelGoogleThinkingConfig{ThinkingBudget: new(int64(128))},
			want:    map[string]any{"include_thoughts": true, "thinking_budget": int64(128)},
		},
		{
			name:    "EffortAddsBudgetToPinnedThoughtsOnly",
			modelID: "gemini-2.5-flash",
			effort:  new("medium"),
			pinned:  &codersdk.ChatModelGoogleThinkingConfig{IncludeThoughts: new(true)},
			want:    map[string]any{"include_thoughts": true, "thinking_budget": 8192},
		},
		{
			// A model the name rules do not know takes the levels every
			// thinking Gemini 3+ model accepts, which leaves out minimal.
			name:      "ReasoningOnUnknownModelClampsToLow",
			modelID:   "gemini-robotics-er-2-preview",
			reasoning: new(true),
			effort:    new("none"),
			want:      map[string]any{"include_thoughts": true, "thinking_level": "low"},
		},
		{
			name:      "ReasoningOnUnknownModelKeepsMedium",
			modelID:   "gemini-robotics-er-2-preview",
			reasoning: new(true),
			effort:    new("medium"),
			want:      map[string]any{"include_thoughts": true, "thinking_level": "medium"},
		},
		{
			name:      "ReasoningOnUnknownModelClampsToHigh",
			modelID:   "gemini-robotics-er-2-preview",
			reasoning: new(true),
			effort:    new("max"),
			want:      map[string]any{"include_thoughts": true, "thinking_level": "high"},
		},
		{
			name:      "ReasoningOnNonGeminiNil",
			modelID:   "qwen/qwen3",
			reasoning: new(true),
			effort:    new("high"),
		},
		{
			name:      "ReasoningOnKeepsKnownBudgetModel",
			modelID:   "gemini-2.5-flash",
			reasoning: new(true),
			effort:    new("medium"),
			want:      map[string]any{"include_thoughts": true, "thinking_budget": 8192},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := googleCompatThinkingConfig(tt.modelID, tt.reasoning, tt.effort, tt.pinned)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestGoogleCompatThinkingConfig_NonThinkingModelsUntouched(t *testing.T) {
	t.Parallel()

	// Models without known thinking support must keep their previous request
	// shape, whether or not an effort was configured.
	for _, modelID := range []string{
		"gemini-1.5-flash",
		"gemini-2.0-flash",
		"gemini-exp-1206",
		// Specialized 2.5 variants reject thinking_config ("Thinking is not
		// enabled for this model") even though their version matches the
		// thinking-capable 2.5 chat families.
		"gemini-2.5-flash-image",
		"gemini-2.5-flash-image-preview",
		"gemini-2.5-flash-preview-tts",
		"gemini-2.5-flash-native-audio-preview-09-2025",
		"gemini-2.5-computer-use-preview-10-2025",
		// Specialized Gemini 3 variants likewise reject thinking_level or
		// do not serve generateContent at all.
		"gemini-3.1-flash-live-preview",
		"gemini-3.1-flash-tts-preview",
		"gemini-omni-flash-preview",
	} {
		t.Run(modelID, func(t *testing.T) {
			t.Parallel()

			require.Nil(t, googleCompatThinkingConfig(modelID, nil, nil, nil))
			require.Nil(t, googleCompatThinkingConfig(modelID, nil, new("low"), nil))
		})
	}
}
