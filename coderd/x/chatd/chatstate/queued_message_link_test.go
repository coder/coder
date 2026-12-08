package chatstate_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestFastModeQueuedPromotion(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	machine := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	var sent chatstate.SendMessageResult
	_, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		message := userTextMessage("fast queued turn", f.User.ID, f.Model.ID)
		message.FastMode = sql.NullBool{Bool: true, Valid: true}
		var err error
		sent, err = tx.SendMessage(chatstate.SendMessageInput{Message: message, BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat})
		return err
	})
	require.NoError(t, err)
	require.NotNil(t, sent.QueuedMessage)
	require.Equal(t, sql.NullBool{Bool: true, Valid: true}, sent.QueuedMessage.FastMode)
	queuedChat, err := f.DB.GetChatByID(ctx, created.Chat.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullBool{Bool: false, Valid: true}, queuedChat.LastFastMode)

	var finish chatstate.FinishTurnResult
	chat, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		var err error
		finish, err = tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.NoError(t, err)
	require.Len(t, finish.PromotedMessages, 1)
	require.Equal(t, sql.NullBool{Bool: true, Valid: true}, finish.PromotedMessages[0].FastMode)
	require.Equal(t, sql.NullBool{Bool: true, Valid: true}, chat.LastFastMode)

	_, err = machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		message := userTextMessage("explicitly off", f.User.ID, f.Model.ID)
		message.FastMode = sql.NullBool{Bool: false, Valid: true}
		_, err := tx.SendMessage(chatstate.SendMessageInput{Message: message, BusyBehavior: chatstate.BusyBehaviorSteer, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat})
		return err
	})
	require.NoError(t, err)
	chat, err = machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.NoError(t, err)
	require.Equal(t, sql.NullBool{Bool: false, Valid: true}, chat.LastFastMode)
}

func TestFastModeHistorySnapshots(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		queued bool
		legacy bool
	}{
		{name: "direct sends and historical edit"},
		{name: "queued false then inherited false", queued: true},
		{name: "legacy unset edit does not inherit future true", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newTestFixture(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			created := createTestChat(t, f)
			machine := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)
			send := func(fast sql.NullBool) chatstate.SendMessageResult {
				t.Helper()
				var result chatstate.SendMessageResult
				_, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					message := userTextMessage("turn", f.User.ID, f.Model.ID)
					message.FastMode = fast
					var err error
					result, err = tx.SendMessage(chatstate.SendMessageInput{
						Message: message, BusyBehavior: chatstate.BusyBehaviorQueue,
						MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
					})
					return err
				})
				require.NoError(t, err)
				return result
			}
			finish := func() (database.Chat, chatstate.FinishTurnResult) {
				t.Helper()
				var result chatstate.FinishTurnResult
				chat, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					var err error
					result, err = tx.FinishTurn(chatstate.FinishTurnInput{})
					return err
				})
				require.NoError(t, err)
				return chat, result
			}

			fast := sql.NullBool{Bool: true, Valid: true}
			off := sql.NullBool{Valid: true}
			if tc.legacy {
				finish()
				send(fast)
				finish()
				legacy := chatstate.NewChatMachine(&legacyFastMessageStore{
					Store: f.DB, targetID: created.InitialMessages[0].ID,
				}, f.Pub, created.Chat.ID)
				var result chatstate.EditMessageResult
				chat, err := legacy.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					var err error
					result, err = tx.EditMessage(chatstate.EditMessageInput{
						MessageID: created.InitialMessages[0].ID,
						CreatedBy: f.User.ID,
						Content:   mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")}),
					})
					return err
				})
				require.NoError(t, err)
				require.Equal(t, off, result.ReplacementMessage.FastMode)
				require.Equal(t, off, chat.LastFastMode)
				return
			}
			if !tc.queued {
				finish() // Leave the initial turn before sending directly.
				first := send(fast)
				require.Equal(t, fast, first.InsertedMessages[0].FastMode)
				finish()
				inherited := send(sql.NullBool{})
				require.Equal(t, fast, inherited.InsertedMessages[0].FastMode)
				finish()
				last := send(off)
				require.Equal(t, off, last.InsertedMessages[0].FastMode)
				chat, err := f.DB.GetChatByID(ctx, created.Chat.ID)
				require.NoError(t, err)
				require.Equal(t, off, chat.LastFastMode)

				var replacement chatstate.EditMessageResult
				chat, err = machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					var err error
					replacement, err = tx.EditMessage(chatstate.EditMessageInput{
						MessageID: inherited.InsertedMessages[0].ID,
						CreatedBy: f.User.ID,
						Content:   mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")}),
					})
					return err
				})
				require.NoError(t, err)
				require.Equal(t, fast, replacement.ReplacementMessage.FastMode)
				require.Equal(t, fast, chat.LastFastMode)
				return
			}

			queuedTrue := send(fast)
			require.Equal(t, fast, queuedTrue.QueuedMessage.FastMode)
			chat, promoted := finish()
			require.Equal(t, fast, chat.LastFastMode)
			require.Equal(t, fast, promoted.PromotedMessages[0].FastMode)
			queuedFalse := send(off)
			queuedInherit := send(sql.NullBool{})
			require.Equal(t, off, queuedFalse.QueuedMessage.FastMode)
			require.False(t, queuedInherit.QueuedMessage.FastMode.Valid)
			chat, err := f.DB.GetChatByID(ctx, created.Chat.ID)
			require.NoError(t, err)
			require.Equal(t, fast, chat.LastFastMode)
			chat, promoted = finish()
			require.Equal(t, off, chat.LastFastMode)
			require.Equal(t, off, promoted.PromotedMessages[0].FastMode)
			chat, promoted = finish()
			require.Equal(t, off, chat.LastFastMode)
			require.Equal(t, off, promoted.PromotedMessages[0].FastMode)
		})
	}
}

type legacyFastMessageStore struct {
	database.Store
	targetID int64
}

func (s *legacyFastMessageStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&legacyFastMessageStore{Store: tx, targetID: s.targetID})
	}, opts)
}

func (s *legacyFastMessageStore) GetChatMessageByID(ctx context.Context, id int64) (database.ChatMessage, error) {
	message, err := s.Store.GetChatMessageByID(ctx, id)
	if err == nil && id == s.targetID {
		message.FastMode = sql.NullBool{}
	}
	return message, err
}

// TestQueuedMessageLinkIdenticalContent verifies that two queued
// messages with byte-identical content each promote into a distinct
// history message linked to its own queue row, in FIFO order.
func TestQueuedMessageLinkIdenticalContent(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	first := sendQueuedMessage(t, f, m, "twin")
	require.NotNil(t, first.QueuedMessage)
	second := sendQueuedMessage(t, f, m, "twin")
	require.NotNil(t, second.QueuedMessage)
	require.Equal(t, first.QueuedMessage.Content, second.QueuedMessage.Content)
	require.Less(t, first.QueuedMessage.ID, second.QueuedMessage.ID)
	require.Equal(t, chatstate.StateR1, f.classify(ctx, t, created.Chat.ID))

	promoted := make([]database.ChatMessage, 0, 2)
	for range 2 {
		var finish chatstate.FinishTurnResult
		_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var err error
			finish, err = tx.FinishTurn(chatstate.FinishTurnInput{})
			return err
		})
		require.NoError(t, err)
		require.Len(t, finish.PromotedMessages, 1)
		promoted = append(promoted, requireChatMessageByID(ctx, t, f, finish.PromotedMessages[0].ID))
	}
	require.Equal(t, chatstate.StateR0, f.classify(ctx, t, created.Chat.ID))

	require.NotEqual(t, promoted[0].ID, promoted[1].ID)
	assertChatMessageText(t, promoted[0], "twin")
	assertChatMessageText(t, promoted[1], "twin")
	requireQueuedMessageLink(t, promoted[0], first.QueuedMessage.ID)
	requireQueuedMessageLink(t, promoted[1], second.QueuedMessage.ID)
}

// TestQueuedMessageLinkEditReplacementUnlinked verifies that editing a
// promoted message produces a replacement that is not linked to the
// queue, because the replacement was not promoted from a queue row.
func TestQueuedMessageLinkEditReplacementUnlinked(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	queued := sendQueuedMessage(t, f, m, "promote then edit")
	require.NotNil(t, queued.QueuedMessage)
	var finish chatstate.FinishTurnResult
	_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		var err error
		finish, err = tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.NoError(t, err)
	require.Len(t, finish.PromotedMessages, 1)
	requireQueuedMessageLink(t, finish.PromotedMessages[0], queued.QueuedMessage.ID)
	require.Equal(t, chatstate.StateR0, f.classify(ctx, t, created.Chat.ID))

	var edit chatstate.EditMessageResult
	_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		var err error
		edit, err = tx.EditMessage(chatstate.EditMessageInput{
			MessageID: finish.PromotedMessages[0].ID,
			CreatedBy: f.User.ID,
			Content: mustMarshalParts(t, []codersdk.ChatMessagePart{
				codersdk.ChatMessageText("edited"),
			}),
		})
		return err
	})
	require.NoError(t, err)
	replacement := requireChatMessageByID(ctx, t, f, edit.ReplacementMessage.ID)
	require.NotEqual(t, finish.PromotedMessages[0].ID, replacement.ID)
	require.False(t, replacement.QueuedMessageID.Valid,
		"edit replacements are not promoted from the queue")
}

// TestQueuedMessagePromotionRequiresSingleDelete verifies that a
// promotion whose queue-row delete does not remove exactly one row
// fails and rolls back the whole transition.
func TestQueuedMessagePromotionRequiresSingleDelete(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	queued := sendQueuedMessage(t, f, m, "delete count guard")
	require.NotNil(t, queued.QueuedMessage)
	require.Equal(t, chatstate.StateR1, f.classify(ctx, t, created.Chat.ID))
	historyBefore := historyMessageIDs(ctx, t, f, created.Chat.ID)

	guarded := chatstate.NewChatMachine(&queueDeleteCountStore{Store: f.DB}, f.Pub, created.Chat.ID)
	_, err := guarded.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.ErrorContains(t, err, "deleted 0 rows")
	require.NotErrorIs(t, err, chatstate.ErrQueuedMessageNotFound)

	require.Equal(t, chatstate.StateR1, f.classify(ctx, t, created.Chat.ID))
	requireQueuedMessageByID(ctx, t, f, created.Chat.ID, queued.QueuedMessage.ID)
	require.Equal(t, historyBefore, historyMessageIDs(ctx, t, f, created.Chat.ID),
		"failed promotion inserts no message")
}

// queueDeleteCountStore reports that queue-row deletes affected no rows,
// simulating a broken delete invariant inside the real transaction.
type queueDeleteCountStore struct {
	database.Store
}

func (s *queueDeleteCountStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(store database.Store) error {
		return fn(&queueDeleteCountStore{Store: store})
	}, opts)
}

func (*queueDeleteCountStore) DeleteChatQueuedMessageReturningCount(
	context.Context,
	database.DeleteChatQueuedMessageReturningCountParams,
) (int64, error) {
	return 0, nil
}
