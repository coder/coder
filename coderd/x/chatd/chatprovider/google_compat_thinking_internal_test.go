package chatprovider

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/modelcaps"
	"github.com/coder/coder/v2/codersdk"
)

func TestGoogleCompatThinkingConfig(t *testing.T) {
	t.Parallel()

	geminiRow := func(capabilities modelcaps.Capabilities) modelReasoning {
		return modelReasoning{Capabilities: capabilities, Known: true, Gemini: true}
	}
	var (
		levels = geminiRow(modelcaps.Capabilities{
			Reasoning:        true,
			ReasoningEfforts: []string{"minimal", "low", "medium", "high"},
		})
		lowAndHigh = geminiRow(modelcaps.Capabilities{
			Reasoning:        true,
			ReasoningEfforts: []string{"low", "high"},
		})
		budget = geminiRow(modelcaps.Capabilities{
			Reasoning:      true,
			ThinkingBudget: &modelcaps.TokenRange{Max: 24576},
		})
		doesNotReason = geminiRow(modelcaps.Capabilities{})
		noRow         = modelReasoning{Gemini: true}
	)

	tests := []struct {
		name      string
		model     modelReasoning
		reasoning *bool
		accepted  []string
		effort    *string
		pinned    *codersdk.ChatModelGoogleThinkingConfig
		want      map[string]any
	}{
		{
			name:   "EffortBecomesThinkingLevel",
			model:  levels,
			effort: new("medium"),
			want:   map[string]any{"include_thoughts": true, "thinking_level": "medium"},
		},
		{
			name:   "EffortBecomesThinkingBudget",
			model:  budget,
			effort: new("medium"),
			want:   map[string]any{"include_thoughts": true, "thinking_budget": 8192},
		},
		{
			name:   "HighEffortBecomesThinkingBudget",
			model:  budget,
			effort: new("high"),
			want:   map[string]any{"include_thoughts": true, "thinking_budget": 24576},
		},
		{
			name:   "EffortNoneDisablesThinkingBudget",
			model:  budget,
			effort: new("none"),
			want:   map[string]any{"include_thoughts": true, "thinking_budget": 0},
		},
		{
			name:  "NoEffortStillIncludesThoughts",
			model: budget,
			want:  map[string]any{"include_thoughts": true},
		},
		{
			name:   "ModelWithNoRowTakesThinkingLevel",
			model:  noRow,
			effort: new("medium"),
			want:   map[string]any{"include_thoughts": true, "thinking_level": "medium"},
		},
		{
			name:   "NonGeminiNil",
			model:  modelReasoning{Capabilities: levels.Capabilities, Known: true},
			effort: new("high"),
		},
		{
			name:   "ModelThatDoesNotReasonNil",
			model:  doesNotReason,
			pinned: &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high")},
		},
		{
			name:      "ReasoningOnOverTheRowTakesThinkingLevel",
			model:     doesNotReason,
			reasoning: new(true),
			effort:    new("medium"),
			want:      map[string]any{"include_thoughts": true, "thinking_level": "medium"},
		},
		{
			name:      "ReasoningOnKeepsThinkingBudget",
			model:     budget,
			reasoning: new(true),
			effort:    new("medium"),
			want:      map[string]any{"include_thoughts": true, "thinking_budget": 8192},
		},
		{
			name:      "ReasoningOffNil",
			model:     levels,
			reasoning: new(false),
			pinned:    &codersdk.ChatModelGoogleThinkingConfig{IncludeThoughts: new(true)},
		},
		{
			name:   "PinnedLevelMovesToAcceptedLevel",
			model:  lowAndHigh,
			pinned: &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("minimal")},
			want:   map[string]any{"include_thoughts": true, "thinking_level": "low"},
		},
		{
			name:     "PinnedLevelMovesToListedLevel",
			model:    lowAndHigh,
			accepted: []string{"medium", "high"},
			pinned:   &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("minimal")},
			want:     map[string]any{"include_thoughts": true, "thinking_level": "medium"},
		},
		{
			name:  "PinnedBudgetWithExplicitThoughtsOff",
			model: budget,
			pinned: &codersdk.ChatModelGoogleThinkingConfig{
				ThinkingBudget:  new(int64(2048)),
				IncludeThoughts: new(false),
			},
			want: map[string]any{"include_thoughts": false, "thinking_budget": int64(2048)},
		},
		{
			name:   "PinnedLevelDroppedForBudgetModels",
			model:  budget,
			pinned: &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high")},
			want:   map[string]any{"include_thoughts": true},
		},
		{
			name:   "EffortOverridesPinnedLevel",
			model:  levels,
			effort: new("low"),
			pinned: &codersdk.ChatModelGoogleThinkingConfig{
				ThinkingLevel:   new("high"),
				IncludeThoughts: new(false),
			},
			want: map[string]any{"include_thoughts": false, "thinking_level": "low"},
		},
		{
			name:   "PinnedBudgetWinsOverEffort",
			model:  budget,
			effort: new("high"),
			pinned: &codersdk.ChatModelGoogleThinkingConfig{ThinkingBudget: new(int64(128))},
			want:   map[string]any{"include_thoughts": true, "thinking_budget": int64(128)},
		},
		{
			name:   "EffortAddsBudgetToPinnedThoughtsOnly",
			model:  budget,
			effort: new("medium"),
			pinned: &codersdk.ChatModelGoogleThinkingConfig{IncludeThoughts: new(true)},
			want:   map[string]any{"include_thoughts": true, "thinking_budget": 8192},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			capabilities := codersdk.ChatModelCapabilities{Reasoning: tt.reasoning, ReasoningEfforts: tt.accepted}
			got := googleCompatThinkingConfig(tt.model, capabilities, tt.effort, tt.pinned)
			require.Equal(t, tt.want, got)
		})
	}
}
