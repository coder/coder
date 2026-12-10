package chatstate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestCreateChat(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	// N -> R0.
	r0 := createTestChat(t, f)
	require.Equal(t, chatstate.StateR0, f.classify(ctx, t, r0.Chat.ID))
	require.True(t, f.Pub.hasOwnership())
	f.Pub.expectChatUpdate(t, r0.Chat.ID, 1)

	// N -> W publishes no ownership hint.
	pubW := newRecordingPubsub()
	sysMsg := userTextMessage("sys", f.User.ID, f.Model.ID)
	sysMsg.Role = database.ChatMessageRoleSystem
	wRes, err := chatstate.CreateChat(ctx, f.DB, pubW, chatstate.CreateChatInput{
		OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Title: "w",
		ClientType: database.ChatClientTypeApi, InitialStatus: database.ChatStatusWaiting, InitialMessages: []chatstate.Message{sysMsg},
	})
	require.NoError(t, err)
	require.Equal(t, chatstate.StateW, f.classify(ctx, t, wRes.Chat.ID))
	require.False(t, pubW.hasOwnership())
	pubW.expectChatUpdate(t, wRes.Chat.ID, 1)

	// Allows non-user & multi-user initial messages; rejects empty messages and invalid initial statuses.
	asst := userTextMessage("asst", f.User.ID, f.Model.ID)
	asst.Role = database.ChatMessageRoleAssistant
	for _, msgs := range [][]chatstate.Message{{asst}, {userTextMessage("u1", f.User.ID, f.Model.ID), userTextMessage("u2", f.User.ID, f.Model.ID)}} {
		res, err := chatstate.CreateChat(ctx, f.DB, newRecordingPubsub(), chatstate.CreateChatInput{
			OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Title: "t",
			ClientType: database.ChatClientTypeApi, InitialStatus: database.ChatStatusRunning, InitialMessages: msgs,
		})
		require.NoError(t, err)
		require.Len(t, res.InitialMessages, len(msgs))
	}
	for _, tc := range []struct {
		status database.ChatStatus
		msgs   []chatstate.Message
	}{
		{database.ChatStatusRunning, nil},
		{database.ChatStatusError, []chatstate.Message{userTextMessage("h", f.User.ID, f.Model.ID)}},
		{database.ChatStatusInterrupting, []chatstate.Message{userTextMessage("h", f.User.ID, f.Model.ID)}},
	} {
		pub := newRecordingPubsub()
		_, err := chatstate.CreateChat(ctx, f.DB, pub, chatstate.CreateChatInput{
			OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Title: "t",
			ClientType: database.ChatClientTypeApi, InitialStatus: tc.status, InitialMessages: tc.msgs,
		})
		require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
		require.Empty(t, pub.channels)
	}
}

type modelConfigErrorStore struct {
	database.Store
	err error
}

func (s *modelConfigErrorStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(store database.Store) error { return fn(&modelConfigErrorStore{Store: store, err: s.err}) }, opts)
}

func (s *modelConfigErrorStore) GetEnabledChatModelConfigByID(context.Context, uuid.UUID) (database.ChatModelConfig, error) {
	return database.ChatModelConfig{}, s.err
}

func TestSteerQueuedMessageModelResolutionAndLanes(t *testing.T) {
	t.Parallel()

	setEnabled := func(ctx context.Context, f *testFixture, cfg database.ChatModelConfig, enabled bool) {
		_, err := f.DB.UpdateChatModelConfig(ctx, database.UpdateChatModelConfigParams{
			ID: cfg.ID, Model: cfg.Model, DisplayName: cfg.DisplayName, Enabled: enabled, IsDefault: cfg.IsDefault,
			ContextLimit: cfg.ContextLimit, CompressionThreshold: cfg.CompressionThreshold, Options: cfg.Options, AIProviderID: cfg.AIProviderID,
		})
		require.NoError(t, err)
	}
	steerWithModels := func(ctx context.Context, f *testFixture, chatModelID, queuedModelID uuid.UUID) uuid.UUID {
		c := createTestChat(t, f)
		_, err := f.DB.UpdateChatLastModelConfigByID(ctx, database.UpdateChatLastModelConfigByIDParams{ID: c.Chat.ID, LastModelConfigID: chatModelID})
		require.NoError(t, err)
		msg := userTextMessage("q", f.User.ID, queuedModelID)
		q, err := f.DB.InsertChatQueuedMessageWithCreator(ctx, database.InsertChatQueuedMessageWithCreatorParams{
			ChatID: c.Chat.ID, Content: msg.Content.RawMessage, ModelConfigID: msg.ModelConfigID, CreatedBy: f.User.ID, BusyBehavior: database.ChatBusyBehaviorQueue,
		})
		require.NoError(t, err)
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.FinishError(finishErrorInput())
			return err
		})
		var res chatstate.SteerQueuedMessageResult
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var err error
			res, err = tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: q.ID})
			return err
		})
		return requireChatMessageByID(ctx, t, f, res.InsertedMessages[0].ID).ModelConfigID.UUID
	}

	t.Run("ModelResolution", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		f := newTestFixture(t)
		local := dbgen.ChatModelConfig(t, f.DB, database.ChatModelConfig{OrganizationID: f.Org.ID})
		foreignOrg := dbgen.Organization(t, f.DB, database.Organization{})
		foreign := dbgen.ChatModelConfig(t, f.DB, database.ChatModelConfig{OrganizationID: foreignOrg.ID, IsDefault: true})
		deleted := dbgen.ChatModelConfig(t, f.DB, database.ChatModelConfig{OrganizationID: f.Org.ID})
		_, err := f.DB.DeleteChatModelConfigByID(ctx, deleted.ID)
		require.NoError(t, err)
		disabled := dbgen.ChatModelConfig(t, f.DB, database.ChatModelConfig{OrganizationID: f.Org.ID})
		setEnabled(ctx, f, disabled, false)

		require.Equal(t, local.ID, steerWithModels(ctx, f, f.Model.ID, local.ID))
		require.Equal(t, f.Model.ID, steerWithModels(ctx, f, foreign.ID, foreign.ID))
		require.Equal(t, f.Model.ID, steerWithModels(ctx, f, deleted.ID, uuid.New()))
		require.Equal(t, f.Model.ID, steerWithModels(ctx, f, disabled.ID, disabled.ID))
		require.Equal(t, local.ID, steerWithModels(ctx, f, local.ID, disabled.ID))

		// DB error rejects promotion; missing local default rejects promotion.
		c := createTestChat(t, f)
		q := sendQueuedMessage(t, f, f.machine(c.Chat.ID), "q")
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.FinishError(finishErrorInput())
			return err
		})
		qErr := xerrors.New("model query failed")
		_, err = chatstate.NewChatMachine(&modelConfigErrorStore{Store: f.DB, err: qErr}, f.Pub, c.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: q.QueuedMessage.ID})
			return err
		})
		require.ErrorIs(t, err, qErr)

		setEnabled(ctx, f, f.Model, false)
		_, err = f.machine(c.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: q.QueuedMessage.ID})
			return err
		})
		require.ErrorIs(t, err, chatstate.ErrNoDefaultChatModelConfig)
	})

	t.Run("LaneOrder", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		f := newTestFixture(t)
		Q, S := chatstate.BusyBehaviorQueue, chatstate.BusyBehaviorSteer
		for _, tc := range []struct {
			name                     string
			from                     chatstate.ExecutionState
			behaviors                []chatstate.BusyBehavior
			steered, wantHist, wantQ []int
		}{
			{"queue_behind_steer", chatstate.StateR1, []chatstate.BusyBehavior{Q, Q, Q, S}, []int{0, 2}, []int{3, 0, 2}, []int{1}},
			{"steer_keeps_place", chatstate.StateR1, []chatstate.BusyBehavior{S, S}, []int{0}, []int{0, 1}, []int{}},
			{"owned_interrupting", chatstate.StateI1, []chatstate.BusyBehavior{Q, S, Q}, []int{2}, []int{1, 2}, []int{0}},
			{"errored_delivers_lane", chatstate.StateE1, []chatstate.BusyBehavior{Q, S}, []int{0}, []int{1, 0}, []int{}},
		} {
			s := seedQueue(t, f, tc.from, tc.behaviors...)
			before := activeHistoryIDs(ctx, t, f, s.chatID)
			for _, idx := range tc.steered {
				f.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					_, err := tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[idx]})
					return err
				})
			}
			if tc.from == chatstate.StateR1 || tc.from == chatstate.StateI1 {
				if tc.from == chatstate.StateR1 {
					f.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
						if err := ownChat(ctx, tx, store, s.chatID); err != nil {
							return err
						}
						_, err := tx.Interrupt(chatstate.InterruptInput{Reason: "test"})
						return err
					})
				}
				f.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					_, err := tx.FinishInterruption(chatstate.FinishInterruptionInput{})
					return err
				})
			}
			var gotHist []int64
			for _, id := range activeHistoryIDs(ctx, t, f, s.chatID)[len(before):] {
				gotHist = append(gotHist, requireChatMessageByID(ctx, t, f, id).QueuedMessageID.Int64)
			}
			mapIDs := func(idxs []int) []int64 {
				out := make([]int64, len(idxs))
				for i, idx := range idxs {
					out[i] = s.queuedMessageIDs[idx]
				}
				return out
			}
			require.Equal(t, mapIDs(tc.wantHist), gotHist, tc.name)
			require.Equal(t, mapIDs(tc.wantQ), queuedIDsByPosition(ctx, t, f, s.chatID), tc.name)
		}
	})
}

func TestTransitionInputValidationAndCaps(t *testing.T) {
	t.Parallel()
	fixture := newTestFixture(t)

	t.Run("SetArchivedWrongDirection", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		for _, tc := range []struct {
			from chatstate.ExecutionState
			arch bool
		}{
			{chatstate.StateW, false}, {chatstate.StateE0, false}, {chatstate.StateE1, false},
			{chatstate.StateXW, true}, {chatstate.StateXE0, true}, {chatstate.StateXE1, true},
		} {
			f := fixture.withFreshPub()
			s := seedState(t, f, tc.from)
			base := captureBaseline(ctx, t, f, s)
			_, err := f.machine(s.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.SetArchived(chatstate.SetArchivedInput{Archived: tc.arch})
				return err
			})
			require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
			assertNoMutationOrPublish(ctx, t, f, s.chatID, base)
		}
	})

	t.Run("SendMessageInvalidBusyBehaviorAndQueueCaps", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		for _, from := range allowedInputStates(chatstate.TransitionSendMessage) {
			for _, bb := range []chatstate.BusyBehavior{"", "invalid"} {
				f := fixture.withFreshPub()
				s := seedState(t, f, from)
				base := captureBaseline(ctx, t, f, s)
				_, err := f.machine(s.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					_, err := tx.SendMessage(chatstate.SendMessageInput{Message: userTextMessage("x", f.User.ID, f.Model.ID), BusyBehavior: bb, MaxQueueSize: 10})
					return err
				})
				require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
				assertNoMutationOrPublish(ctx, t, f, s.chatID, base)
			}
		}
		for _, maxQ := range []int{-1, 0, 1, 3} {
			f := fixture.withFreshPub()
			c := createTestChat(t, f)
			send := func() error {
				_, err := f.machine(c.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					_, err := tx.SendMessage(chatstate.SendMessageInput{Message: userTextMessage("x", f.User.ID, f.Model.ID), BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: maxQ})
					return err
				})
				return err
			}
			if maxQ < 1 {
				require.ErrorContains(t, send(), "max queue size must be positive")
				continue
			}
			for range maxQ {
				require.NoError(t, send())
			}
			var qFull *chatstate.MessageQueueFullError
			require.ErrorAs(t, send(), &qFull)
			require.EqualValues(t, maxQ, qFull.Max)
			require.Contains(t, qFull.Error(), "max")
		}
		// Full queue on E1 still resumes when delivering queued steer message.
		for _, bb := range []chatstate.BusyBehavior{chatstate.BusyBehaviorSteer, chatstate.BusyBehaviorQueue} {
			f := fixture.withFreshPub()
			s := seedQueue(t, f, chatstate.StateE1, chatstate.BusyBehaviorQueue, chatstate.BusyBehaviorSteer)
			f.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.SendMessage(chatstate.SendMessageInput{Message: userTextMessage("r", f.User.ID, f.Model.ID), BusyBehavior: bb, MaxQueueSize: len(s.queuedMessageIDs)})
				return err
			})
			require.Equal(t, database.ChatStatusRunning, f.readChat(ctx, t, s.chatID).Status)
		}
	})

	t.Run("CompleteRequiresActionRetryClearEditValidation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		f := fixture.withFreshPub()
		valid := func(id string) chatstate.ToolResultInput {
			return chatstate.ToolResultInput{ToolCallID: id, Output: json.RawMessage(`{"ok":true}`)}
		}
		s := seedAOrA1(t, f, 0, "reject_cra", false)
		for _, res := range [][]chatstate.ToolResultInput{
			nil,
			{valid(s.pendingToolCallID), valid("extra")},
			{valid(s.pendingToolCallID), valid(s.pendingToolCallID)},
			{valid("mismatch")},
			{{ToolCallID: s.pendingToolCallID, Output: json.RawMessage(`{`)}},
		} {
			_, err := f.machine(s.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.CompleteRequiresAction(chatstate.CompleteRequiresActionInput{CreatedBy: f.User.ID, ModelConfigID: f.Model.ID, Results: res})
				return err
			})
			require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
		}

		// RecordRetryState rejects null/empty/invalid JSON.
		r0 := seedState(t, f, chatstate.StateR0)
		for _, payload := range []pqtype.NullRawMessage{{}, {RawMessage: json.RawMessage(``), Valid: true}, {RawMessage: json.RawMessage(`{`), Valid: true}} {
			_, err := f.machine(r0.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.RecordRetryState(chatstate.RecordRetryStateInput{RetryState: payload})
				return err
			})
			require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
		}

		// ClearContext requires boundary messages.
		w := seedState(t, f, chatstate.StateW)
		_, err := f.machine(w.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.ClearContext(chatstate.ClearContextInput{})
			return err
		})
		require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)

		// EditMessage rejects non-user message & inserts suffix messages in order.
		c := createTestChat(t, f)
		asst := userTextMessage("asst", f.User.ID, f.Model.ID)
		asst.Role = database.ChatMessageRoleAssistant
		var step chatstate.CommitStepResult
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var err error
			step, err = tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{asst, userTextMessage("orig", f.User.ID, f.Model.ID)}})
			return err
		})
		_, err = f.machine(c.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.EditMessage(chatstate.EditMessageInput{MessageID: step.InsertedMessages[0].ID, CreatedBy: f.User.ID, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("x")})})
			return err
		})
		require.ErrorIs(t, err, chatstate.ErrEditedMessageNotUser)

		s1, s2 := userTextMessage("n1", f.User.ID, f.Model.ID), userTextMessage("n2", f.User.ID, f.Model.ID)
		s1.Role, s2.Role = database.ChatMessageRoleSystem, database.ChatMessageRoleSystem
		var edit chatstate.EditMessageResult
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var err error
			edit, err = tx.EditMessage(chatstate.EditMessageInput{
				MessageID: step.InsertedMessages[1].ID, SuffixMessages: []chatstate.Message{s1, s2},
				CreatedBy: f.User.ID, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")}),
			})
			return err
		})
		require.Len(t, edit.SuffixMessages, 2)
		require.Less(t, edit.ReplacementMessage.ID, edit.SuffixMessages[0].ID)
		require.Less(t, edit.SuffixMessages[0].ID, edit.SuffixMessages[1].ID)
	})
}

func TestOwnershipCompactionAndUnownedInterrupt(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)

	t.Run("AcquireAndAbandon", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		f := f.withFreshPub()
		c := createTestChat(t, f)
		// Unowned Abandon fails.
		_, err := f.machine(c.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.Abandon(chatstate.AbandonInput{})
			return err
		})
		require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)

		// Acquire overwrites fresh ownership without ownership hint; Abandon clears ownership while keeping heartbeat row.
		w1, r1, w2, r2 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: w1, RunnerID: r1})
			return err
		})
		ownBefore := f.Pub.ownershipPublishCount()
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: w2, RunnerID: r2})
			return err
		})
		require.Equal(t, ownBefore, f.Pub.ownershipPublishCount())
		require.Equal(t, w2, f.readChat(ctx, t, c.Chat.ID).WorkerID.UUID)

		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.Abandon(chatstate.AbandonInput{})
			return err
		})
		require.False(t, f.readChat(ctx, t, c.Chat.ID).WorkerID.Valid)
		_, err = f.DB.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: c.Chat.ID, RunnerID: r2})
		require.NoError(t, err)

		// Acquire is orthogonal to execution state.
		for _, state := range []chatstate.ExecutionState{chatstate.StateR0, chatstate.StateW, chatstate.StateE0, chatstate.StateI0, chatstate.StateXW} {
			s := seedState(t, f, state)
			f.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
				return err
			})
			require.Equal(t, state, f.classify(ctx, t, s.chatID))
		}
	})

	t.Run("RequestCompactionLifecycle", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		requestNew := func(ff *testFixture) uuid.UUID {
			s := seedState(t, ff, chatstate.StateW)
			ff.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
				return err
			})
			ownBefore := ff.Pub.ownershipPublishCount()
			ff.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.RequestCompaction(chatstate.RequestCompactionInput{})
				return err
			})
			chat := ff.readChat(ctx, t, s.chatID)
			require.True(t, chat.CompactionRequestedAt.Valid)
			require.False(t, chat.WorkerID.Valid)
			require.Equal(t, ownBefore+1, ff.Pub.ownershipPublishCount())
			return s.chatID
		}

		// Preserved by Acquire, queue append, and plain CommitStep; cleared by ConsumeCompactionRequest.
		ff := f.withFreshPub()
		id := requestNew(ff)
		ff.mustUpdate(ctx, t, id, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
			return err
		})
		sendQueuedMessage(t, ff, ff.machine(id), "q")
		asst := userTextMessage("mid", ff.User.ID, ff.Model.ID)
		asst.Role = database.ChatMessageRoleAssistant
		ff.mustUpdate(ctx, t, id, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{asst}})
			return err
		})
		require.True(t, ff.readChat(ctx, t, id).CompactionRequestedAt.Valid)
		ff.mustUpdate(ctx, t, id, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{asst}, ConsumeCompactionRequest: true})
			return err
		})
		require.False(t, ff.readChat(ctx, t, id).CompactionRequestedAt.Valid)

		// Cleared by terminal transitions (FinishTurn, FinishError, empty-reason Interrupt, EditMessage).
		for _, fn := range []func(*chatstate.Tx, uuid.UUID) error{
			func(tx *chatstate.Tx, _ uuid.UUID) error {
				_, e := tx.FinishTurn(chatstate.FinishTurnInput{})
				return e
			},
			func(tx *chatstate.Tx, _ uuid.UUID) error { _, e := tx.FinishError(finishErrorInput()); return e },
			func(tx *chatstate.Tx, _ uuid.UUID) error { _, e := tx.Interrupt(chatstate.InterruptInput{}); return e },
			func(tx *chatstate.Tx, cid uuid.UUID) error {
				_, e := tx.EditMessage(chatstate.EditMessageInput{MessageID: firstUserMessageID(ctx, t, ff, cid), CreatedBy: ff.User.ID, Content: userTextMessage("e", ff.User.ID, ff.Model.ID).Content})
				return e
			},
		} {
			cid := requestNew(ff)
			ff.mustUpdate(ctx, t, cid, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error { return fn(tx, cid) })
			require.False(t, ff.readChat(ctx, t, cid).CompactionRequestedAt.Valid)
		}

		// Fresh history epoch clears stale retry_state even at attempt 0.
		for _, attempts := range []int{0, 1} {
			s := seedState(t, ff, chatstate.StateE0)
			for range attempts {
				_, err := ff.DB.IncrementChatGenerationAttempt(ctx, s.chatID)
				require.NoError(t, err)
			}
			_, err := ff.DB.UpdateChatRetryState(ctx, database.UpdateChatRetryStateParams{ID: s.chatID, RetryState: []byte(`{"attempt":1}`)})
			require.NoError(t, err)
			before := ff.readChat(ctx, t, s.chatID)
			ff.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.RequestCompaction(chatstate.RequestCompactionInput{})
				return err
			})
			after := ff.readChat(ctx, t, s.chatID)
			require.Zero(t, after.GenerationAttempt)
			require.Greater(t, after.HistoryVersion, before.HistoryVersion)
			require.False(t, after.RetryState.Valid)
		}
	})

	t.Run("InterruptUnownedRunningAndInterrupting", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		ff := f.withFreshPub()
		abandonInterrupt := func(chatID uuid.UUID) {
			ff.mustUpdate(ctx, t, chatID, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
				if err := ownChat(ctx, tx, store, chatID); err != nil {
					return err
				}
				_, err := tx.Interrupt(chatstate.InterruptInput{Reason: "stop"})
				return err
			})
			ff.mustUpdate(ctx, t, chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.Abandon(chatstate.AbandonInput{})
				return err
			})
		}

		for _, preInterrupt := range []bool{false, true} {
			// Empty queue -> W with synthetic cancellation.
			c := createTestChat(t, ff)
			ff.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{assistantToolCallMessage(t, ff.Model.ID, "non_dynamic_tool", "call_"+uuid.NewString())}})
				return err
			})
			if preInterrupt {
				abandonInterrupt(c.Chat.ID)
			}
			var res chatstate.InterruptResult
			ff.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				var err error
				res, err = tx.Interrupt(chatstate.InterruptInput{Reason: "stop"})
				return err
			})
			require.Equal(t, chatstate.StateW, ff.classify(ctx, t, c.Chat.ID))
			require.Len(t, res.CancellationMessages, 1)

			// Queued head -> R0 unowned, promoted head deleted.
			c2 := createTestChat(t, ff)
			q := sendQueuedMessage(t, ff, ff.machine(c2.Chat.ID), "q")
			if preInterrupt {
				abandonInterrupt(c2.Chat.ID)
			}
			ff.mustUpdate(ctx, t, c2.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				var err error
				res, err = tx.Interrupt(chatstate.InterruptInput{Reason: "stop"})
				return err
			})
			require.Equal(t, chatstate.StateR0, ff.classify(ctx, t, c2.Chat.ID))
			require.True(t, res.FinishedInterruption)
			require.True(t, res.PromotedQueuedAt.Equal(q.QueuedMessage.CreatedAt))
			requireQueuedMessageDeleted(ctx, t, ff, c2.Chat.ID, q.QueuedMessage.ID)

			// Edited head -> P with queue intact.
			s := seedBlockedHead(t, ff, chatstate.StateR1, 0)
			if preInterrupt {
				abandonInterrupt(s.chatID)
			}
			ff.mustUpdate(ctx, t, s.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				var err error
				res, err = tx.Interrupt(chatstate.InterruptInput{Reason: "stop"})
				return err
			})
			require.Equal(t, chatstate.StateP, ff.classify(ctx, t, s.chatID))
			require.True(t, res.FinishedInterruption)
			require.True(t, res.PromotedQueuedAt.IsZero())
		}
	})
}

func TestValidateToolResultsMCPAndFiles(t *testing.T) {
	t.Parallel()

	t.Run("ValidateToolResults", func(t *testing.T) {
		t.Parallel()
		pending := map[string]string{"call_a": "execute", "call_b": "read_file"}
		rA := chatstate.ToolResultInput{ToolCallID: "call_a", Output: json.RawMessage(`{"ok":true}`)}
		rB := chatstate.ToolResultInput{ToolCallID: "call_b", Output: json.RawMessage(`"done"`)}
		bad := chatstate.ToolResultInput{ToolCallID: "call_b", Output: json.RawMessage(`{`)}
		rC := chatstate.ToolResultInput{ToolCallID: "call_c", Output: json.RawMessage(`{}`)}
		for _, tc := range []struct {
			results   []chatstate.ToolResultInput
			wantCause error
			wantID    string
		}{
			{[]chatstate.ToolResultInput{rA, rB}, nil, ""},
			{[]chatstate.ToolResultInput{rA, rB, rA}, chatstate.ErrToolResultDuplicate, "call_a"},
			{[]chatstate.ToolResultInput{rA, bad}, chatstate.ErrToolResultInvalidJSON, "call_b"},
			{[]chatstate.ToolResultInput{rA}, chatstate.ErrToolResultMissing, "call_b"},
			{[]chatstate.ToolResultInput{rA, rB, rC}, chatstate.ErrToolResultUnexpected, "call_c"},
			{[]chatstate.ToolResultInput{rC, bad}, chatstate.ErrToolResultInvalidJSON, "call_b"},
			{[]chatstate.ToolResultInput{rA, rC}, chatstate.ErrToolResultMissing, "call_b"},
		} {
			inv := chatstate.ValidateToolResults(tc.results, pending)
			if tc.wantCause == nil {
				require.Nil(t, inv)
			} else {
				require.ErrorIs(t, inv, tc.wantCause)
				require.Equal(t, tc.wantID, inv.ToolCallID)
			}
		}
	})

	t.Run("ReplaceInlineMCPServers", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := dbauthz.AsSystemRestricted(testutil.Context(t, testutil.WaitShort))
		chat := dbgen.Chat(t, f.DB, database.Chat{OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID})
		bySlug := func() map[string]database.ChatMCPServer {
			rows, err := f.DB.GetChatMCPServersByChatID(ctx, chat.ID)
			require.NoError(t, err)
			m := make(map[string]database.ChatMCPServer, len(rows))
			for _, r := range rows {
				m[r.Slug] = r
			}
			return m
		}
		require.NoError(t, chatstate.ReplaceInlineMCPServers(ctx, f.DB, chat.ID, []codersdk.InlineMCPServerRequest{
			{Slug: "a", URL: "https://a.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer a"}},
			{Slug: "b", URL: "https://b.example.com/mcp"},
		}))
		m := bySlug()
		require.Len(t, m, 2)
		origA := m["a"].ID
		require.NoError(t, chatstate.ReplaceInlineMCPServers(ctx, f.DB, chat.ID, []codersdk.InlineMCPServerRequest{
			{Slug: "a", URL: "https://a2.example.com/mcp"},
			{Slug: "c", URL: "https://c.example.com/mcp", ToolAllowList: []string{"lookup"}},
		}))
		m = bySlug()
		require.Len(t, m, 2)
		require.Equal(t, origA, m["a"].ID)
		require.Equal(t, []string{"lookup"}, m["c"].ToolAllowList)
		require.NoError(t, chatstate.ReplaceInlineMCPServers(ctx, f.DB, chat.ID, nil))
		require.Empty(t, bySlug())
	})

	t.Run("LinkFiles", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		for _, dbErr := range []*pq.Error{
			{Code: "23503", Constraint: string(database.ForeignKeyChatFileLinksFileID)},
			{Code: "23505", Constraint: string(database.UniqueChatFileLinksFileIDKey)},
		} {
			store := dbmock.NewMockStore(gomock.NewController(t))
			chatID, fileID := uuid.New(), uuid.New()
			store.EXPECT().LinkChatFiles(gomock.Any(), database.LinkChatFilesParams{ChatID: chatID, MaxFileLinks: 20, FileIds: []uuid.UUID{fileID}}).Return(int32(0), dbErr)
			err := chatstate.LinkFiles(ctx, store, chatID, []uuid.UUID{fileID}, 20)
			require.ErrorIs(t, err, chatstate.ErrChatFileUnavailable)
			require.ErrorIs(t, err, dbErr)
		}
		for _, maxLinks := range []int{-1, 0} {
			err := chatstate.LinkFiles(ctx, dbmock.NewMockStore(gomock.NewController(t)), uuid.New(), []uuid.UUID{uuid.New()}, maxLinks)
			require.ErrorContains(t, err, "max file links must be positive", fmt.Sprintf("max=%d", maxLinks))
		}
	})
}
