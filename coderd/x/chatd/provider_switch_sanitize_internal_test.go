package chatd

import (
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
)

func providerExecutedToolCall(id string) codersdk.ChatMessagePart {
	p := codersdk.ChatMessageToolCall(id, "web_search", json.RawMessage(`{"query":"x"}`))
	p.ProviderExecuted = true
	return p
}

func providerExecutedToolResult(id string) codersdk.ChatMessagePart {
	p := codersdk.ChatMessageToolResult(id, "web_search", json.RawMessage(`{"ok":true}`), false, false)
	p.ProviderExecuted = true
	return p
}

func sanitizeAssistantRow(t *testing.T, cfg uuid.UUID, parts ...codersdk.ChatMessagePart) database.ChatMessage {
	t.Helper()
	content, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	return database.ChatMessage{
		Role:           database.ChatMessageRoleAssistant,
		ModelConfigID:  uuid.NullUUID{UUID: cfg, Valid: cfg != uuid.Nil},
		Content:        content,
		ContentVersion: chatprompt.ContentVersionV1,
	}
}

func sanitizeUserRow(t *testing.T, s string) database.ChatMessage {
	t.Helper()
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(s)})
	require.NoError(t, err)
	return database.ChatMessage{
		Role:           database.ChatMessageRoleUser,
		Content:        content,
		ContentVersion: chatprompt.ContentVersionV1,
	}
}

func TestStripForeignProviderStateRows(t *testing.T) {
	t.Parallel()

	const model = "model-a"
	source := func(identity string) reasoningProvenance {
		return reasoningProvenance{ProviderIdentity: identity, Model: model}
	}
	at := func(src reasoningProvenance, credential string, epoch int) reasoningProvenance {
		src.Credential = credential
		src.Epoch = epoch
		return src
	}

	anthropic := source("anthropic")
	bedrock := source("bedrock")
	openai := source("openai")
	vllm := source(uuid.NewString())
	together := source(uuid.NewString())
	openAIInstance := source(uuid.NewString())
	otherOpenAIInstance := source(uuid.NewString())
	openAIInstanceOtherModel := reasoningProvenance{ProviderIdentity: openAIInstance.ProviderIdentity, Model: "model-b"}

	anthropicCfg := uuid.New()
	openAICfg := uuid.New()
	unknownCfg := uuid.New()
	vllmCfg := uuid.New()
	openAIInstanceCfg := uuid.New()
	openAIInstanceOtherCfg := uuid.New()
	openAIInstanceOtherModelCfg := uuid.New()

	peCall := providerExecutedToolCall
	peResult := providerExecutedToolResult
	localCall := func(id string) codersdk.ChatMessagePart {
		return codersdk.ChatMessageToolCall(id, "read_file", json.RawMessage(`{}`))
	}
	text := codersdk.ChatMessageText
	encryptedReasoning := "encrypted-blob"
	openAIReasoning := chatprompt.PartFromContent(fantasy.ReasoningContent{
		ProviderMetadata: fantasy.ProviderMetadata{
			fantasyopenai.Name: &fantasyopenai.ResponsesReasoningMetadata{
				ItemID:           "rs_1",
				EncryptedContent: &encryptedReasoning,
				Summary:          []string{},
				Finalized:        true,
			},
		},
	})
	legacyReasoning := chatprompt.PartFromContent(fantasy.ReasoningContent{
		Text: "summary",
		ProviderMetadata: fantasy.ProviderMetadata{
			fantasyopenai.Name: &fantasyopenai.ResponsesReasoningMetadata{ItemID: "rs_legacy"},
		},
	})
	stamped := func(src reasoningProvenance) codersdk.ChatMessagePart {
		p := openAIReasoning
		p.ProviderIdentity = src.ProviderIdentity
		p.ProviderModel = src.Model
		p.ProviderCredential = src.Credential
		p.ReasoningEpoch = src.Epoch
		return p
	}

	sourceByConfig := map[uuid.UUID]reasoningProvenance{
		anthropicCfg:                anthropic,
		openAICfg:                   openai,
		vllmCfg:                     vllm,
		openAIInstanceCfg:           openAIInstance,
		openAIInstanceOtherCfg:      openAIInstance,
		openAIInstanceOtherModelCfg: openAIInstanceOtherModel,
	}
	resolver := func(id uuid.NullUUID) reasoningProvenance {
		return sourceByConfig[id.UUID]
	}
	partsOf := func(t *testing.T, row database.ChatMessage) []codersdk.ChatMessagePart {
		t.Helper()
		parts, err := chatprompt.ParseContent(row)
		require.NoError(t, err)
		return parts
	}
	hi := sanitizeUserRow(t, "hi")
	again := sanitizeUserRow(t, "again")
	asst := func(cfg uuid.UUID, parts ...codersdk.ChatMessagePart) database.ChatMessage {
		return sanitizeAssistantRow(t, cfg, parts...)
	}

	deployment := at(openAIInstance, reasoningCredentialDeployment, 0)
	userCred := at(openAIInstance, reasoningCredentialUser, 0)
	epoch1 := at(openAIInstance, "", 1)

	type rowExpect struct {
		sameAs int // >= 0: got[i] == rows[sameAs]
		parts  []codersdk.ChatMessagePart
	}
	same := func(idx int) rowExpect { return rowExpect{sameAs: idx} }
	parts := func(ps ...codersdk.ChatMessagePart) rowExpect { return rowExpect{sameAs: -1, parts: ps} }

	tests := []struct {
		name      string
		rows      []database.ChatMessage
		target    reasoningProvenance
		wantRows  []rowExpect // nil means rows unchanged and zero stats
		wantStats providerSwitchStripStats
	}{
		{
			name:   "same provider kept",
			rows:   []database.ChatMessage{hi, asst(anthropicCfg, peCall("ws"), peResult("ws"), text("done"))},
			target: anthropic,
		},
		{
			name:      "anthropic to bedrock drops provider blocks",
			rows:      []database.ChatMessage{hi, asst(anthropicCfg, peCall("ws"), peResult("ws"), text("done"))},
			target:    bedrock,
			wantRows:  []rowExpect{same(0), parts(text("done"))},
			wantStats: providerSwitchStripStats{RemovedToolCalls: 1, RemovedToolResults: 1},
		},
		{
			name:      "foreign-only row dropped",
			rows:      []database.ChatMessage{hi, asst(anthropicCfg, peCall("ws")), again},
			target:    bedrock,
			wantRows:  []rowExpect{same(0), same(2)},
			wantStats: providerSwitchStripStats{RemovedToolCalls: 1, DroppedMessages: 1},
		},
		{
			name: "multi-provider keeps native strips foreign",
			rows: []database.ChatMessage{
				asst(openAICfg, peCall("os"), peResult("os"), text("openai")),
				asst(anthropicCfg, peCall("as"), peResult("as"), text("anthropic")),
			},
			target:    anthropic,
			wantRows:  []rowExpect{parts(text("openai")), same(1)},
			wantStats: providerSwitchStripStats{RemovedToolCalls: 1, RemovedToolResults: 1},
		},
		{
			name:   "non-provider-executed parts untouched",
			rows:   []database.ChatMessage{asst(anthropicCfg, text("hello"), localCall("local"))},
			target: bedrock,
		},
		{
			name:   "empty target is a no-op",
			rows:   []database.ChatMessage{asst(anthropicCfg, peCall("ws"), peResult("ws"))},
			target: reasoningProvenance{},
		},
		{
			name:      "unknown origin fails closed",
			rows:      []database.ChatMessage{asst(unknownCfg, peResult("ws"), text("done"))},
			target:    bedrock,
			wantRows:  []rowExpect{parts(text("done"))},
			wantStats: providerSwitchStripStats{RemovedToolResults: 1},
		},
		{
			name: "unparsable foreign row kept unchanged",
			rows: []database.ChatMessage{{
				Role:           database.ChatMessageRoleAssistant,
				ModelConfigID:  uuid.NullUUID{UUID: anthropicCfg, Valid: true},
				Content:        pqtype.NullRawMessage{RawMessage: []byte("{not json"), Valid: true},
				ContentVersion: chatprompt.ContentVersionV1,
			}},
			target: bedrock,
		},
		{
			name:      "same type different instance drops provider blocks",
			rows:      []database.ChatMessage{hi, asst(vllmCfg, peCall("ws"), peResult("ws"), text("done"))},
			target:    together,
			wantRows:  []rowExpect{same(0), parts(text("done"))},
			wantStats: providerSwitchStripStats{RemovedToolCalls: 1, RemovedToolResults: 1},
		},
		{
			name:   "same instance different config keeps OpenAI reasoning",
			rows:   []database.ChatMessage{hi, asst(openAIInstanceOtherCfg, openAIReasoning, localCall("local"))},
			target: openAIInstance,
		},
		{
			name:      "foreign instance drops OpenAI reasoning",
			rows:      []database.ChatMessage{hi, asst(openAIInstanceCfg, openAIReasoning, legacyReasoning, codersdk.ChatMessageReasoning("plain"), text("visible"), localCall("local"))},
			target:    otherOpenAIInstance,
			wantRows:  []rowExpect{same(0), parts(codersdk.ChatMessageReasoning("plain"), text("visible"), localCall("local"))},
			wantStats: providerSwitchStripStats{RemovedReasoning: 2},
		},
		{
			name:      "unknown origin drops OpenAI reasoning",
			rows:      []database.ChatMessage{asst(unknownCfg, openAIReasoning, text("done"))},
			target:    openAIInstance,
			wantRows:  []rowExpect{parts(text("done"))},
			wantStats: providerSwitchStripStats{RemovedReasoning: 1},
		},
		{
			name:      "stamped foreign reasoning dropped from native row",
			rows:      []database.ChatMessage{asst(openAIInstanceCfg, stamped(otherOpenAIInstance), peCall("ws"), text("done"))},
			target:    openAIInstance,
			wantRows:  []rowExpect{parts(peCall("ws"), text("done"))},
			wantStats: providerSwitchStripStats{RemovedReasoning: 1},
		},
		{
			name:      "stamped native reasoning kept after config moved",
			rows:      []database.ChatMessage{asst(openAIInstanceCfg, stamped(otherOpenAIInstance), peCall("ws"), text("done"))},
			target:    otherOpenAIInstance,
			wantRows:  []rowExpect{parts(stamped(otherOpenAIInstance), text("done"))},
			wantStats: providerSwitchStripStats{RemovedToolCalls: 1},
		},
		{
			name:      "stamped reasoning from another model dropped",
			rows:      []database.ChatMessage{asst(openAIInstanceCfg, stamped(openAIInstanceOtherModel), peCall("ws"), text("done"))},
			target:    openAIInstance,
			wantRows:  []rowExpect{parts(peCall("ws"), text("done"))},
			wantStats: providerSwitchStripStats{RemovedReasoning: 1},
		},
		{
			name:      "unstamped reasoning from another model on same instance dropped",
			rows:      []database.ChatMessage{asst(openAIInstanceOtherModelCfg, openAIReasoning, peCall("ws"), text("done"))},
			target:    openAIInstance,
			wantRows:  []rowExpect{parts(peCall("ws"), text("done"))},
			wantStats: providerSwitchStripStats{RemovedReasoning: 1},
		},
		{
			name:   "unstamped reasoning follows row origin/native",
			rows:   []database.ChatMessage{asst(openAIInstanceCfg, stamped(openAIInstance), openAIReasoning, text("done"))},
			target: openAIInstance,
		},
		{
			name:      "unstamped reasoning follows row origin/foreign",
			rows:      []database.ChatMessage{asst(openAIInstanceCfg, stamped(openAIInstance), openAIReasoning, text("done"))},
			target:    otherOpenAIInstance,
			wantRows:  []rowExpect{parts(text("done"))},
			wantStats: providerSwitchStripStats{RemovedReasoning: 2},
		},
		{
			name:   "same instance keeps provider blocks",
			rows:   []database.ChatMessage{hi, asst(vllmCfg, peCall("ws"), peResult("ws"), text("done"))},
			target: vllm,
		},
		{
			name: "stamped reasoning from another credential dropped",
			rows: []database.ChatMessage{
				asst(openAIInstanceCfg, stamped(deployment), text("deployment")),
				asst(openAIInstanceCfg, stamped(userCred), text("user")),
			},
			target:    userCred,
			wantRows:  []rowExpect{parts(text("deployment")), same(1)},
			wantStats: providerSwitchStripStats{RemovedReasoning: 1},
		},
		{
			name: "reasoning from an earlier epoch dropped",
			rows: []database.ChatMessage{
				asst(openAIInstanceCfg, openAIReasoning, text("unstamped")),
				asst(openAIInstanceCfg, stamped(openAIInstance), text("rejected")),
				asst(openAIInstanceCfg, stamped(epoch1), text("current")),
			},
			target:    epoch1,
			wantRows:  []rowExpect{parts(text("unstamped")), parts(text("rejected")), same(2)},
			wantStats: providerSwitchStripStats{RemovedReasoning: 2},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, stats := stripForeignProviderStateRows(tc.rows, tc.target, resolver)
			if tc.wantRows == nil {
				require.Equal(t, tc.rows, got)
				require.Zero(t, stats)
				return
			}
			require.Len(t, got, len(tc.wantRows))
			for i, want := range tc.wantRows {
				if want.sameAs >= 0 {
					require.Equal(t, tc.rows[want.sameAs], got[i])
				} else {
					require.Equal(t, want.parts, partsOf(t, got[i]))
				}
			}
			require.Equal(t, tc.wantStats, stats)
		})
	}

	t.Run("current epoch is per provider model and credential", func(t *testing.T) {
		t.Parallel()
		// A step with no reasoning records its epoch on its first part.
		marker := text("no reasoning")
		stampReasoningProvenance(&marker, at(openAIInstance, reasoningCredentialDeployment, 3))
		rows := []database.ChatMessage{
			hi,
			asst(openAIInstanceCfg, stamped(at(openAIInstance, reasoningCredentialDeployment, 2)), openAIReasoning),
			asst(openAIInstanceCfg, marker),
			asst(openAIInstanceOtherModelCfg, stamped(at(openAIInstanceOtherModel, reasoningCredentialDeployment, 4))),
			asst(openAIInstanceCfg, stamped(at(openAIInstance, reasoningCredentialUser, 5))),
			asst(openAIInstanceCfg, stamped(at(otherOpenAIInstance, reasoningCredentialDeployment, 6))),
		}
		require.Equal(t, 3, currentReasoningEpoch(rows, deployment))
		require.Equal(t, 4, currentReasoningEpoch(rows, at(openAIInstanceOtherModel, reasoningCredentialDeployment, 0)))
		require.Equal(t, 5, currentReasoningEpoch(rows, userCred))
		require.Equal(t, 6, currentReasoningEpoch(rows, at(otherOpenAIInstance, reasoningCredentialDeployment, 0)))
		require.Zero(t, currentReasoningEpoch(rows, at(vllm, reasoningCredentialDeployment, 0)))
	})
}

func TestPendingUserSegmentDerivedBeforeProviderSwitchSanitization(t *testing.T) {
	t.Parallel()

	foreignCfg := uuid.New()
	rows := []database.ChatMessage{
		sanitizeUserRow(t, "answered question"),
		sanitizeAssistantRow(t, foreignCfg, providerExecutedToolCall("ws")),
		sanitizeUserRow(t, "pending"),
	}

	origin := func(uuid.NullUUID) reasoningProvenance {
		return reasoningProvenance{ProviderIdentity: "openai"}
	}

	// Segment first: only the truly unanswered tail is pending, and the
	// foreign assistant row counts as preceding assistant context even
	// though sanitization is about to drop it.
	start := pendingUserSegmentStart(rows)
	require.Equal(t, 2, start)

	// The sanitizer drops the emptied foreign assistant row from the
	// head; the answered user row stays in the head regardless, and the
	// segment derived above is unaffected.
	head, stats := stripForeignProviderStateRows(rows[:start], reasoningProvenance{ProviderIdentity: "anthropic"}, origin)
	require.Equal(t, 1, stats.DroppedMessages)
	require.Len(t, head, 1)
	require.Equal(t, database.ChatMessageRoleUser, head[0].Role)

	// Deriving the segment after sanitization would find no assistant
	// row at all and therefore no pending segment.
	sanitizedAll, _ := stripForeignProviderStateRows(rows, reasoningProvenance{ProviderIdentity: "anthropic"}, origin)
	require.Equal(t, len(sanitizedAll), pendingUserSegmentStart(sanitizedAll))
}
