package chatprovider_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

func TestReasoningEffortsForModel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		providerType database.AIProviderType
		model        string
		bounds       *codersdk.ChatModelReasoningEffortConfig
		capabilities codersdk.ChatModelCapabilities
		want         chatprovider.ReasoningEfforts
	}{
		{name: "NoBounds"},
		{name: "NoMax", bounds: effortConfig("medium", "")},
		{name: "NoDefault", bounds: effortConfig("", "medium")},
		{name: "MaxNotOnScale", bounds: effortConfig("medium", " HIGH ")},
		{name: "DefaultNotOnScale", bounds: effortConfig(" LOW ", "high")},
		{
			name:         "ReasoningOff",
			bounds:       effortConfig("medium", "max"),
			capabilities: codersdk.ChatModelCapabilities{Reasoning: new(false)},
		},
		{
			name:   "WholeScale",
			bounds: effortConfig("medium", "max"),
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"},
				Default:    "medium",
			},
		},
		{
			name:   "CutAtMax",
			bounds: effortConfig("low", "medium"),
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"none", "minimal", "low", "medium"},
				Default:    "low",
			},
		},
		{
			// Gemini 3 Pro accepts low and high.
			name:         "DefaultMovesUp",
			providerType: database.AIProviderTypeGoogle,
			model:        "gemini-3-pro-preview",
			bounds:       effortConfig("medium", "max"),
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low", "high"},
				Default:    "high",
			},
		},
		{
			// The next accepted level above the default is past the
			// maximum, so the default moves down.
			name:         "DefaultStaysWithinMax",
			providerType: database.AIProviderTypeGoogle,
			model:        "gemini-3-pro-preview",
			bounds:       effortConfig("medium", "medium"),
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low"},
				Default:    "low",
			},
		},
		{
			name:         "LowestAcceptedPassesMax",
			providerType: database.AIProviderTypeGoogle,
			model:        "gemini-3-pro-preview",
			bounds:       effortConfig("none", "minimal"),
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low"},
				Default:    "low",
			},
		},
		{
			name:         "ListReplacesDetection",
			providerType: database.AIProviderTypeGoogle,
			model:        "gemini-3-pro-preview",
			bounds:       effortConfig("medium", "max"),
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"low", "medium", "high"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low", "medium", "high"},
				Default:    "medium",
			},
		},
		{
			name:         "ListWithNoKnownLevelKeepsDetection",
			providerType: database.AIProviderTypeGoogle,
			model:        "gemini-3-pro-preview",
			bounds:       effortConfig("medium", "max"),
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"ultra"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low", "high"},
				Default:    "high",
			},
		},
		{
			name:         "ListInScaleOrder",
			bounds:       effortConfig("none", "max"),
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"high", "low", "high"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low", "high"},
				Default:    "low",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			providerType, model := tt.providerType, tt.model
			if providerType == "" {
				providerType, model = database.AIProviderTypeOpenaiCompat, "some-model"
			}
			got := chatprovider.ReasoningEffortsForModel(providerType, model, codersdk.ChatModelCallConfig{
				ReasoningEffort: tt.bounds,
				Capabilities:    tt.capabilities,
			})
			require.Equal(t, tt.want, got)
		})
	}
}

// TestReasoningEffortsForModel_Detected covers the levels Coder detects from
// the model ID when capabilities.reasoning_efforts is empty.
func TestReasoningEffortsForModel_Detected(t *testing.T) {
	t.Parallel()

	scale := codersdk.ChatModelReasoningEffortValues()
	fromLow := []string{"low", "medium", "high", "xhigh", "max"}

	tests := []struct {
		providerType database.AIProviderType
		model        string
		reasoning    *bool
		want         []string
	}{
		// These OpenAI models reject none and minimal.
		{providerType: database.AIProviderTypeOpenai, model: "gpt-6-astra", want: fromLow},
		{providerType: database.AIProviderTypeOpenai, model: "gpt-6.1-sol", want: fromLow},
		{providerType: database.AIProviderTypeOpenai, model: "gpt-6.2-astra", want: fromLow},
		{providerType: database.AIProviderTypeOpenai, model: "gpt-6.2-sol", want: fromLow},
		{providerType: database.AIProviderTypeOpenai, model: "gpt-6.3-astra", want: fromLow},
		{providerType: database.AIProviderTypeOpenai, model: "GPT-6-Astra-2026-09-03", want: fromLow},
		{providerType: database.AIProviderTypeOpenai, model: "gpt-5.6-sol", want: scale},
		{providerType: database.AIProviderTypeOpenai, model: "gpt-6-sol", want: scale},
		{providerType: database.AIProviderTypeOpenai, model: "gpt-6.1-terra", want: scale},
		// These Claude models cannot turn thinking off.
		{providerType: database.AIProviderTypeAnthropic, model: "claude-opus-5-5", want: fromLow},
		{providerType: database.AIProviderTypeAnthropic, model: "claude-opus-5-6", want: fromLow},
		{providerType: database.AIProviderTypeAnthropic, model: "claude-sonnet-5-5", want: fromLow},
		{providerType: database.AIProviderTypeBedrock, model: "global.anthropic.claude-opus-5-5", want: fromLow},
		{providerType: database.AIProviderTypeBedrock, model: "global.anthropic.claude-sonnet-5-5", want: fromLow},
		{providerType: database.AIProviderTypeBedrock, model: "global.anthropic.claude-sonnet-5-6", want: fromLow},
		{providerType: database.AIProviderTypeAnthropic, model: "claude-opus-5", want: scale},
		// A Gemini 3+ model accepts its thinking levels.
		{providerType: database.AIProviderTypeGoogle, model: "gemini-3-pro-preview", want: []string{"low", "high"}},
		{providerType: database.AIProviderTypeGoogle, model: "gemini-3-flash-preview", want: []string{"minimal", "low", "medium", "high"}},
		{providerType: database.AIProviderTypeGoogle, model: "models/gemini-3.1-pro-preview", want: []string{"low", "medium", "high"}},
		{providerType: database.AIProviderTypeOpenrouter, model: "google/gemini-4-neon", want: []string{"low", "medium", "high", "xhigh"}},
		// Other Gemini models take a thinking budget, which only Pro
		// cannot set to zero.
		{providerType: database.AIProviderTypeGoogle, model: "gemini-2.5-flash", want: []string{"none", "low", "medium", "high"}},
		{providerType: database.AIProviderTypeGoogle, model: "gemini-2.5-pro", want: []string{"low", "medium", "high"}},
		{providerType: database.AIProviderTypeGoogle, model: "gemini-robotics-er-2-preview", want: []string{"none", "low", "medium", "high"}},
		// Reasoning set to On gives an unknown Gemini model thinking
		// levels.
		{providerType: database.AIProviderTypeGoogle, model: "gemini-robotics-er-2-preview", reasoning: new(true), want: []string{"low", "medium", "high"}},
		{providerType: database.AIProviderTypeOpenaiCompat, model: "deepseek/deepseek-v4", want: scale},
		// A rule applies only on the client it names.
		{providerType: database.AIProviderTypeOpenaiCompat, model: "gpt-6-astra", want: scale},
		{providerType: database.AIProviderTypeOpenrouter, model: "anthropic/claude-opus-5-5", want: scale},
	}

	for _, tt := range tests {
		name := string(tt.providerType) + "/" + tt.model
		if tt.reasoning != nil {
			name += "/reasoning"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := chatprovider.ReasoningEffortsForModel(tt.providerType, tt.model, codersdk.ChatModelCallConfig{
				ReasoningEffort: effortConfig("none", "max"),
				Capabilities:    codersdk.ChatModelCapabilities{Reasoning: tt.reasoning},
			})
			require.Equal(t, tt.want, got.Selectable)
		})
	}
}

func TestReasoningEfforts_Resolve(t *testing.T) {
	t.Parallel()

	lowAndHigh := chatprovider.ReasoningEfforts{Selectable: []string{"low", "high"}, Default: "low"}

	tests := []struct {
		name      string
		efforts   chatprovider.ReasoningEfforts
		requested *string
		want      *string
	}{
		{name: "NoSettingIgnoresRequested", requested: new("high")},
		{name: "DefaultWhenNoneRequested", efforts: lowAndHigh, want: new("low")},
		{name: "RequestedSelectable", efforts: lowAndHigh, requested: new("high"), want: new("high")},
		{name: "RequestedBetweenMovesUp", efforts: lowAndHigh, requested: new("medium"), want: new("high")},
		{name: "RequestedBelowAllMovesUp", efforts: lowAndHigh, requested: new("none"), want: new("low")},
		{name: "RequestedAboveAllMovesDown", efforts: lowAndHigh, requested: new("max"), want: new("high")},
		{name: "RequestedNotOnScaleUsesDefault", efforts: lowAndHigh, requested: new(" HIGH "), want: new("low")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.efforts.Resolve(tt.requested))
		})
	}
}

func effortConfig(defaultEffort, maxEffort string) *codersdk.ChatModelReasoningEffortConfig {
	cfg := &codersdk.ChatModelReasoningEffortConfig{}
	if defaultEffort != "" {
		cfg.Default = new(defaultEffort)
	}
	if maxEffort != "" {
		cfg.Max = new(maxEffort)
	}
	return cfg
}
