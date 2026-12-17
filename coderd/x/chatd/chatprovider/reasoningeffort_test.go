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

	scale := codersdk.ChatModelReasoningEffortValues()

	tests := []struct {
		name          string
		defaultEffort *string
		capabilities  codersdk.ChatModelCapabilities
		want          chatprovider.ReasoningEfforts
	}{
		{name: "NoDefault"},
		{name: "DefaultNotOnScale", defaultEffort: new(" LOW ")},
		{
			name:          "ReasoningOff",
			defaultEffort: new("medium"),
			capabilities:  codersdk.ChatModelCapabilities{Reasoning: new(false)},
		},
		{
			name:          "WholeScale",
			defaultEffort: new("medium"),
			want:          chatprovider.ReasoningEfforts{Selectable: scale, Default: "medium"},
		},
		{
			name:          "DefaultMovesUp",
			defaultEffort: new("medium"),
			capabilities:  codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"low", "high"}},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low", "high"},
				Default:    "high",
			},
		},
		{
			name:          "ListWithNoKnownLevelIsIgnored",
			defaultEffort: new("medium"),
			capabilities:  codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"ultra"}},
			want:          chatprovider.ReasoningEfforts{Selectable: scale, Default: "medium"},
		},
		{
			name:          "ListInScaleOrder",
			defaultEffort: new("none"),
			capabilities:  codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"high", "low", "high"}},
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
				ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: tt.defaultEffort},
				Capabilities:    tt.capabilities,
			})
			require.Equal(t, tt.want, got)
		})
	}
}

// TestReasoningEffortsForModel_DeprecatedMax checks that a config that still
// carries reasoning_effort.max lets users select what it did before the
// setting was removed, and that the maximum becomes a list of levels only
// when it removes one.
func TestReasoningEffortsForModel_DeprecatedMax(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		providerType  database.AIProviderType
		model         string
		defaultEffort string
		maxEffort     string
		listed        []string
		wantListed    []string
		want          chatprovider.ReasoningEfforts
	}{
		{
			name:          "CutAtMax",
			defaultEffort: "low",
			maxEffort:     "medium",
			wantListed:    []string{"none", "minimal", "low", "medium"},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"none", "minimal", "low", "medium"},
				Default:    "low",
			},
		},
		{
			name:          "MaxAtTheTopLevelKeepsTheListUnset",
			defaultEffort: "medium",
			maxEffort:     "max",
			want: chatprovider.ReasoningEfforts{
				Selectable: codersdk.ChatModelReasoningEffortValues(),
				Default:    "medium",
			},
		},
		{
			// The next listed level above the default is past the maximum,
			// so the default moves down.
			name:          "DefaultStaysWithinMax",
			defaultEffort: "medium",
			maxEffort:     "medium",
			listed:        []string{"low", "high"},
			wantListed:    []string{"low"},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low"},
				Default:    "low",
			},
		},
		{
			name:          "LowestListedPassesMax",
			defaultEffort: "none",
			maxEffort:     "minimal",
			listed:        []string{"low", "high"},
			wantListed:    []string{"low"},
			want: chatprovider.ReasoningEfforts{
				Selectable: []string{"low"},
				Default:    "low",
			},
		},
		{
			name:          "ModelThatDoesNotReason",
			providerType:  database.AIProviderTypeGoogle,
			model:         "gemini-3.5-transcribe",
			defaultEffort: "low",
			maxEffort:     "medium",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.model == "" {
				tt.providerType, tt.model = database.AIProviderTypeOpenaiCompat, "some-model"
			}
			stored := codersdk.ChatModelCallConfig{
				ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: &tt.defaultEffort, Max: &tt.maxEffort},
				Capabilities:    codersdk.ChatModelCapabilities{ReasoningEfforts: tt.listed},
			}
			config := chatprovider.MoveDeprecatedReasoningSettings(stored, tt.providerType, tt.model)
			if tt.wantListed == nil {
				tt.wantListed = tt.listed
			}
			require.Equal(t, tt.wantListed, config.Capabilities.ReasoningEfforts)
			require.Equal(t, &codersdk.ChatModelReasoningEffortConfig{Default: &tt.defaultEffort}, config.ReasoningEffort)
			require.Equal(t, tt.want, chatprovider.ReasoningEffortsForModel(tt.providerType, tt.model, config))
			require.NotNil(t, stored.ReasoningEffort.Max, "input config must not be mutated")
		})
	}
}

// TestReasoningEffortsForModel_ModelData checks that each model in the model
// capability data gets the reasoning efforts the data gives it, and the
// data's default level when the config sets none.
func TestReasoningEffortsForModel_ModelData(t *testing.T) {
	t.Parallel()

	for providerType, models := range modelCapabilityData(t) {
		for model, capabilities := range models {
			unset := chatprovider.ReasoningEffortsForModel(providerType, model, codersdk.ChatModelCallConfig{})
			require.Equal(t, capabilities.DefaultReasoningEffort, unset.Default, "%s/%s", providerType, model)

			got := chatprovider.ReasoningEffortsForModel(providerType, model, codersdk.ChatModelCallConfig{
				ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("none")},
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
				ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("none")},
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
