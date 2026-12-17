package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/modelcaps"
)

func upstreamFromJSON(t *testing.T, upstreamJSON string) map[string]upstreamProvider {
	t.Helper()
	var upstream map[string]upstreamProvider
	require.NoError(t, json.Unmarshal([]byte(upstreamJSON), &upstream))
	return upstream
}

func TestBuildCapabilities(t *testing.T) {
	t.Parallel()

	upstream := upstreamFromJSON(t, `{
		"openai": {
			"models": {
				"GPT-Levels": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["high", "none", "low"]}]
				},
				"gpt-toggle": {
					"reasoning": true,
					"reasoning_options": [{"type": "toggle"}, {"type": "effort", "values": ["low", "max"]}]
				},
				"gpt-levels-and-budget": {
					"reasoning": true,
					"reasoning_options": [
						{"type": "effort", "values": ["low", "high"]},
						{"type": "budget_tokens", "min": 1024}
					]
				},
				"gpt-unknown-level": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "ultra", "high"]}]
				},
				"gpt-unknown-option": {
					"reasoning": true,
					"reasoning_options": [{"type": "summary"}, {"type": "effort", "values": ["low"]}]
				},
				"gpt-no-options": {"reasoning": true},
				"gpt-default": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "high"]}],
					"reasoning_default": "low",
					"canonical_model_id": "mistral/mistral-x"
				},
				"gpt-default-unlisted": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "high"]}],
					"reasoning_default": "medium"
				},
				"gpt-maker-default": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low", "high"]}],
					"canonical_model_id": "mistral/mistral-x"
				},
				"gpt-maker-unlisted": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low"]}],
					"canonical_model_id": "mistral/mistral-x"
				},
				"gpt-plain": {"reasoning": false, "reasoning_options": null},
				"gpt-not-described": {"name": "GPT Not Described"},
				"gpt-vision": {
					"reasoning": false,
					"modalities": {"input": ["text", "image", "pdf"], "output": ["text"]}
				},
				"gpt-draws": {
					"reasoning": false,
					"modalities": {"input": ["text"], "output": ["text", "image"]}
				},
				"gpt-no-input-listed": {"reasoning": false, "modalities": {"output": ["text"]}}
			}
		},
		"google": {
			"models": {
				"gemini-budget": {
					"reasoning": true,
					"reasoning_options": [{"type": "budget_tokens", "min": 128, "max": 32768}]
				},
				"gemini-budget-toggle": {
					"reasoning": true,
					"reasoning_options": [{"type": "toggle"}, {"type": "budget_tokens", "min": 1024, "max": 24576}]
				},
				"gemini-budget-from-zero": {
					"reasoning": true,
					"reasoning_options": [{"type": "budget_tokens", "min": 0}]
				},
				"gemini-budget-no-minimum": {
					"reasoning": true,
					"reasoning_options": [{"type": "budget_tokens", "max": 8192}]
				},
				"gemini-no-known-level": {
					"reasoning": true,
					"reasoning_options": [
						{"type": "effort", "values": ["default"]},
						{"type": "budget_tokens", "min": 128}
					]
				}
			}
		},
		"mistral": {
			"models": {
				"mistral-x": {"reasoning": true, "reasoning_default": "high"}
			}
		}
	}`)

	got, err := buildCapabilities(upstream, []string{"google", "openai"})
	require.NoError(t, err)
	require.Equal(t, modelcaps.Catalog{
		database.AIProviderTypeOpenai: {
			"gpt-levels":            {Reasoning: true, ReasoningEfforts: []string{"none", "low", "high"}},
			"gpt-toggle":            {Reasoning: true, ReasoningEfforts: []string{"none", "low", "max"}},
			"gpt-levels-and-budget": {Reasoning: true, ReasoningEfforts: []string{"low", "high"}},
			"gpt-unknown-level":     {Reasoning: true, ReasoningEfforts: []string{"low", "high"}},
			"gpt-unknown-option":    {Reasoning: true, ReasoningEfforts: []string{"low"}},
			"gpt-no-options":        {Reasoning: true},
			"gpt-default":           {Reasoning: true, ReasoningEfforts: []string{"low", "high"}, DefaultReasoningEffort: "low"},
			"gpt-default-unlisted":  {Reasoning: true, ReasoningEfforts: []string{"low", "high"}},
			"gpt-maker-default":     {Reasoning: true, ReasoningEfforts: []string{"low", "high"}, DefaultReasoningEffort: "high"},
			"gpt-maker-unlisted":    {Reasoning: true, ReasoningEfforts: []string{"low"}},
			"gpt-plain":             {},
			"gpt-vision":            {ImageInput: ptr.Ref(true)},
			"gpt-draws":             {ImageInput: ptr.Ref(false)},
			"gpt-no-input-listed":   {},
		},
		database.AIProviderTypeGoogle: {
			"gemini-budget":            {Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{Min: 128, Max: 32768}},
			"gemini-budget-toggle":     {Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{Max: 24576}},
			"gemini-budget-from-zero":  {Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{}},
			"gemini-budget-no-minimum": {Reasoning: true},
			"gemini-no-known-level":    {Reasoning: true, ThinkingBudget: &modelcaps.TokenRange{Min: 128}},
		},
	}, got)
}

func TestBuildCapabilitiesErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		upstream    string
		errContains string
	}{
		{
			name: "IDsThatDifferOnlyInCase",
			upstream: `{"openai": {"models": {
				"gpt-x": {"reasoning": true},
				"GPT-X": {"reasoning": false}
			}}}`,
			errContains: "differs from another only in case",
		},
		{
			name: "ProviderWithNoReasoningField",
			upstream: `{"openai": {"models": {
				"gpt-x": {"name": "GPT X"}
			}}}`,
			errContains: `provider "openai" has no model with a reasoning field`,
		},
		{
			name: "NoModelListsAReasoningEffort",
			upstream: `{"openai": {"models": {
				"gpt-x": {"reasoning": true, "reasoning_options": [{"type": "effort", "values": ["ultra"]}]},
				"gpt-plain": {"reasoning": false}
			}}}`,
			errContains: "no model lists a reasoning effort",
		},
		{
			name: "NoModelHasADefaultReasoningEffort",
			upstream: `{"openai": {"models": {
				"gpt-x": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low"]}],
					"modalities": {"input": ["text", "image"]}
				}
			}}}`,
			errContains: "no model has a default reasoning effort",
		},
		{
			name: "NoModelListsItsInput",
			upstream: `{"openai": {"models": {
				"gpt-x": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low"]}],
					"reasoning_default": "low"
				}
			}}}`,
			errContains: "no model takes images as input",
		},
		{
			name: "NoModelListsImageAsInput",
			upstream: `{"openai": {"models": {
				"gpt-x": {
					"reasoning": true,
					"reasoning_options": [{"type": "effort", "values": ["low"]}],
					"reasoning_default": "low",
					"modalities": {"input": ["text", "vision"]}
				}
			}}}`,
			errContains: "no model takes images as input",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := buildCapabilities(upstreamFromJSON(t, tt.upstream), []string{"openai"})
			require.ErrorContains(t, err, tt.errContains)
		})
	}
}
