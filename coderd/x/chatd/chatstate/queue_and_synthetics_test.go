package chatstate_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type queueDeleteCountStore struct{ database.Store }

func (s *queueDeleteCountStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(store database.Store) error { return fn(&queueDeleteCountStore{Store: store}) }, opts)
}

func (*queueDeleteCountStore) DeleteChatQueuedMessageReturningCount(context.Context, database.DeleteChatQueuedMessageReturningCountParams) (int64, error) {
	return 0, nil
}

func TestQueueOrderLinkingAndEditingFlows(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)

	clientQueueIDs := func(ctx context.Context, chatID uuid.UUID) []int64 {
		rows, err := f.DB.GetChatQueuedMessages(ctx, chatID)
		require.NoError(t, err)
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		return ids
	}

	t.Run("ClientOrderMatchesPromotionOrder", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		c := createTestChat(t, f)
		m := f.machine(c.Chat.ID)
		first := sendQueuedMessage(t, f, m, "first")
		second := sendQueuedMessage(t, f, m, "second")
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: second.QueuedMessage.ID})
			return err
		})
		require.Equal(t, []int64{first.QueuedMessage.ID, second.QueuedMessage.ID}, queuedIDsByPosition(ctx, t, f, c.Chat.ID))
		clientOrder := clientQueueIDs(ctx, c.Chat.ID)
		require.Equal(t, []int64{second.QueuedMessage.ID, first.QueuedMessage.ID}, clientOrder)
		var finish chatstate.FinishTurnResult
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var err error
			finish, err = tx.FinishTurn(chatstate.FinishTurnInput{})
			return err
		})
		require.Equal(t, clientOrder[0], finish.PromotedMessages[0].QueuedMessageID.Int64)

		// Concurrent senders where created_at disagrees with position.
		c2 := createTestChat(t, f)
		m2 := f.machine(c2.Chat.ID)
		var early, late chatstate.SendMessageResult
		require.NoError(t, f.DB.InTx(func(tx database.Store) error {
			if _, err := tx.GetDatabaseNow(ctx); err != nil {
				return err
			}
			late = sendQueuedMessage(t, f, m2, "committed first")
			_, err := chatstate.NewChatMachine(tx, f.Pub, c2.Chat.ID).Update(ctx, func(stx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				var err error
				early, err = stx.SendMessage(chatstate.SendMessageInput{
					Message: userTextMessage("began first", f.User.ID, f.Model.ID), BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
				})
				return err
			})
			return err
		}, nil))
		require.True(t, early.QueuedMessage.CreatedAt.Before(late.QueuedMessage.CreatedAt))
		require.Equal(t, []int64{late.QueuedMessage.ID, early.QueuedMessage.ID}, clientQueueIDs(ctx, c2.Chat.ID))
	})

	t.Run("IdenticalContentUnlinkedEditAndSingleDeleteGuard", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		c := createTestChat(t, f)
		m := f.machine(c.Chat.ID)
		first := sendQueuedMessage(t, f, m, "twin")
		second := sendQueuedMessage(t, f, m, "twin")
		var promoted []database.ChatMessage
		for range 2 {
			var finish chatstate.FinishTurnResult
			f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				var err error
				finish, err = tx.FinishTurn(chatstate.FinishTurnInput{})
				return err
			})
			promoted = append(promoted, requireChatMessageByID(ctx, t, f, finish.PromotedMessages[0].ID))
		}
		requireQueuedMessageLink(t, promoted[0], first.QueuedMessage.ID)
		requireQueuedMessageLink(t, promoted[1], second.QueuedMessage.ID)

		// Editing a promoted message produces an unlinked replacement.
		var edit chatstate.EditMessageResult
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var err error
			edit, err = tx.EditMessage(chatstate.EditMessageInput{
				MessageID: promoted[0].ID, CreatedBy: f.User.ID, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")}),
			})
			return err
		})
		require.False(t, requireChatMessageByID(ctx, t, f, edit.ReplacementMessage.ID).QueuedMessageID.Valid)

		// Delete-count != 1 fails and rolls back promotion.
		queued := sendQueuedMessage(t, f, m, "guard")
		beforeHist := historyMessageIDs(ctx, t, f, c.Chat.ID)
		_, err := chatstate.NewChatMachine(&queueDeleteCountStore{Store: f.DB}, f.Pub, c.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
			return err
		})
		require.ErrorContains(t, err, "deleted 0 rows")
		require.NotErrorIs(t, err, chatstate.ErrQueuedMessageNotFound)
		requireQueuedMessageByID(ctx, t, f, c.Chat.ID, queued.QueuedMessage.ID)
		require.Equal(t, beforeHist, historyMessageIDs(ctx, t, f, c.Chat.ID))
	})

	t.Run("EditingFlowsCapacityAndLeavingPaused", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		// Five rows, row 3 under edit: rows 1-2 promote, boundary 3 pauses, ending edit resumes row 3.
		c := createTestChat(t, f)
		m := f.machine(c.Chat.ID)
		var ids []int64
		for range 5 {
			ids = append(ids, sendQueuedMessage(t, f, m, "row").QueuedMessage.ID)
		}
		beginQueuedMessageEdit(ctx, t, f, c.Chat.ID, ids[2])
		require.Equal(t, chatstate.StateR1, f.classify(ctx, t, c.Chat.ID))
		finish := func() chatstate.FinishTurnResult {
			var r chatstate.FinishTurnResult
			f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				var err error
				r, err = tx.FinishTurn(chatstate.FinishTurnInput{})
				return err
			})
			return r
		}
		require.Len(t, finish().PromotedMessages, 1)
		require.Len(t, finish().PromotedMessages, 1)
		require.Empty(t, finish().PromotedMessages)
		require.Equal(t, chatstate.StateP, f.classify(ctx, t, c.Chat.ID))
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.EditQueuedMessage(chatstate.EditQueuedMessageInput{QueuedMessageID: ids[2], Editing: new(false)})
			return err
		})
		require.Equal(t, chatstate.StateR1, f.classify(ctx, t, c.Chat.ID))
		require.Equal(t, ids[3:], queuedIDsByPosition(ctx, t, f, c.Chat.ID))

		// Send capacity in paused states.
		for _, tc := range []struct {
			state     chatstate.ExecutionState
			seed      func() seededChat
			steerFits bool
		}{
			{chatstate.StateE1P, func() seededChat { return seedBlockedHead(t, f, chatstate.StateE1, 1) }, true},
			{chatstate.StateE1P, func() seededChat { return seedSteerHeadUnderEdit(t, f, chatstate.StateE1P) }, false},
			{chatstate.StateA1P, func() seededChat { return seedBlockedHead(t, f, chatstate.StateA1, 1) }, false},
			{chatstate.StateP, func() seededChat { return seedPaused(t, f, 1) }, true},
			{chatstate.StateP, func() seededChat { return pauseSeeded(t, f, seedSteerHeadUnderEdit(t, f, chatstate.StateR1P)) }, false},
			{chatstate.StateR1P, func() seededChat { return seedBlockedHead(t, f, chatstate.StateR1, 1) }, false},
			{chatstate.StateI1P, func() seededChat { return seedBlockedHead(t, f, chatstate.StateI1, 1) }, false},
		} {
			s := tc.seed()
			chat := f.readChat(ctx, t, s.chatID)
			q, err := chatstate.LoadQueueState(ctx, f.DB, s.chatID)
			require.NoError(t, err)
			require.Equal(t, tc.state, chatstate.ClassifyExecutionState(chat, q, true))
			full := int64(len(s.queuedMessageIDs))
			var qFull *chatstate.MessageQueueFullError
			require.ErrorAs(t, chatstate.CheckSendMessageQueueCapacity(chat, q, chatstate.BusyBehaviorQueue, full, int(full)), &qFull)
			capErr := chatstate.CheckSendMessageQueueCapacity(chat, q, chatstate.BusyBehaviorSteer, full, int(full))
			_, sendErr := f.machine(s.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.SendMessage(chatstate.SendMessageInput{Message: userTextMessage("s", f.User.ID, f.Model.ID), BusyBehavior: chatstate.BusyBehaviorSteer, MaxQueueSize: int(full)})
				return err
			})
			if tc.steerFits {
				require.NoError(t, capErr)
				require.NoError(t, sendErr)
			} else {
				require.ErrorAs(t, capErr, &qFull)
				require.ErrorAs(t, sendErr, &qFull)
			}
		}

		// Staying in P returns nil chat and leaves UpdatedAt unchanged; leaving P returns updated chat.
		for _, tc := range []struct {
			extra int
			apply func(*chatstate.Tx, seededChat) (*database.Chat, error)
			want  chatstate.ExecutionState
		}{
			{1, func(tx *chatstate.Tx, s seededChat) (*database.Chat, error) {
				r, e := tx.DeleteQueuedMessage(chatstate.DeleteQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[1]})
				return r.Chat, e
			}, chatstate.StateP},
			{1, func(tx *chatstate.Tx, s seededChat) (*database.Chat, error) {
				r, e := tx.EditQueuedMessage(chatstate.EditQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[1], Editing: new(false)})
				return r.Chat, e
			}, chatstate.StateP},
			{0, func(tx *chatstate.Tx, s seededChat) (*database.Chat, error) {
				r, e := tx.DeleteQueuedMessage(chatstate.DeleteQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[0]})
				return r.Chat, e
			}, chatstate.StateW},
			{1, func(tx *chatstate.Tx, s seededChat) (*database.Chat, error) {
				r, e := tx.DeleteQueuedMessage(chatstate.DeleteQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[0]})
				return r.Chat, e
			}, chatstate.StateR0},
			{0, func(tx *chatstate.Tx, s seededChat) (*database.Chat, error) {
				r, e := tx.EditQueuedMessage(chatstate.EditQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[0], Editing: new(false)})
				return r.Chat, e
			}, chatstate.StateR0},
		} {
			s := seedPaused(t, f, tc.extra)
			before := f.readChat(ctx, t, s.chatID)
			var ret *database.Chat
			f.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				var err error
				ret, err = tc.apply(tx, s)
				return err
			})
			require.Equal(t, tc.want, f.classify(ctx, t, s.chatID))
			if tc.want == chatstate.StateP {
				require.Nil(t, ret)
				require.True(t, before.UpdatedAt.Equal(f.readChat(ctx, t, s.chatID).UpdatedAt))
			} else {
				require.NotNil(t, ret)
			}
		}
	})
}

func TestSyntheticCancellations(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	commitCalls := func(chatID uuid.UUID, msgs ...chatstate.Message) []database.ChatMessage {
		var step chatstate.CommitStepResult
		f.mustUpdate(ctx, t, chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var err error
			step, err = tx.CommitStep(chatstate.CommitStepInput{Messages: msgs})
			return err
		})
		return step.InsertedMessages
	}

	// SendMessage from W: preserves part order, skips provider-executed & answered calls, tolerates unparsable tool msg.
	c1 := createTestChat(t, f)
	call := func(id string) codersdk.ChatMessagePart {
		return codersdk.ChatMessageToolCall(id, "non_dynamic_tool", json.RawMessage(`{}`))
	}
	res := func(id string) codersdk.ChatMessagePart {
		return codersdk.ChatMessageToolResult(id, "non_dynamic_tool", json.RawMessage(`"ok"`), false, false)
	}
	prov := call("provider-executed")
	prov.ProviderExecuted = true
	unparsable := chatstate.Message{Role: database.ChatMessageRoleTool, Content: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{}`), Valid: true}, Visibility: database.ChatMessageVisibilityBoth, ContentVersion: chatprompt.CurrentContentVersion}
	commitCalls(c1.Chat.ID,
		chatMessage(t, f.Model.ID, database.ChatMessageRoleAssistant, call("out-1"), prov, call("inlined"), res("inlined"), call("after"), call("out-2")),
		chatMessage(t, f.Model.ID, database.ChatMessageRoleTool, res("after")),
		unparsable,
	)
	f.mustUpdate(ctx, t, c1.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	sm := sendQueuedMessage(t, f, f.machine(c1.Chat.ID), "after-cancel")
	require.Len(t, sm.InsertedMessages, 3)
	assertToolResult(t, sm.InsertedMessages[0], "out-1", true, "")
	assertToolResult(t, sm.InsertedMessages[1], "out-2", true, "")
	require.Equal(t, database.ChatMessageRoleUser, sm.InsertedMessages[2].Role)

	// SendMessage from E0 & E1 (queue + steer).
	for _, tc := range []struct {
		withQueue bool
		behavior  chatstate.BusyBehavior
	}{
		{false, chatstate.BusyBehaviorQueue},
		{true, chatstate.BusyBehaviorQueue},
		{true, chatstate.BusyBehaviorSteer},
	} {
		c := createTestChat(t, f)
		callID := "call_" + uuid.NewString()
		commitCalls(c.Chat.ID, assistantToolCallMessage(t, f.Model.ID, "non_dynamic_tool", callID))
		if tc.withQueue {
			sendQueuedMessage(t, f, f.machine(c.Chat.ID), "q")
		}
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.FinishError(finishErrorInput())
			return err
		})
		out := sendMessageWithBehavior(t, f, f.machine(c.Chat.ID), "recover", tc.behavior)
		require.Len(t, out.InsertedMessages, 2)
		assertToolResult(t, out.InsertedMessages[0], callID, true, "")
		require.Equal(t, database.ChatMessageRoleUser, out.InsertedMessages[1].Role)
	}

	// EditMessage synthesizes cancellations before replacement.
	c2 := createTestChat(t, f)
	callID := "call_" + uuid.NewString()
	ins := commitCalls(c2.Chat.ID, assistantToolCallMessage(t, f.Model.ID, "non_dynamic_tool", callID), userTextMessage("second", f.User.ID, f.Model.ID))
	var edit chatstate.EditMessageResult
	f.mustUpdate(ctx, t, c2.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		var err error
		edit, err = tx.EditMessage(chatstate.EditMessageInput{MessageID: ins[1].ID, CreatedBy: f.User.ID, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")})})
		return err
	})
	require.Len(t, edit.CancellationMessages, 1)
	assertToolResult(t, edit.CancellationMessages[0], callID, true, "")
	require.Less(t, edit.CancellationMessages[0].ID, edit.ReplacementMessage.ID)

	// SteerQueuedMessage from E1 and FinishTurn from R1 synthesize cancellation before promotion.
	c3 := createTestChat(t, f)
	callID3 := "call_" + uuid.NewString()
	commitCalls(c3.Chat.ID, assistantToolCallMessage(t, f.Model.ID, "non_dynamic_tool", callID3))
	q3 := sendQueuedMessage(t, f, f.machine(c3.Chat.ID), "steer-me")
	f.mustUpdate(ctx, t, c3.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishError(finishErrorInput())
		return err
	})
	var steer chatstate.SteerQueuedMessageResult
	f.mustUpdate(ctx, t, c3.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		var err error
		steer, err = tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: q3.QueuedMessage.ID})
		return err
	})
	require.Len(t, steer.InsertedMessages, 2)
	assertToolResult(t, steer.InsertedMessages[0], callID3, true, "")
	requireQueuedMessageLink(t, steer.InsertedMessages[1], q3.QueuedMessage.ID)

	c4 := createTestChat(t, f)
	callID4 := "call_" + uuid.NewString()
	commitCalls(c4.Chat.ID, assistantToolCallMessage(t, f.Model.ID, "non_dynamic_tool", callID4))
	q4 := sendQueuedMessage(t, f, f.machine(c4.Chat.ID), "promote-me")
	before4 := historyMessageIDs(ctx, t, f, c4.Chat.ID)
	var ft chatstate.FinishTurnResult
	f.mustUpdate(ctx, t, c4.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		var err error
		ft, err = tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	after4 := historyMessageIDs(ctx, t, f, c4.Chat.ID)
	require.Len(t, after4, len(before4)+2)
	assertToolResult(t, requireChatMessageByID(ctx, t, f, after4[len(before4)]), callID4, true, "")
	requireQueuedMessageLink(t, ft.PromotedMessages[0], q4.QueuedMessage.ID)

	// FinishInterruption rejects outstanding dynamic tool calls.
	c5 := createTestChatWithDynamicTools(t, f, "dyn_tool")
	commitCalls(c5.Chat.ID, assistantToolCallMessage(t, f.Model.ID, "dyn_tool", "call_"+uuid.NewString()))
	f.mustUpdate(ctx, t, c5.Chat.ID, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		if err := ownChat(ctx, tx, store, c5.Chat.ID); err != nil {
			return err
		}
		_, err := tx.Interrupt(chatstate.InterruptInput{Reason: "test"})
		return err
	})
	_, err := f.machine(c5.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishInterruption(chatstate.FinishInterruptionInput{})
		return err
	})
	require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
}
