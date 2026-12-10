package chatsanitize_test

import (
	"context"
	"testing"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/x/chatd/chatsanitize"
	"github.com/coder/coder/v2/testutil"
)

type testSourcePart struct{ id string }

func (testSourcePart) GetType() fantasy.ContentType     { return fantasy.ContentTypeSource }
func (testSourcePart) Options() fantasy.ProviderOptions { return nil }

type testToolOutput struct {
	Value string `json:"value"`
}

func (testToolOutput) GetType() fantasy.ToolResultContentType { return "test" }

func wsMetaOpts() fantasy.ProviderOptions {
	return fantasy.ProviderOptions{
		fantasyanthropic.Name: &fantasyanthropic.WebSearchResultMetadata{
			Results: []fantasyanthropic.WebSearchResultItem{{URL: "https://example.com", Title: "Example", EncryptedContent: "encrypted"}},
		},
	}
}

func pCall(id string) fantasy.ToolCallPart {
	return fantasy.ToolCallPart{ToolCallID: id, ToolName: "web_search", Input: `{"query":"coder"}`, ProviderExecuted: true}
}

func pRes(id string) fantasy.ToolResultPart {
	return fantasy.ToolResultPart{ToolCallID: id, Output: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}, ProviderExecuted: true, ProviderOptions: wsMetaOpts()}
}

func txt(s string) fantasy.TextPart { return fantasy.TextPart{Text: s} }

func msg(role fantasy.MessageRole, parts ...fantasy.MessagePart) fantasy.Message {
	return fantasy.Message{Role: role, Content: parts}
}

func signedReasoning(sig string) fantasy.ReasoningPart {
	return fantasy.ReasoningPart{Text: "signed thinking", ProviderOptions: fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ReasoningOptionMetadata{Signature: sig}}}
}

func redactedReasoning(data string) fantasy.ReasoningPart {
	return fantasy.ReasoningPart{Text: "redacted thinking", ProviderOptions: fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ReasoningOptionMetadata{RedactedData: data}}}
}

func TestSignedReasoningProtection(t *testing.T) {
	t.Parallel()

	for _, variant := range []struct {
		name string
		part fantasy.ReasoningPart
	}{
		{"signed", signedReasoning("sig")},
		{"redacted", redactedReasoning("redacted")},
	} {
		t.Run("SanitizePreservesLatestReasoningAssistant/"+variant.name, func(t *testing.T) {
			t.Parallel()
			prior := msg(fantasy.MessageRoleAssistant, pCall("srvtoolu_prior_orphan"), txt("prior"))
			latest := msg(fantasy.MessageRoleAssistant, variant.part, pCall("srvtoolu_latest_orphan"), txt("answer"))
			got, stats := chatsanitize.SanitizeAnthropicProviderToolHistory(fantasyanthropic.Name, []fantasy.Message{prior, latest})
			require.Equal(t, chatsanitize.AnthropicProviderToolSanitizationStats{RemovedToolCalls: 1}, stats)
			require.Equal(t, []fantasy.Message{msg(fantasy.MessageRoleAssistant, txt("prior")), latest}, got)
		})

		t.Run("GuardRepairsOlderSignedWhenLatestUnsigned/"+variant.name, func(t *testing.T) {
			t.Parallel()
			in := []fantasy.Message{
				msg(fantasy.MessageRoleAssistant, variant.part, pCall("srvtoolu_older_orphan"), txt("older")),
				msg(fantasy.MessageRoleUser, txt("continue")),
				msg(fantasy.MessageRoleAssistant, txt("latest unsigned")),
				msg(fantasy.MessageRoleUser, txt("next")),
			}
			got, err := chatsanitize.ApplyAnthropicProviderToolGuard(context.Background(), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), fantasyanthropic.Name, "claude-test", in)
			require.NoError(t, err)
			require.Equal(t, []fantasy.Message{
				msg(fantasy.MessageRoleAssistant, variant.part, txt("older")),
				in[1], in[2], in[3],
			}, got)
		})

		t.Run("GuardDropsOrphanCallsInLatestReasoningAssistant/"+variant.name, func(t *testing.T) {
			t.Parallel()
			in := []fantasy.Message{
				msg(fantasy.MessageRoleAssistant, pCall("srvtoolu_prior_orphan"), txt("prior")),
				msg(fantasy.MessageRoleAssistant, variant.part, pCall("srvtoolu_latest_orphan"), txt("answer")),
			}
			got, err := chatsanitize.ApplyAnthropicProviderToolGuard(context.Background(), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), fantasyanthropic.Name, "claude-test", in)
			require.NoError(t, err)
			require.Equal(t, []fantasy.Message{
				msg(fantasy.MessageRoleAssistant, txt("prior")),
				msg(fantasy.MessageRoleAssistant, variant.part, txt("answer")),
			}, got)
			require.Empty(t, chatsanitize.ValidateAnthropicProviderToolHistory(got))
		})
	}

	t.Run("SanitizeContentPreservesSignedStep", func(t *testing.T) {
		t.Parallel()
		content := []fantasy.Content{
			fantasy.ReasoningContent{Text: "signed thinking", ProviderMetadata: fantasy.ProviderMetadata{fantasyanthropic.Name: &fantasyanthropic.ReasoningOptionMetadata{Signature: "sig-step"}}},
			fantasy.ToolCallContent{ToolCallID: "srvtoolu_orphan", ToolName: "web_search", Input: `{"query":"coder"}`, ProviderExecuted: true},
		}
		got, stats := chatsanitize.SanitizeAnthropicProviderToolContent(fantasyanthropic.Name, content)
		require.Equal(t, chatsanitize.AnthropicProviderToolSanitizationStats{}, stats)
		require.Equal(t, content, got)
	})
}

func TestAnthropicProviderToolPreRequestGuard(t *testing.T) {
	t.Parallel()

	logField := func(t *testing.T, e slog.SinkEntry, name string) any {
		t.Helper()
		for _, f := range e.Fields {
			if f.Name == name {
				return f.Value
			}
		}
		t.Fatalf("missing log field %q", name)
		return nil
	}

	t.Run("OrphanResultTextified", func(t *testing.T) {
		t.Parallel()
		got, err := chatsanitize.ApplyAnthropicProviderToolGuard(context.Background(), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), fantasyanthropic.Name, "claude-test", []fantasy.Message{
			msg(fantasy.MessageRoleAssistant, txt("keep"), fantasy.ToolResultPart{ToolCallID: "ws-orphan", Output: fantasy.ToolResultOutputContentText{Text: "search result"}, ProviderExecuted: true}),
		})
		require.NoError(t, err)
		require.Empty(t, chatsanitize.ValidateAnthropicProviderToolHistory(got))
		require.Equal(t, []fantasy.Message{msg(fantasy.MessageRoleAssistant, txt("keep"), txt("search result"))}, got)
	})

	t.Run("ValidHistoryUnchanged", func(t *testing.T) {
		t.Parallel()
		in := []fantasy.Message{msg(fantasy.MessageRoleAssistant, txt("keep"), pCall("ws-1"), pRes("ws-1"), pCall("ws-2"), pRes("ws-2"))}
		got, err := chatsanitize.ApplyAnthropicProviderToolGuard(context.Background(), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), fantasyanthropic.Name, "claude-test", in)
		require.NoError(t, err)
		require.Equal(t, in, got)
	})

	t.Run("NonAnthropicUnchanged", func(t *testing.T) {
		t.Parallel()
		in := []fantasy.Message{msg(fantasy.MessageRoleAssistant, pCall("ws-other"), pRes("ws-other"))}
		got, err := chatsanitize.ApplyAnthropicProviderToolGuard(context.Background(), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), "fake", "fake-model", in)
		require.NoError(t, err)
		require.Equal(t, in, got)
	})

	t.Run("LogsRemovals", func(t *testing.T) {
		t.Parallel()
		sink := testutil.NewFakeSink(t)
		got, err := chatsanitize.ApplyAnthropicProviderToolGuard(context.Background(), sink.Logger(), fantasyanthropic.Name, "claude-test", []fantasy.Message{
			msg(fantasy.MessageRoleAssistant, pRes("ws-log"), pCall("ws-log")),
		})
		require.NoError(t, err)
		require.Equal(t, []fantasy.Message{msg(fantasy.MessageRoleAssistant, txt(`{"ok":true}`))}, got)
		entries := sink.Entries(func(e slog.SinkEntry) bool {
			return e.Level == slog.LevelWarn && e.Message == "removed provider-executed tool history"
		})
		require.Len(t, entries, 1)
		require.Equal(t, "pre_request_guard", logField(t, entries[0], "phase"))
		require.Equal(t, 1, logField(t, entries[0], "removed_tool_calls"))
		require.Equal(t, 1, logField(t, entries[0], "removed_tool_results"))
	})

	t.Run("InvalidPairInLatestSignedFailsClosed", func(t *testing.T) {
		t.Parallel()
		sink := testutil.NewFakeSink(t)
		got, err := chatsanitize.ApplyAnthropicProviderToolGuard(context.Background(), sink.Logger(), fantasyanthropic.Name, "claude-test", []fantasy.Message{
			msg(fantasy.MessageRoleAssistant, signedReasoning("sig-latest"), pCall("ws-signed"), fantasy.ToolResultPart{ToolCallID: "ws-signed", Output: fantasy.ToolResultOutputContentText{Text: "ok"}, ProviderExecuted: true}),
		})
		require.ErrorIs(t, err, chatsanitize.ErrAnthropicProviderToolPromptUnsafe)
		require.Nil(t, got)
		entries := sink.Entries()
		require.Len(t, entries, 1)
		require.Equal(t, slog.LevelError, entries[0].Level)
		require.Equal(t, "pre_request_guard_postcondition_failed", logField(t, entries[0], "phase"))
		require.Equal(t, 2, logField(t, entries[0], "validation_violations"))
		require.Equal(t, false, logField(t, entries[0], "truncated_violations"))
		require.Equal(t, []map[string]any{
			{"message_index": 0, "part_index": 1, "id": "ws-signed", "reason": "invalid_provider_executed_tool_result"},
			{"message_index": 0, "part_index": 2, "id": "ws-signed", "reason": "invalid_provider_executed_tool_result"},
		}, logField(t, entries[0], "validation_violation_details"))
	})
}

func TestSanitizeAnthropicProviderToolHistory(t *testing.T) {
	t.Parallel()

	textP := txt("Here is a summary.")
	resTxt := txt(`{"ok":true}`)
	srcP := testSourcePart{id: "source-1"}
	reasP := fantasy.ReasoningPart{Text: "Need to search first."}
	fileP := fantasy.FilePart{Data: []byte("notes"), MediaType: "text/plain"}
	localCall := fantasy.ToolCallPart{ToolCallID: "srvtoolu_local", ToolName: "read_file", Input: `{"path":"main.go"}`}
	localRes := fantasy.ToolResultPart{ToolCallID: "srvtoolu_local", Output: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}}
	disablePar, enablePar := true, false
	optsDisable := fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ProviderOptions{DisableParallelToolUse: &disablePar}}
	optsEnable := fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ProviderOptions{DisableParallelToolUse: &enablePar}}
	ptrCall, ptrRes := pCall("srvtoolu_ptr"), pRes("srvtoolu_ptr")
	asst := func(parts ...fantasy.MessagePart) fantasy.Message { return msg(fantasy.MessageRoleAssistant, parts...) }
	user := func(parts ...fantasy.MessagePart) fantasy.Message { return msg(fantasy.MessageRoleUser, parts...) }
	tool := func(parts ...fantasy.MessagePart) fantasy.Message { return msg(fantasy.MessageRoleTool, parts...) }

	tests := []struct {
		name                             string
		provider                         string
		in, want                         []fantasy.Message
		remCalls, remResults, droppedMsg int
	}{
		{"removes unpaired call", fantasyanthropic.Name, []fantasy.Message{asst(textP, pCall("a"))}, []fantasy.Message{asst(textP)}, 1, 0, 0},
		{"textifies result-only assistant", fantasyanthropic.Name, []fantasy.Message{asst(pRes("a"))}, []fantasy.Message{asst(resTxt)}, 0, 1, 0},
		{"textifies orphan result keeps text", fantasyanthropic.Name, []fantasy.Message{asst(textP, pRes("a"))}, []fantasy.Message{asst(textP, resTxt)}, 0, 1, 0},
		{"textifies result before call", fantasyanthropic.Name, []fantasy.Message{asst(textP, pRes("s"), pCall("s"))}, []fantasy.Message{asst(textP, resTxt)}, 1, 1, 0},
		{"keeps valid pair", fantasyanthropic.Name, []fantasy.Message{asst(pCall("s"), pRes("s"))}, []fantasy.Message{asst(pCall("s"), pRes("s"))}, 0, 0, 0},
		{"keeps valid pair textifies orphan", fantasyanthropic.Name, []fantasy.Message{asst(pCall("s"), pRes("s"), pRes("o"))}, []fantasy.Message{asst(pCall("s"), pRes("s"), resTxt)}, 0, 1, 0},
		{"removes bad json call and result", fantasyanthropic.Name, []fantasy.Message{asst(textP, fantasy.ToolCallPart{ToolCallID: "b", ToolName: "web_search", Input: `{"query":`, ProviderExecuted: true}, pRes("b"))}, []fantasy.Message{asst(textP, resTxt)}, 1, 1, 0},
		{"textifies missing metadata result", fantasyanthropic.Name, []fantasy.Message{asst(textP, pCall("m"), fantasy.ToolResultPart{ToolCallID: "m", Output: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}, ProviderExecuted: true})}, []fantasy.Message{asst(textP, resTxt)}, 1, 1, 0},
		{"removes empty call ID", fantasyanthropic.Name, []fantasy.Message{asst(textP, pCall(""), pRes(""))}, []fantasy.Message{asst(textP, resTxt)}, 1, 1, 0},
		{"removes empty tool name", fantasyanthropic.Name, []fantasy.Message{asst(textP, fantasy.ToolCallPart{ToolCallID: "e", Input: `{"query":"coder"}`, ProviderExecuted: true}, pRes("e"))}, []fantasy.Message{asst(textP, resTxt)}, 1, 1, 0},
		{"removes unsupported provider tool", fantasyanthropic.Name, []fantasy.Message{asst(textP, fantasy.ToolCallPart{ToolCallID: "c", ToolName: "code_execution", Input: `{"code":"1"}`, ProviderExecuted: true}, pRes("c"))}, []fantasy.Message{asst(textP, resTxt)}, 1, 1, 0},
		{"removes dup ID two calls one result", fantasyanthropic.Name, []fantasy.Message{asst(textP, pCall("d"), pCall("d"), pRes("d"))}, []fantasy.Message{asst(textP, resTxt)}, 2, 1, 0},
		{"removes dup ID one call two results", fantasyanthropic.Name, []fantasy.Message{asst(textP, pCall("d"), pRes("d"), pRes("d"))}, []fantasy.Message{asst(textP, resTxt, resTxt)}, 1, 2, 0},
		{"textifies repeated valid pairs", fantasyanthropic.Name, []fantasy.Message{asst(pCall("d"), pRes("d"), pCall("d"), pRes("d"))}, []fantasy.Message{asst(resTxt, resTxt)}, 2, 2, 0},
		{"provider call plus local result", fantasyanthropic.Name, []fantasy.Message{asst(pCall("x"), fantasy.ToolResultPart{ToolCallID: "x", Output: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}})}, []fantasy.Message{asst(fantasy.ToolResultPart{ToolCallID: "x", Output: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}})}, 1, 0, 0},
		{"local call plus provider result", fantasyanthropic.Name, []fantasy.Message{asst(fantasy.ToolCallPart{ToolCallID: "x", ToolName: "read_file", Input: `{"path":"main.go"}`}, pRes("x"))}, []fantasy.Message{asst(fantasy.ToolCallPart{ToolCallID: "x", ToolName: "read_file", Input: `{"path":"main.go"}`}, resTxt)}, 0, 1, 0},
		{"textifies provider blocks outside assistant", fantasyanthropic.Name, []fantasy.Message{user(txt("Please"), pCall("u1"), pRes("u2"), localRes), tool(pRes("t1"), txt("local"))}, []fantasy.Message{user(txt("Please"), resTxt, localRes), tool(resTxt, txt("local"))}, 1, 2, 0},
		{"textifies tool-only provider result msg", fantasyanthropic.Name, []fantasy.Message{tool(pRes("t1"))}, []fantasy.Message{tool(resTxt)}, 0, 1, 0},
		{"drops provider result without text", fantasyanthropic.Name, []fantasy.Message{user(textP, fantasy.ToolResultPart{ToolCallID: "e", ProviderExecuted: true})}, []fantasy.Message{user(textP)}, 0, 1, 0},
		{"handles pointer tool parts", fantasyanthropic.Name, []fantasy.Message{asst(&ptrCall, &ptrRes)}, []fantasy.Message{asst(&ptrCall, &ptrRes)}, 0, 0, 0},
		{"preserves surrounding parts", fantasyanthropic.Name, []fantasy.Message{asst(textP, srcP, reasP, pCall("s"), pRes("s"), fileP)}, []fantasy.Message{asst(textP, srcP, reasP, pCall("s"), pRes("s"), fileP)}, 0, 0, 0},
		{"textified orphan prevents coalescing", fantasyanthropic.Name, []fantasy.Message{asst(pCall("s"), pRes("s")), user(pRes("o")), asst(pCall("s"), pRes("s"))}, []fantasy.Message{asst(pCall("s"), pRes("s")), user(resTxt), asst(pCall("s"), pRes("s"))}, 0, 1, 0},
		{"keeps local srvtoolu IDs", fantasyanthropic.Name, []fantasy.Message{asst(localCall, localRes)}, []fantasy.Message{asst(localCall, localRes)}, 0, 0, 0},
		{"coalesces adjacent roles after drop", fantasyanthropic.Name, []fantasy.Message{user(txt("search")), asst(pCall("o")), {Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{txt("sum")}, ProviderOptions: optsDisable}}, []fantasy.Message{user(txt("search"), fantasy.TextPart{Text: "sum", ProviderOptions: optsDisable})}, 1, 0, 1},
		{"coalesces preserving both provider options", fantasyanthropic.Name, []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{txt("search")}, ProviderOptions: optsEnable}, asst(pCall("o")), {Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{txt("sum")}, ProviderOptions: optsDisable}}, []fantasy.Message{user(fantasy.TextPart{Text: "search", ProviderOptions: optsEnable}, fantasy.TextPart{Text: "sum", ProviderOptions: optsDisable})}, 1, 0, 1},
		{"leaves other providers unchanged", "fake", []fantasy.Message{asst(pRes("o"))}, []fantasy.Message{asst(pRes("o"))}, 0, 0, 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, stats := chatsanitize.SanitizeAnthropicProviderToolHistory(tc.provider, tc.in)
			require.Equal(t, chatsanitize.AnthropicProviderToolSanitizationStats{
				RemovedToolCalls: tc.remCalls, RemovedToolResults: tc.remResults, DroppedMessages: tc.droppedMsg,
			}, stats)
			require.Equal(t, tc.want, got)
			if tc.provider == fantasyanthropic.Name {
				require.Empty(t, chatsanitize.ValidateAnthropicProviderToolHistory(got))
			}
		})
	}
}

func TestPartsToRemoveAndValidate(t *testing.T) {
	t.Parallel()

	v := func(mi, pi int, id, reason string) chatsanitize.AnthropicProviderToolHistoryViolation {
		return chatsanitize.AnthropicProviderToolHistoryViolation{MessageIndex: mi, PartIndex: pi, ID: id, Reason: reason}
	}

	for _, tc := range []struct {
		name     string
		provider string
		parts    []fantasy.MessagePart
		rem      []int
		viols    []chatsanitize.AnthropicProviderToolHistoryViolation
	}{
		{"empty", fantasyanthropic.Name, nil, nil, nil},
		{"valid", fantasyanthropic.Name, []fantasy.MessagePart{pCall("s"), pRes("s")}, nil, nil},
		{"orphan call", fantasyanthropic.Name, []fantasy.MessagePart{txt("keep"), pCall("c")}, []int{1}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 1, "c", "provider_executed_call_without_result")}},
		{"orphan result", fantasyanthropic.Name, []fantasy.MessagePart{txt("keep"), pRes("r")}, []int{1}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 1, "r", "provider_executed_result_without_call")}},
		{"result before call", fantasyanthropic.Name, []fantasy.MessagePart{pRes("s"), pCall("s")}, []int{0, 1}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 0, "s", "provider_executed_result_before_call"), v(0, 1, "s", "provider_executed_result_before_call")}},
		{"duplicate IDs", fantasyanthropic.Name, []fantasy.MessagePart{pCall("d"), pRes("d"), pRes("d")}, []int{0, 1, 2}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 0, "d", "duplicate_provider_executed_id"), v(0, 1, "d", "duplicate_provider_executed_id"), v(0, 2, "d", "duplicate_provider_executed_id")}},
		{"non anthropic", "fake", []fantasy.MessagePart{pRes("r")}, nil, nil},
	} {
		t.Run("PartsToRemove/"+tc.name, func(t *testing.T) {
			t.Parallel()
			rem, viols := chatsanitize.AnthropicProviderToolPartsToRemove(tc.provider, tc.parts)
			require.NotNil(t, rem)
			gotRem := make([]int, 0, len(rem))
			for idx := range rem {
				gotRem = append(gotRem, idx)
			}
			require.ElementsMatch(t, tc.rem, gotRem)
			require.ElementsMatch(t, tc.viols, viols)
		})
	}

	for _, tc := range []struct {
		name  string
		msgs  []fantasy.Message
		viols []chatsanitize.AnthropicProviderToolHistoryViolation
	}{
		{"orphan result", []fantasy.Message{msg(fantasy.MessageRoleAssistant, txt("s"), pRes("o"))}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 1, "o", "provider_executed_result_without_call")}},
		{"result before call", []fantasy.Message{msg(fantasy.MessageRoleAssistant, pRes("s"), pCall("s"))}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 0, "s", "provider_executed_result_before_call"), v(0, 1, "s", "provider_executed_result_before_call")}},
		{"duplicate ID", []fantasy.Message{msg(fantasy.MessageRoleAssistant, pCall("d"), pRes("d"), pRes("d"))}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 0, "d", "duplicate_provider_executed_id"), v(0, 1, "d", "duplicate_provider_executed_id"), v(0, 2, "d", "duplicate_provider_executed_id")}},
		{"invalid call", []fantasy.Message{msg(fantasy.MessageRoleAssistant, fantasy.ToolCallPart{ToolCallID: "b", ToolName: "web_search", Input: `{"q":`, ProviderExecuted: true}, pRes("b"))}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 0, "b", "invalid_provider_executed_tool_call"), v(0, 1, "b", "invalid_provider_executed_tool_call")}},
		{"mismatched flags", []fantasy.Message{
			msg(fantasy.MessageRoleAssistant, pCall("pc"), fantasy.ToolResultPart{ToolCallID: "pc", Output: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}}),
			msg(fantasy.MessageRoleAssistant, fantasy.ToolCallPart{ToolCallID: "pr", ToolName: "read_file", Input: `{"path":"a"}`}, pRes("pr")),
		}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 0, "pc", "provider_executed_call_without_result"), v(1, 1, "pr", "provider_executed_result_without_call")}},
		{"outside assistant", []fantasy.Message{
			msg(fantasy.MessageRoleUser, txt("s"), pCall("u")),
			msg(fantasy.MessageRoleTool, pRes("t")),
		}, []chatsanitize.AnthropicProviderToolHistoryViolation{v(0, 1, "u", "provider_executed_block_outside_assistant"), v(1, 0, "t", "provider_executed_block_outside_assistant")}},
	} {
		t.Run("Validate/"+tc.name, func(t *testing.T) {
			t.Parallel()
			require.ElementsMatch(t, tc.viols, chatsanitize.ValidateAnthropicProviderToolHistory(tc.msgs))
		})
	}
}

func TestSerializationAndOutputHelpers(t *testing.T) {
	t.Parallel()

	require.True(t, chatsanitize.IsAllowedAnthropicProviderToolName("web_search"))
	require.False(t, chatsanitize.IsAllowedAnthropicProviderToolName("code_execution"))

	vc, vr := pCall("s"), pRes("s")
	var nilCall *fantasy.ToolCallPart
	var nilRes *fantasy.ToolResultPart
	modCall := func(fn func(*fantasy.ToolCallPart)) fantasy.ToolCallPart { c := pCall("s"); fn(&c); return c }
	modRes := func(fn func(*fantasy.ToolResultPart)) fantasy.ToolResultPart { r := pRes("s"); fn(&r); return r }

	for _, tc := range []struct {
		name string
		part fantasy.MessagePart
		want bool
	}{
		{"valid", vc, true},
		{"ptr", &vc, true},
		{"nil ptr", nilCall, false},
		{"unrelated", testSourcePart{id: "1"}, false},
		{"not PE", modCall(func(c *fantasy.ToolCallPart) { c.ProviderExecuted = false }), false},
		{"empty ID", modCall(func(c *fantasy.ToolCallPart) { c.ToolCallID = "" }), false},
		{"blank ID", modCall(func(c *fantasy.ToolCallPart) { c.ToolCallID = "   " }), false},
		{"empty name", modCall(func(c *fantasy.ToolCallPart) { c.ToolName = "" }), false},
		{"unsupported", modCall(func(c *fantasy.ToolCallPart) { c.ToolName = "code_execution" }), false},
		{"bad json", modCall(func(c *fantasy.ToolCallPart) { c.Input = `{"q":` }), false},
	} {
		require.Equal(t, tc.want, chatsanitize.IsSerializableAnthropicProviderToolCall(tc.part), tc.name)
	}

	for _, tc := range []struct {
		name    string
		part    fantasy.MessagePart
		matched fantasy.MessagePart
		want    bool
	}{
		{"valid", vr, vc, true},
		{"ptr", &vr, &vc, true},
		{"nil ptr", nilRes, vc, false},
		{"unrelated", testSourcePart{id: "1"}, vc, false},
		{"not PE", modRes(func(r *fantasy.ToolResultPart) { r.ProviderExecuted = false }), vc, false},
		{"empty ID", modRes(func(r *fantasy.ToolResultPart) { r.ToolCallID = "" }), vc, false},
		{"mismatch ID", modRes(func(r *fantasy.ToolResultPart) { r.ToolCallID = "other" }), vc, false},
		{"nil output", modRes(func(r *fantasy.ToolResultPart) { r.Output = nil }), vc, true},
		{"empty text", modRes(func(r *fantasy.ToolResultPart) { r.Output = fantasy.ToolResultOutputContentText{} }), vc, true},
		{"no meta", modRes(func(r *fantasy.ToolResultPart) { r.ProviderOptions = nil }), vc, false},
		{"nil meta", modRes(func(r *fantasy.ToolResultPart) {
			r.ProviderOptions = fantasy.ProviderOptions{fantasyanthropic.Name: nil}
		}), vc, false},
		{"wrong meta", modRes(func(r *fantasy.ToolResultPart) {
			r.ProviderOptions = fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ProviderOptions{}}
		}), vc, false},
		{"bad call", vr, modCall(func(c *fantasy.ToolCallPart) { c.Input = `{"q":` }), false},
		{"unrelated call", vr, testSourcePart{id: "1"}, false},
	} {
		require.Equal(t, tc.want, chatsanitize.IsSerializableAnthropicProviderToolResult(tc.part, tc.matched), tc.name)
	}

	tp := fantasy.ToolResultOutputContentText{Text: "ptr text"}
	ep := fantasy.ToolResultOutputContentError{Error: xerrors.New("ptr err")}
	mp := fantasy.ToolResultOutputContentMedia{Text: "ptr media"}
	var nilTP *fantasy.ToolResultOutputContentText
	var nilEP *fantasy.ToolResultOutputContentError
	var nilMP *fantasy.ToolResultOutputContentMedia
	for _, tc := range []struct {
		name string
		out  fantasy.ToolResultOutputContent
		want string
	}{
		{"text", fantasy.ToolResultOutputContentText{Text: "tv"}, "tv"},
		{"text ptr", &tp, "ptr text"},
		{"nil text ptr", nilTP, ""},
		{"err", fantasy.ToolResultOutputContentError{Error: xerrors.New("ev")}, "ev"},
		{"err ptr", &ep, "ptr err"},
		{"nil err ptr", nilEP, ""},
		{"err nil", fantasy.ToolResultOutputContentError{}, ""},
		{"media", fantasy.ToolResultOutputContentMedia{Text: "mv"}, "mv"},
		{"media ptr", &mp, "ptr media"},
		{"nil media ptr", nilMP, ""},
		{"media no text", fantasy.ToolResultOutputContentMedia{Data: "b64", MediaType: "image/png"}, ""},
		{"nil", nil, ""},
		{"json fallback", testToolOutput{Value: "custom"}, `{"value":"custom"}`},
	} {
		require.Equal(t, tc.want, chatsanitize.AnthropicToolResultOutputText(tc.out), tc.name)
	}
}
