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

func TestStripForeignProviderStateRows(t *testing.T) {
	t.Parallel()
	const model = "model-a"
	src := func(id string) reasoningProvenance { return reasoningProvenance{ProviderIdentity: id, Model: model} }
	at := func(p reasoningProvenance, cred string, epoch int) reasoningProvenance {
		p.Credential, p.Epoch = cred, epoch
		return p
	}
	anthropic, bedrock, openai := src("anthropic"), src("bedrock"), src("openai")
	vllm, together := src(uuid.NewString()), src(uuid.NewString())
	oaiInst, otherOAIInst := src(uuid.NewString()), src(uuid.NewString())
	oaiOtherModel := reasoningProvenance{ProviderIdentity: oaiInst.ProviderIdentity, Model: "model-b"}

	anthropicCfg, openAICfg, unknownCfg, vllmCfg := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	oaiCfg, oaiOtherCfg, oaiOtherModelCfg := uuid.New(), uuid.New(), uuid.New()

	peCall := func(id string) codersdk.ChatMessagePart {
		p := codersdk.ChatMessageToolCall(id, "web_search", json.RawMessage(`{"query":"x"}`))
		p.ProviderExecuted = true
		return p
	}
	peRes := func(id string) codersdk.ChatMessagePart {
		p := codersdk.ChatMessageToolResult(id, "web_search", json.RawMessage(`{"ok":true}`), false, false)
		p.ProviderExecuted = true
		return p
	}
	localCall := func(id string) codersdk.ChatMessagePart {
		return codersdk.ChatMessageToolCall(id, "read_file", json.RawMessage(`{}`))
	}
	text := codersdk.ChatMessageText
	enc := "encrypted-blob"
	oaiReason := chatprompt.PartFromContent(fantasy.ReasoningContent{
		ProviderMetadata: fantasy.ProviderMetadata{fantasyopenai.Name: &fantasyopenai.ResponsesReasoningMetadata{ItemID: "rs_1", EncryptedContent: &enc, Summary: []string{}, Finalized: true}},
	})
	legacyReason := chatprompt.PartFromContent(fantasy.ReasoningContent{
		Text: "summary", ProviderMetadata: fantasy.ProviderMetadata{fantasyopenai.Name: &fantasyopenai.ResponsesReasoningMetadata{ItemID: "rs_legacy"}},
	})
	stamp := func(p reasoningProvenance) codersdk.ChatMessagePart {
		out := oaiReason
		out.ProviderIdentity, out.ProviderModel, out.ProviderCredential, out.ReasoningEpoch = p.ProviderIdentity, p.Model, p.Credential, p.Epoch
		return out
	}
	aRow := func(cfg uuid.UUID, parts ...codersdk.ChatMessagePart) database.ChatMessage {
		c, err := chatprompt.MarshalParts(parts)
		require.NoError(t, err)
		return database.ChatMessage{Role: database.ChatMessageRoleAssistant, ModelConfigID: uuid.NullUUID{UUID: cfg, Valid: cfg != uuid.Nil}, Content: c, ContentVersion: chatprompt.ContentVersionV1}
	}
	uRow := func(s string) database.ChatMessage {
		c, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{text(s)})
		require.NoError(t, err)
		return database.ChatMessage{Role: database.ChatMessageRoleUser, Content: c, ContentVersion: chatprompt.ContentVersionV1}
	}
	partsOf := func(row database.ChatMessage) []codersdk.ChatMessagePart {
		p, err := chatprompt.ParseContent(row)
		require.NoError(t, err)
		return p
	}
	byCfg := map[uuid.UUID]reasoningProvenance{
		anthropicCfg: anthropic, openAICfg: openai, vllmCfg: vllm,
		oaiCfg: oaiInst, oaiOtherCfg: oaiInst, oaiOtherModelCfg: oaiOtherModel,
	}
	resolver := func(id uuid.NullUUID) reasoningProvenance { return byCfg[id.UUID] }

	// No-op / preserved cases.
	for _, tc := range []struct {
		name   string
		rows   []database.ChatMessage
		target reasoningProvenance
	}{
		{"same provider", []database.ChatMessage{uRow("hi"), aRow(anthropicCfg, peCall("ws"), peRes("ws"), text("done"))}, anthropic},
		{"non-PE untouched", []database.ChatMessage{aRow(anthropicCfg, text("hello"), localCall("local"))}, bedrock},
		{"empty target", []database.ChatMessage{aRow(anthropicCfg, peCall("ws"), peRes("ws"))}, reasoningProvenance{}},
		{"unparsable kept", []database.ChatMessage{{Role: database.ChatMessageRoleAssistant, ModelConfigID: uuid.NullUUID{UUID: anthropicCfg, Valid: true}, Content: pqtype.NullRawMessage{RawMessage: []byte("{bad"), Valid: true}, ContentVersion: chatprompt.ContentVersionV1}}, bedrock},
		{"same instance diff cfg keeps OAI reasoning", []database.ChatMessage{uRow("hi"), aRow(oaiOtherCfg, oaiReason, localCall("local"))}, oaiInst},
		{"same instance keeps PE", []database.ChatMessage{uRow("hi"), aRow(vllmCfg, peCall("ws"), peRes("ws"), text("done"))}, vllm},
		{"unstamped native follows row", []database.ChatMessage{aRow(oaiCfg, stamp(oaiInst), oaiReason, text("done"))}, oaiInst},
	} {
		got, stats := stripForeignProviderStateRows(tc.rows, tc.target, resolver)
		require.Equal(t, tc.rows, got, tc.name)
		require.Zero(t, stats, tc.name)
	}

	// Stripping & dropping cases.
	for _, tc := range []struct {
		name      string
		rows      []database.ChatMessage
		target    reasoningProvenance
		wantLen   int
		checkIdx  int
		wantParts []codersdk.ChatMessagePart
		wantStats providerSwitchStripStats
	}{
		{"anthropic->bedrock", []database.ChatMessage{uRow("hi"), aRow(anthropicCfg, peCall("ws"), peRes("ws"), text("done"))}, bedrock, 2, 1, []codersdk.ChatMessagePart{text("done")}, providerSwitchStripStats{RemovedToolCalls: 1, RemovedToolResults: 1}},
		{"foreign-only dropped", []database.ChatMessage{uRow("hi"), aRow(anthropicCfg, peCall("ws")), uRow("again")}, bedrock, 2, 1, []codersdk.ChatMessagePart{text("again")}, providerSwitchStripStats{RemovedToolCalls: 1, DroppedMessages: 1}},
		{"multi-provider", []database.ChatMessage{aRow(openAICfg, peCall("os"), peRes("os"), text("openai")), aRow(anthropicCfg, peCall("as"), peRes("as"), text("anthropic"))}, anthropic, 2, 0, []codersdk.ChatMessagePart{text("openai")}, providerSwitchStripStats{RemovedToolCalls: 1, RemovedToolResults: 1}},
		{"unknown origin fails closed", []database.ChatMessage{aRow(unknownCfg, peRes("ws"), text("done"))}, bedrock, 1, 0, []codersdk.ChatMessagePart{text("done")}, providerSwitchStripStats{RemovedToolResults: 1}},
		{"same type diff instance", []database.ChatMessage{uRow("hi"), aRow(vllmCfg, peCall("ws"), peRes("ws"), text("done"))}, together, 2, 1, []codersdk.ChatMessagePart{text("done")}, providerSwitchStripStats{RemovedToolCalls: 1, RemovedToolResults: 1}},
		{"foreign instance drops OAI reasoning", []database.ChatMessage{uRow("hi"), aRow(oaiCfg, oaiReason, legacyReason, codersdk.ChatMessageReasoning("plain"), text("vis"), localCall("local"))}, otherOAIInst, 2, 1, []codersdk.ChatMessagePart{codersdk.ChatMessageReasoning("plain"), text("vis"), localCall("local")}, providerSwitchStripStats{RemovedReasoning: 2}},
		{"unknown origin drops OAI reasoning", []database.ChatMessage{aRow(unknownCfg, oaiReason, text("done"))}, oaiInst, 1, 0, []codersdk.ChatMessagePart{text("done")}, providerSwitchStripStats{RemovedReasoning: 1}},
		{"stamped foreign dropped", []database.ChatMessage{aRow(oaiCfg, stamp(otherOAIInst), peCall("ws"), text("done"))}, oaiInst, 1, 0, []codersdk.ChatMessagePart{peCall("ws"), text("done")}, providerSwitchStripStats{RemovedReasoning: 1}},
		{"stamped native kept after cfg moved", []database.ChatMessage{aRow(oaiCfg, stamp(otherOAIInst), peCall("ws"), text("done"))}, otherOAIInst, 1, 0, []codersdk.ChatMessagePart{stamp(otherOAIInst), text("done")}, providerSwitchStripStats{RemovedToolCalls: 1}},
		{"stamped other model dropped", []database.ChatMessage{aRow(oaiCfg, stamp(oaiOtherModel), peCall("ws"), text("done"))}, oaiInst, 1, 0, []codersdk.ChatMessagePart{peCall("ws"), text("done")}, providerSwitchStripStats{RemovedReasoning: 1}},
		{"unstamped other model dropped", []database.ChatMessage{aRow(oaiOtherModelCfg, oaiReason, peCall("ws"), text("done"))}, oaiInst, 1, 0, []codersdk.ChatMessagePart{peCall("ws"), text("done")}, providerSwitchStripStats{RemovedReasoning: 1}},
		{"unstamped foreign drops both", []database.ChatMessage{aRow(oaiCfg, stamp(oaiInst), oaiReason, text("done"))}, otherOAIInst, 1, 0, []codersdk.ChatMessagePart{text("done")}, providerSwitchStripStats{RemovedReasoning: 2}},
		{"other credential dropped", []database.ChatMessage{aRow(oaiCfg, stamp(at(oaiInst, reasoningCredentialDeployment, 0)), text("dep")), aRow(oaiCfg, stamp(at(oaiInst, reasoningCredentialUser, 0)), text("user"))}, at(oaiInst, reasoningCredentialUser, 0), 2, 0, []codersdk.ChatMessagePart{text("dep")}, providerSwitchStripStats{RemovedReasoning: 1}},
		{"earlier epoch dropped", []database.ChatMessage{aRow(oaiCfg, oaiReason, text("u")), aRow(oaiCfg, stamp(oaiInst), text("r")), aRow(oaiCfg, stamp(at(oaiInst, "", 1)), text("c"))}, at(oaiInst, "", 1), 3, 1, []codersdk.ChatMessagePart{text("r")}, providerSwitchStripStats{RemovedReasoning: 2}},
	} {
		got, stats := stripForeignProviderStateRows(tc.rows, tc.target, resolver)
		require.Len(t, got, tc.wantLen, tc.name)
		require.Equal(t, tc.wantParts, partsOf(got[tc.checkIdx]), tc.name)
		require.Equal(t, tc.wantStats, stats, tc.name)
	}

	// currentReasoningEpoch per provider/model/credential.
	marker := text("no reasoning")
	stampReasoningProvenance(&marker, at(oaiInst, reasoningCredentialDeployment, 3))
	epochRows := []database.ChatMessage{
		uRow("hi"),
		aRow(oaiCfg, stamp(at(oaiInst, reasoningCredentialDeployment, 2)), oaiReason),
		aRow(oaiCfg, marker),
		aRow(oaiOtherModelCfg, stamp(at(oaiOtherModel, reasoningCredentialDeployment, 4))),
		aRow(oaiCfg, stamp(at(oaiInst, reasoningCredentialUser, 5))),
		aRow(oaiCfg, stamp(at(otherOAIInst, reasoningCredentialDeployment, 6))),
	}
	require.Equal(t, 3, currentReasoningEpoch(epochRows, at(oaiInst, reasoningCredentialDeployment, 0)))
	require.Equal(t, 4, currentReasoningEpoch(epochRows, at(oaiOtherModel, reasoningCredentialDeployment, 0)))
	require.Equal(t, 5, currentReasoningEpoch(epochRows, at(oaiInst, reasoningCredentialUser, 0)))
	require.Equal(t, 6, currentReasoningEpoch(epochRows, at(otherOAIInst, reasoningCredentialDeployment, 0)))
	require.Zero(t, currentReasoningEpoch(epochRows, at(vllm, reasoningCredentialDeployment, 0)))

	// Pending user segment derived before sanitization vs after.
	segRows := []database.ChatMessage{uRow("answered"), aRow(openAICfg, peCall("ws")), uRow("pending")}
	origin := func(uuid.NullUUID) reasoningProvenance { return reasoningProvenance{ProviderIdentity: "openai"} }
	start := pendingUserSegmentStart(segRows)
	require.Equal(t, 2, start)
	head, stats := stripForeignProviderStateRows(segRows[:start], reasoningProvenance{ProviderIdentity: "anthropic"}, origin)
	require.Equal(t, 1, stats.DroppedMessages)
	require.Len(t, head, 1)
	sanitizedAll, _ := stripForeignProviderStateRows(segRows, reasoningProvenance{ProviderIdentity: "anthropic"}, origin)
	require.Equal(t, len(sanitizedAll), pendingUserSegmentStart(sanitizedAll))
}
