package chatprovider_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/modelcaps"
	"github.com/coder/coder/v2/codersdk"
)

func TestReasoningEffortsForModel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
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
			name:         "DefaultMovesUp",
			bounds:       effortConfig("medium", "max"),
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"low", "high"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low", "high"},
				Default:    "high",
			},
		},
		{
			// The next accepted level above the default is past the
			// maximum, so the default moves down.
			name:         "DefaultStaysWithinMax",
			bounds:       effortConfig("medium", "medium"),
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"low", "high"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low"},
				Default:    "low",
			},
		},
		{
			name:         "LowestAcceptedPassesMax",
			bounds:       effortConfig("none", "minimal"),
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"low", "high"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low"},
				Default:    "low",
			},
		},
		{
			name:         "ListWithNoKnownLevelIsIgnored",
			bounds:       effortConfig("medium", "max"),
			capabilities: codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"ultra"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"},
				Default:    "medium",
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

			got := chatprovider.ReasoningEffortsForModel(database.AIProviderTypeOpenaiCompat, "some-model", codersdk.ChatModelCallConfig{
				ReasoningEffort: tt.bounds,
				Capabilities:    tt.capabilities,
			})
			require.Equal(t, tt.want, got)
		})
	}
}

// TestReasoningEffortsForModel_ModelData checks that each model in the model
// capability data gets the reasoning efforts the data gives it.
func TestReasoningEffortsForModel_ModelData(t *testing.T) {
	t.Parallel()

	for providerType, models := range modelCapabilityData(t) {
		for model, capabilities := range models {
			got := chatprovider.ReasoningEffortsForModel(providerType, model, codersdk.ChatModelCallConfig{
				ReasoningEffort: effortConfig("none", "max"),
			}).Selectable
			switch {
			case len(capabilities.ReasoningEfforts) > 0:
				require.Equal(t, capabilities.ReasoningEfforts, got, "%s/%s", providerType, model)
			case !capabilities.Reasoning:
				require.Empty(t, got, "%s/%s", providerType, model)
			default:
				require.NotEmpty(t, got, "%s/%s", providerType, model)
			}
		}
	}
}

// TestReasoningEffortsForModel_NoModelData covers a model the model capability
// data does not know: it takes the whole scale, except that a Gemini model on
// the OpenAI-compatible client takes the levels each thinking Gemini model
// accepts.
func TestReasoningEffortsForModel_NoModelData(t *testing.T) {
	t.Parallel()

	scale := codersdk.ChatModelReasoningEffortValues()
	gemini := []string{"low", "medium", "high"}

	tests := []struct {
		providerType database.AIProviderType
		model        string
		want         []string
	}{
		{providerType: database.AIProviderTypeOpenaiCompat, model: "some-model", want: scale},
		{providerType: database.AIProviderTypeOpenaiCompat, model: "gemini-x", want: gemini},
		{providerType: database.AIProviderTypeOpenaiCompat, model: " Models/Gemini-X ", want: gemini},
		{providerType: database.AIProviderTypeOpenrouter, model: "google/gemini-x", want: gemini},
		{providerType: database.AIProviderTypeGoogle, model: "gemini-x", want: gemini},
		{providerType: database.AIProviderTypeOpenaiCompat, model: "not-gemini-x", want: scale},
		// The OpenAI client sends no Google thinking config.
		{providerType: database.AIProviderTypeOpenai, model: "gemini-x", want: scale},
	}

	for _, tt := range tests {
		t.Run(string(tt.providerType)+"/"+tt.model, func(t *testing.T) {
			t.Parallel()

			got := chatprovider.ReasoningEffortsForModel(tt.providerType, tt.model, codersdk.ChatModelCallConfig{
				ReasoningEffort: effortConfig("none", "max"),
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

// modelCapabilityData reads the model capability data that ships with Coder.
func modelCapabilityData(t *testing.T) modelcaps.Catalog {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "modelcaps", "data", "capabilities.json"))
	require.NoError(t, err)
	var catalog modelcaps.Catalog
	require.NoError(t, json.Unmarshal(data, &catalog))
	require.NotEmpty(t, catalog)
	return catalog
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
