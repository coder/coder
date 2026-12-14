package chatstate_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func seedAssistantTwoToolCalls(
	ctx context.Context,
	t *testing.T,
	f *testFixture,
	m *chatstate.ChatMachine,
	chatID uuid.UUID,
	call1ID, call1Name, call2ID, call2Name string,
) (int64, database.Chat) {
	t.Helper()
	parts := []codersdk.ChatMessagePart{
		codersdk.ChatMessageToolCall(call1ID, call1Name, json.RawMessage(`{}`)),
		codersdk.ChatMessageToolCall(call2ID, call2Name, json.RawMessage(`{}`)),
	}
	raw, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)

	var assistantID int64
	chat, err := m.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		if err := ownChat(ctx, tx, store, chatID); err != nil {
			return err
		}
		res, err := tx.CommitStep(chatstate.CommitStepInput{
			Messages: []chatstate.Message{{
				Role:           database.ChatMessageRoleAssistant,
				Content:        raw,
				Visibility:     database.ChatMessageVisibilityBoth,
				ContentVersion: chatprompt.CurrentContentVersion,
				ModelConfigID:  uuid.NullUUID{UUID: f.Model.ID, Valid: true},
			}},
		})
		if err != nil {
			return err
		}
		assistantID = res.InsertedMessages[0].ID
		return nil
	})
	require.NoError(t, err)
	return assistantID, chat
}

func findJournalRow(ctx context.Context, t *testing.T, store database.Store, chatID uuid.UUID, messageID int64, id uuid.UUID) database.ChatToolCall {
	t.Helper()
	rows, err := store.GetChatToolCallsByMessage(ctx, database.GetChatToolCallsByMessageParams{
		ChatID:    chatID,
		MessageID: messageID,
	})
	require.NoError(t, err)
	for _, r := range rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("chat_tool_calls row %s not found for message %d", id, messageID)
	return database.ChatToolCall{}
}

func seedJournalRowAt(
	ctx context.Context,
	t *testing.T,
	store database.Store,
	chat database.Chat,
	assistantMsgID int64,
	providerCallID string,
	toolName string,
	recoveryClass string,
	startedAt time.Time,
	resp *fantasy.ToolResponse,
) uuid.UUID {
	t.Helper()
	callID := chattool.ToolCallID(chat.ID, assistantMsgID, providerCallID)
	_, err := store.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
		ID:             callID,
		MessageID:      assistantMsgID,
		ToolName:       toolName,
		RecoveryClass:  recoveryClass,
		BudgetMs:       (15 * time.Minute).Milliseconds(),
		StartedAt:      startedAt,
		ChatID:         chat.ID,
		RunnerID:       chat.RunnerID.UUID,
		HistoryVersion: chat.HistoryVersion,
		AllowInsert:    true,
	})
	require.NoError(t, err)

	if resp != nil {
		encoded, err := chatprompt.MarshalToolCallRecord(chatprompt.ToolCallRecord{
			Version:  chatprompt.ToolCallRecordVersion,
			Response: *resp,
		})
		require.NoError(t, err)
		res, err := store.CompleteChatToolCall(ctx, database.CompleteChatToolCallParams{
			Result:      json.RawMessage(encoded),
			CompletedAt: sql.NullTime{Time: startedAt.Add(time.Second), Valid: true},
			ID:          callID,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
	}
	return callID
}

func seedJournalRow(
	ctx context.Context,
	t *testing.T,
	store database.Store,
	chat database.Chat,
	assistantMsgID int64,
	providerCallID string,
	toolName string,
	recoveryClass string,
	resp *fantasy.ToolResponse,
) uuid.UUID {
	t.Helper()
	return seedJournalRowAt(ctx, t, store, chat, assistantMsgID, providerCallID, toolName, recoveryClass, time.Now().UTC().Truncate(time.Microsecond), resp)
}

func TestChatStateJournalIntegration(t *testing.T) {
	t.Parallel()

	t.Run("UnownedInterruptClaimsCompletedAndDoesNotBillDispatched", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		created := createTestChat(t, f)
		m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

		assistantID, chat := seedAssistantTwoToolCalls(ctx, t, f, m, created.Chat.ID, "call-attach", "attach_file", "call-slow", "execute")

		fileID := uuid.New()
		attachResp := chattool.WithAttachments(
			fantasy.NewTextResponse(`{"attached":true}`),
			chattool.AttachmentMetadata{FileID: fileID, MediaType: "text/plain", Name: "notes.txt"},
		)
		now := time.Now().UTC().Truncate(time.Microsecond)
		completedID := seedJournalRowAt(ctx, t, f.DB, chat, assistantID, "call-attach", "attach_file", chatprompt.ToolCallRecoveryClassAtMostOnce, now.Add(-2*time.Second), &attachResp)
		dispatchedID := seedJournalRowAt(ctx, t, f.DB, chat, assistantID, "call-slow", "execute", "agent_deduped", now.Add(-10*time.Minute), nil)

		// Abandon ownership so Interrupt runs unowned close-out.
		_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.Abandon(chatstate.AbandonInput{Snapshot: snap})
			return err
		})
		require.NoError(t, err)

		var res chatstate.InterruptResult
		_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			var err error
			res, err = tx.Interrupt(chatstate.InterruptInput{Snapshot: snap, Reason: "stopped"})
			return err
		})
		require.NoError(t, err)
		require.True(t, res.FinishedInterruption)

		row1 := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, completedID)
		require.Equal(t, database.ChatToolCallStatusCommitted, row1.Status)
		require.False(t, row1.Result.Valid, "committed row clears result blob")

		row2 := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, dispatchedID)
		require.Equal(t, database.ChatToolCallStatusCanceled, row2.Status)

		// Promoted assistant file row + 2 tool rows + 1 model-only usage row (only completed call billed = 1000ms).
		require.Len(t, res.CancellationMessages, 4)
		require.Equal(t, database.ChatMessageRoleAssistant, res.CancellationMessages[0].Role)
		require.Equal(t, database.ChatMessageVisibilityModel, res.CancellationMessages[3].Visibility)
		require.True(t, res.CancellationMessages[3].RuntimeMs.Valid)
		require.Equal(t, int64(1000), res.CancellationMessages[3].RuntimeMs.Int64, "unowned interrupt must bill only completed receipt, not dispatched row")
	})

	t.Run("CommitStepCommitsToolCallRowsAtomically", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		created := createTestChat(t, f)
		m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

		assistantID, chat := seedAssistantTwoToolCalls(ctx, t, f, m, created.Chat.ID, "c1", "read_file", "c2", "read_file")
		okResp := fantasy.NewTextResponse("done")
		id1 := seedJournalRow(ctx, t, f.DB, chat, assistantID, "c1", "read_file", "replayable", &okResp)
		id2 := seedJournalRow(ctx, t, f.DB, chat, assistantID, "c2", "read_file", "replayable", &okResp)

		toolPart, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
			codersdk.ChatMessageToolResult("c1", "read_file", json.RawMessage(`"done"`), false, false),
		})
		require.NoError(t, err)
		_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.CommitStep(chatstate.CommitStepInput{
				Snapshot:          snap,
				ToolCallMessageID: assistantID,
				Messages: []chatstate.Message{{
					Role:           database.ChatMessageRoleTool,
					Content:        toolPart,
					Visibility:     database.ChatMessageVisibilityBoth,
					ContentVersion: chatprompt.CurrentContentVersion,
					ModelConfigID:  uuid.NullUUID{UUID: f.Model.ID, Valid: true},
				}},
			})
			return err
		})
		require.NoError(t, err)

		for _, id := range []uuid.UUID{id1, id2} {
			row := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, id)
			require.Equal(t, database.ChatToolCallStatusCommitted, row.Status)
			require.False(t, row.Result.Valid)
		}
	})

	t.Run("EditMessageAndClearContextCancelOpenRows", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		created := createTestChat(t, f)
		m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

		firstUserMsgID := created.InitialMessages[0].ID
		assistantID, chat := seedAssistantTwoToolCalls(ctx, t, f, m, created.Chat.ID, "c1", "save_memory", "c2", "read_file")
		okResp := fantasy.NewTextResponse("saved")
		id1 := seedJournalRow(ctx, t, f.DB, chat, assistantID, "c1", "save_memory", chatprompt.ToolCallRecoveryClassAtMostOnce, &okResp)
		id2 := seedJournalRow(ctx, t, f.DB, chat, assistantID, "c2", "read_file", "replayable", nil)

		_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.EditMessage(chatstate.EditMessageInput{
				Snapshot:  snap,
				MessageID: firstUserMsgID,
				CreatedBy: f.User.ID,
				Content:   userTextMessage("edited", f.User.ID, f.Model.ID).Content,
			})
			return err
		})
		require.NoError(t, err)

		for _, id := range []uuid.UUID{id1, id2} {
			row := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, id)
			require.Equal(t, database.ChatToolCallStatusCanceled, row.Status)
		}

		// Seed a new assistant turn, finish with error, and verify ClearContext cancels open rows.
		assistant2ID, chat2 := seedAssistantTwoToolCalls(ctx, t, f, m, created.Chat.ID, "c3", "read_file", "c4", "read_file")
		id3 := seedJournalRow(ctx, t, f.DB, chat2, assistant2ID, "c3", "read_file", "replayable", nil)
		_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.FinishError(chatstate.FinishErrorInput{
				Snapshot:  snap,
				LastError: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"message":"err"}`), Valid: true},
			})
			return err
		})
		require.NoError(t, err)

		_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.ClearContext(chatstate.ClearContextInput{
				Snapshot: snap,
				Messages: []chatstate.Message{userTextMessage("cleared", f.User.ID, f.Model.ID)},
			})
			return err
		})
		require.NoError(t, err)

		row3 := findJournalRow(ctx, t, f.DB, chat2.ID, assistant2ID, id3)
		require.Equal(t, database.ChatToolCallStatusCanceled, row3.Status)
	})

	t.Run("SendMessageAndQueuePromotionClaimCompletedReceipts", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		created := createTestChat(t, f)
		m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

		assistantID, chat := seedAssistantTwoToolCalls(ctx, t, f, m, created.Chat.ID, "c-done", "read_file", "c-pending", "save_memory")
		okResp := fantasy.NewTextResponse("cached-output")
		doneID := seedJournalRow(ctx, t, f.DB, chat, assistantID, "c-done", "read_file", "replayable", &okResp)
		pendingID := seedJournalRow(ctx, t, f.DB, chat, assistantID, "c-pending", "save_memory", chatprompt.ToolCallRecoveryClassAtMostOnce, nil)

		// FinishError puts chat in idle while leaving unresolved tool calls on the last assistant message.
		_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.FinishError(chatstate.FinishErrorInput{
				Snapshot:  snap,
				LastError: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"message":"crash"}`), Valid: true},
			})
			return err
		})
		require.NoError(t, err)

		_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.SendMessage(chatstate.SendMessageInput{
				Snapshot:     snap,
				Message:      userTextMessage("next turn", f.User.ID, f.Model.ID),
				BusyBehavior: chatstate.BusyBehaviorQueue,
			})
			return err
		})
		require.NoError(t, err)

		doneRow := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, doneID)
		require.Equal(t, database.ChatToolCallStatusCommitted, doneRow.Status)

		pendingRow := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, pendingID)
		require.Equal(t, database.ChatToolCallStatusCanceled, pendingRow.Status)

		msgs, err := f.DB.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID, AfterID: assistantID})
		require.NoError(t, err)
		var sawCached, sawAtMostOnceWarning bool
		for _, msg := range msgs {
			if msg.Role != database.ChatMessageRoleTool {
				continue
			}
			parts, err := chatprompt.ParseContent(msg)
			require.NoError(t, err)
			for _, p := range parts {
				if p.ToolCallID == "c-done" && !p.IsError && strings.Contains(string(p.Result), "cached-output") {
					sawCached = true
				}
				if p.ToolCallID == "c-pending" && p.IsError {
					var errObj struct {
						Error string `json:"error"`
					}
					require.NoError(t, json.Unmarshal(p.Result, &errObj))
					if errObj.Error == chatprompt.InterruptedAtMostOnceToolMessage {
						sawAtMostOnceWarning = true
					}
				}
			}
		}
		require.True(t, sawCached, "SendMessage must project claimed completed receipt")
		require.True(t, sawAtMostOnceWarning, "SendMessage must emit indeterminate warning for dispatched at_most_once call")
	})

	t.Run("QueuePromotionClaimsCompletedReceipts", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		created := createTestChat(t, f)
		m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

		assistantID, chat := seedAssistantTwoToolCalls(ctx, t, f, m, created.Chat.ID, "q-done", "read_file", "q-open", "execute")
		okResp := fantasy.NewTextResponse("queued-cached")
		doneID := seedJournalRow(ctx, t, f.DB, chat, assistantID, "q-done", "read_file", "replayable", &okResp)
		openID := seedJournalRow(ctx, t, f.DB, chat, assistantID, "q-open", "execute", "agent_deduped", nil)

		var queuedID int64
		_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			res, err := tx.SendMessage(chatstate.SendMessageInput{
				Snapshot:     snap,
				Message:      userTextMessage("follow-up", f.User.ID, f.Model.ID),
				BusyBehavior: chatstate.BusyBehaviorQueue,
				MaxQueueSize: 10,
			})
			if err != nil {
				return err
			}
			queuedID = res.QueuedMessage.ID
			_, err = tx.FinishError(chatstate.FinishErrorInput{
				LastError: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"message":"boom"}`), Valid: true},
			})
			return err
		})
		require.NoError(t, err)

		_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snap *chatstate.ChatSnapshot) error {
			_, err := tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{
				Snapshot:        snap,
				QueuedMessageID: queuedID,
			})
			return err
		})
		require.NoError(t, err)

		doneRow := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, doneID)
		require.Equal(t, database.ChatToolCallStatusCommitted, doneRow.Status)

		openRow := findJournalRow(ctx, t, f.DB, chat.ID, assistantID, openID)
		require.Equal(t, database.ChatToolCallStatusCanceled, openRow.Status)
	})
}
