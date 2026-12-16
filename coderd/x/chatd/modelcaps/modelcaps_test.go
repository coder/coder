package modelcaps_test

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/modelcaps"
)

func TestCatalogLookup(t *testing.T) {
	t.Parallel()

	var (
		levels   = modelcaps.Capabilities{Reasoning: true, ReasoningEfforts: []string{"low", "high"}}
		snapshot = modelcaps.Capabilities{Reasoning: true, ReasoningEfforts: []string{"high"}}
		budget   = modelcaps.Capabilities{Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{Max: 24576}}
		plain    = modelcaps.Capabilities{}
		host     = modelcaps.Capabilities{Reasoning: true, ReasoningEfforts: []string{"low"}}
		bedrock  = modelcaps.Capabilities{Reasoning: true, ReasoningEfforts: []string{"medium"}}
	)
	catalog := modelcaps.Catalog{
		database.AIProviderTypeOpenai: {
			"gpt-x":            levels,
			"gpt-x-2026-01-02": snapshot,
			"gpt-plain":        plain,
		},
		database.AIProviderTypeAnthropic: {
			"claude-x-1": levels,
			"claude-y":   snapshot,
		},
		database.AIProviderTypeAzure: {
			"gpt-x":     host,
			"host-only": host,
		},
		database.AIProviderTypeGoogle: {
			"gemini-x":         budget,
			"gemini-y-preview": snapshot,
		},
		database.AIProviderTypeBedrock: {
			"anthropic.claude-x-1": bedrock,
			"us.vendor.model-v1:0": budget,
			"host-only":            host,
		},
		database.AIProviderTypeOpenrouter: {
			"google/gemini-x": host,
		},
	}

	tests := []struct {
		name         string
		providerType database.AIProviderType
		modelID      string
		want         modelcaps.Capabilities
		wantOK       bool
	}{
		{
			name:         "ExactID",
			providerType: database.AIProviderTypeOpenai,
			modelID:      "gpt-x",
			want:         levels,
			wantOK:       true,
		},
		{
			name:         "ModelThatDoesNotReason",
			providerType: database.AIProviderTypeOpenai,
			modelID:      "gpt-plain",
			want:         plain,
			wantOK:       true,
		},
		{
			name:         "CaseAndSpaces",
			providerType: database.AIProviderTypeOpenai,
			modelID:      "  GPT-X ",
			want:         levels,
			wantOK:       true,
		},
		{
			name:         "DatedSnapshotTakesTheModelRow",
			providerType: database.AIProviderTypeOpenai,
			modelID:      "gpt-x-2026-03-05",
			want:         levels,
			wantOK:       true,
		},
		{
			name:         "CompactDateTakesTheModelRow",
			providerType: database.AIProviderTypeAnthropic,
			modelID:      "claude-x-1-20251001",
			want:         levels,
			wantOK:       true,
		},
		{
			name:         "DatedSnapshotWithItsOwnRow",
			providerType: database.AIProviderTypeOpenai,
			modelID:      "gpt-x-2026-01-02",
			want:         snapshot,
			wantOK:       true,
		},
		{
			name:         "OtherSuffixIsAnotherModel",
			providerType: database.AIProviderTypeOpenai,
			modelID:      "gpt-x-mini",
		},
		{
			name:         "VersionDigitIsAnotherModel",
			providerType: database.AIProviderTypeAnthropic,
			modelID:      "claude-y-5",
		},
		{
			name:         "PreviewWithMonthAndYearTakesThePreviewRow",
			providerType: database.AIProviderTypeGoogle,
			modelID:      "gemini-y-preview-09-2025",
			want:         snapshot,
			wantOK:       true,
		},
		{
			name:         "PreviewWithMonthAndDayTakesTheModelRow",
			providerType: database.AIProviderTypeGoogle,
			modelID:      "gemini-x-preview-06-17",
			want:         budget,
			wantOK:       true,
		},
		{
			name:         "BuildNumberTakesTheModelRow",
			providerType: database.AIProviderTypeGoogle,
			modelID:      "gemini-x-001",
			want:         budget,
			wantOK:       true,
		},
		{
			name:         "VariantTakesTheModelRow",
			providerType: database.AIProviderTypeOpenrouter,
			modelID:      "google/gemini-x:free",
			want:         host,
			wantOK:       true,
		},
		{
			name:         "GoogleResourceName",
			providerType: database.AIProviderTypeGoogle,
			modelID:      "models/gemini-x",
			want:         budget,
			wantOK:       true,
		},
		{
			name:         "BedrockInferenceProfileARN",
			providerType: database.AIProviderTypeBedrock,
			modelID:      "arn:aws:bedrock:us-east-1:123456789012:inference-profile/us.vendor.model-v1:0",
			want:         budget,
			wantOK:       true,
		},
		{
			name:         "BedrockRegionTakesTheBedrockRow",
			providerType: database.AIProviderTypeBedrock,
			modelID:      "apac.anthropic.claude-x-1",
			want:         bedrock,
			wantOK:       true,
		},
		{
			name:         "BedrockClaudeWithoutVendorPrefix",
			providerType: database.AIProviderTypeBedrock,
			modelID:      "claude-x-1",
			want:         bedrock,
			wantOK:       true,
		},
		{
			name:         "MakerRowOnATypeWithNoRows",
			providerType: database.AIProviderTypeOpenaiCompat,
			modelID:      "gpt-x-2026-03-05",
			want:         levels,
			wantOK:       true,
		},
		{
			name:         "MakerRowOnATypeWithOtherRows",
			providerType: database.AIProviderTypeAzure,
			modelID:      "claude-x-1",
			want:         levels,
			wantOK:       true,
		},
		{
			name:         "OwnRowBeforeTheMakerRow",
			providerType: database.AIProviderTypeAzure,
			modelID:      "gpt-x-2026-01-02",
			want:         host,
			wantOK:       true,
		},
		{
			name:         "OwnRowWithAPath",
			providerType: database.AIProviderTypeOpenrouter,
			modelID:      "google/gemini-x",
			want:         host,
			wantOK:       true,
		},
		{
			name:         "MakerRowForTheLastPathSegment",
			providerType: database.AIProviderTypeOpenaiCompat,
			modelID:      " Vendor/Gemini-X ",
			want:         budget,
			wantOK:       true,
		},
		{
			name:         "MakerRowForADatedSnapshotWithAPath",
			providerType: database.AIProviderTypeOpenaiCompat,
			modelID:      "vendor/gpt-x-2026-03-05",
			want:         levels,
			wantOK:       true,
		},
		{
			name:         "MakerRowForABedrockClaudeWithNoBedrockRow",
			providerType: database.AIProviderTypeBedrock,
			modelID:      "claude-y",
			want:         snapshot,
			wantOK:       true,
		},
		{
			name:         "MakerRowForABedrockRegionWithNoBedrockRow",
			providerType: database.AIProviderTypeBedrock,
			modelID:      "us-gov.anthropic.claude-y",
			want:         snapshot,
			wantOK:       true,
		},
		{
			name:         "MakerRowForABedrockARNWithARegion",
			providerType: database.AIProviderTypeBedrock,
			modelID:      "arn:aws:bedrock:ap-southeast-2:123456789012:inference-profile/apac.anthropic.claude-y",
			want:         snapshot,
			wantOK:       true,
		},
		{
			name:         "MakerRowOnAnotherMakerType",
			providerType: database.AIProviderTypeOpenai,
			modelID:      "gemini-x",
			want:         budget,
			wantOK:       true,
		},
		{
			name:         "HostRowIsNotReadFromAnotherType",
			providerType: database.AIProviderTypeOpenaiCompat,
			modelID:      "host-only",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := catalog.Lookup(tt.providerType, tt.modelID)
			require.Equal(t, tt.wantOK, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestWrite(t *testing.T) {
	t.Parallel()

	catalog := modelcaps.Catalog{
		database.AIProviderTypeOpenai: {
			"gpt-x":     {Reasoning: true, ReasoningEfforts: []string{"low", "high"}, ImageInput: ptr.Ref(true)},
			"gpt-plain": {ImageInput: ptr.Ref(false)},
		},
		database.AIProviderTypeGoogle: {
			"gemini-x": {Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{Max: 24576}},
			"gemini-y": {Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{Min: 128}},
		},
	}

	var out bytes.Buffer
	require.NoError(t, modelcaps.Write(&out, catalog))
	require.Equal(t, `{
  "google": {
    "gemini-x": {"reasoning":true,"thinking_budget":{"min":0,"max":24576}},
    "gemini-y": {"reasoning":true,"thinking_budget":{"min":128}}
  },
  "openai": {
    "gpt-plain": {"reasoning":false,"image_input":false},
    "gpt-x": {"reasoning":true,"reasoning_efforts":["low","high"],"image_input":true}
  }
}
`, out.String())
}

// TestEmbeddedData reads the real capabilities.json, so a corrupted or
// hand-edited file, or a row the lookup cannot reach, fails here and not in a
// running server. It makes no assertion about a model: the rows change with
// each refresh from upstream.
func TestEmbeddedData(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("data/capabilities.json")
	require.NoError(t, err)

	var catalog modelcaps.Catalog
	require.NoError(t, json.Unmarshal(data, &catalog))
	require.NotEmpty(t, catalog)

	var out bytes.Buffer
	require.NoError(t, modelcaps.Write(&out, catalog))
	require.True(t, bytes.Equal(data, out.Bytes()), "capabilities.json is not in the form the generator writes; regenerate it with `make gen/aibridge-prices`")

	for providerType, models := range catalog {
		for modelID, want := range models {
			got, ok := modelcaps.Lookup(providerType, modelID)
			require.True(t, ok, "%s/%s", providerType, modelID)
			require.Equal(t, want, got, "%s/%s", providerType, modelID)
		}
	}
}
