package chatstate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type (
	caseKey struct {
		tr   chatstate.Transition
		from chatstate.ExecutionState
		want chatstate.ExecutionState
	}
	fullCaseKey struct {
		caseKey
		scenario string
	}
	disallowedCaseKey struct {
		tr   chatstate.Transition
		from chatstate.ExecutionState
	}
	transitionResult struct {
		setProject             chatstate.SetProjectResult
		sendMessage            chatstate.SendMessageResult
		editMessage            chatstate.EditMessageResult
		clearContext           chatstate.ClearContextResult
		deleteQueued           chatstate.DeleteQueuedMessageResult
		steerQueued            chatstate.SteerQueuedMessageResult
		editQueued             chatstate.EditQueuedMessageResult
		interrupt              chatstate.InterruptResult
		completeRequiresAction chatstate.CompleteRequiresActionResult
		deliverSteer           chatstate.DeliverSteerMessagesResult
		commitStep             chatstate.CommitStepResult
		finishInterruption     chatstate.FinishInterruptionResult
		finishTurn             chatstate.FinishTurnResult
		reconcile              chatstate.ReconcileInvalidStateResult
	}
	seederFn  func(t *testing.T, f *testFixture, from chatstate.ExecutionState) seededChat
	applierFn func(t *testing.T, f *testFixture, tx *chatstate.Tx, s seededChat, from chatstate.ExecutionState, r *transitionResult) error
	assertFn  func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, r transitionResult)
	caseSpec  struct {
		tr, scenario  string
		transition    chatstate.Transition
		from, want    chatstate.ExecutionState
		seed          seederFn
		apply         applierFn
		assert        assertFn
		assertFailure func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, err error)
	}
)

func (s caseSpec) key() caseKey         { return caseKey{s.transition, s.from, s.want} }
func (s caseSpec) fullKey() fullCaseKey { return fullCaseKey{s.key(), s.scenario} }
func (s caseSpec) subtestName() string {
	n := fmt.Sprintf("%s/%s_to_%s", s.transition, s.from, s.want)
	if s.scenario != "" {
		n += "/" + s.scenario
	}
	return n
}

func (f *testFixture) withFreshPub() *testFixture {
	cp := *f
	cp.Pub = newRecordingPubsub()
	return &cp
}

func clearBoundaryMessages(t *testing.T) []chatstate.Message {
	t.Helper()
	callID := "chat_cleared_" + uuid.NewString()
	msgs := []chatstate.Message{
		{Role: database.ChatMessageRoleUser, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("context cleared")}), Visibility: database.ChatMessageVisibilityModel, ContentVersion: chatprompt.CurrentContentVersion, Compressed: true},
		{Role: database.ChatMessageRoleAssistant, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageToolCall(callID, "chat_cleared", json.RawMessage(`{"source":"manual"}`))}), Visibility: database.ChatMessageVisibilityUser, ContentVersion: chatprompt.CurrentContentVersion, Compressed: true},
		{Role: database.ChatMessageRoleTool, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageToolResult(callID, "chat_cleared", json.RawMessage(`{"source":"manual"}`), false, false)}), Visibility: database.ChatMessageVisibilityBoth, ContentVersion: chatprompt.CurrentContentVersion, Compressed: true},
	}
	return msgs
}

func applyDefault(tr chatstate.Transition) applierFn {
	return func(t *testing.T, f *testFixture, tx *chatstate.Tx, s seededChat, from chatstate.ExecutionState, r *transitionResult) error {
		var err error
		firstQ := int64(0)
		if len(s.queuedMessageIDs) > 0 {
			firstQ = s.queuedMessageIDs[0]
		}
		switch tr {
		case chatstate.TransitionSetArchived:
			archived := from != chatstate.StateXW && from != chatstate.StateXE0 && from != chatstate.StateXE1 && from != chatstate.StateXE1P
			_, err = tx.SetArchived(chatstate.SetArchivedInput{Archived: archived})
		case chatstate.TransitionSetProject:
			p := dbgen.ChatProject(t, f.DB, database.ChatProject{OrganizationID: f.Org.ID, OwnerID: f.User.ID})
			r.setProject, err = tx.SetProject(chatstate.SetProjectInput{ProjectID: uuid.NullUUID{UUID: p.ID, Valid: true}})
		case chatstate.TransitionSendMessage:
			r.sendMessage, err = tx.SendMessage(chatstate.SendMessageInput{
				Message: userTextMessage("sm-queue", f.User.ID, f.Model.ID), BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
			})
		case chatstate.TransitionEditMessage:
			r.editMessage, err = tx.EditMessage(chatstate.EditMessageInput{
				MessageID: s.initialUserMessageID, CreatedBy: f.User.ID, Content: mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")}),
			})
		case chatstate.TransitionRequestCompaction:
			_, err = tx.RequestCompaction(chatstate.RequestCompactionInput{})
		case chatstate.TransitionClearContext:
			r.clearContext, err = tx.ClearContext(chatstate.ClearContextInput{Messages: clearBoundaryMessages(t)})
		case chatstate.TransitionDeleteQueuedMessage:
			r.deleteQueued, err = tx.DeleteQueuedMessage(chatstate.DeleteQueuedMessageInput{QueuedMessageID: firstQ})
		case chatstate.TransitionSteerQueuedMessage:
			r.steerQueued, err = tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: firstQ})
		case chatstate.TransitionEditQueuedMessage:
			r.editQueued, err = tx.EditQueuedMessage(chatstate.EditQueuedMessageInput{QueuedMessageID: firstQ, Editing: new(true)})
		case chatstate.TransitionInterrupt:
			if from == chatstate.StateR0 || from == chatstate.StateR1 || from == chatstate.StateR1P {
				if err := ownChat(testutil.Context(t, testutil.WaitShort), tx, f.DB, s.chatID); err != nil {
					return err
				}
			}
			r.interrupt, err = tx.Interrupt(chatstate.InterruptInput{Reason: "test"})
		case chatstate.TransitionCompleteRequiresAction:
			var res []chatstate.ToolResultInput
			if s.pendingToolCallID != "" {
				res = []chatstate.ToolResultInput{{ToolCallID: s.pendingToolCallID, Output: json.RawMessage(`{"ok":true}`)}}
			}
			r.completeRequiresAction, err = tx.CompleteRequiresAction(chatstate.CompleteRequiresActionInput{CreatedBy: f.User.ID, ModelConfigID: f.Model.ID, Results: res})
		case chatstate.TransitionCancelRequiresAction:
			_, err = tx.CancelRequiresAction(chatstate.CancelRequiresActionInput{Reason: "cancel from test"})
		case chatstate.TransitionRecordGenerationAttempt:
			_, err = tx.RecordGenerationAttempt(chatstate.RecordGenerationAttemptInput{})
		case chatstate.TransitionRecordRetryState:
			_, err = tx.RecordRetryState(chatstate.RecordRetryStateInput{RetryState: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"attempt":1,"delay_ms":250,"error":"retry","retrying_at":"2026-05-29T00:00:00Z"}`), Valid: true}})
		case chatstate.TransitionDeliverSteerMessages:
			r.deliverSteer, err = tx.DeliverSteerMessages(chatstate.DeliverSteerMessagesInput{})
		case chatstate.TransitionCommitStep:
			asst := userTextMessage("assistant", f.User.ID, f.Model.ID)
			asst.Role = database.ChatMessageRoleAssistant
			r.commitStep, err = tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{asst}})
		case chatstate.TransitionEnterRequiresAction:
			_, err = tx.EnterRequiresAction(chatstate.EnterRequiresActionInput{})
		case chatstate.TransitionFinishInterruption:
			r.finishInterruption, err = tx.FinishInterruption(chatstate.FinishInterruptionInput{})
		case chatstate.TransitionFinishTurn:
			r.finishTurn, err = tx.FinishTurn(chatstate.FinishTurnInput{})
		case chatstate.TransitionFinishError:
			_, err = tx.FinishError(finishErrorInput())
		case chatstate.TransitionReconcileInvalidState:
			r.reconcile, err = tx.ReconcileInvalidState(chatstate.ReconcileInvalidStateInput{})
		default:
			t.Fatalf("no default applier for %s", tr)
		}
		return err
	}
}

func applySendSteer(t *testing.T, f *testFixture, tx *chatstate.Tx, _ seededChat, _ chatstate.ExecutionState, r *transitionResult) error {
	var err error
	r.sendMessage, err = tx.SendMessage(chatstate.SendMessageInput{
		Message: userTextMessage("sm-steer", f.User.ID, f.Model.ID), BusyBehavior: chatstate.BusyBehaviorSteer, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
	})
	return err
}

func applyDeleteAt(idx int) applierFn {
	return func(_ *testing.T, _ *testFixture, tx *chatstate.Tx, s seededChat, _ chatstate.ExecutionState, r *transitionResult) error {
		var err error
		r.deleteQueued, err = tx.DeleteQueuedMessage(chatstate.DeleteQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[idx]})
		return err
	}
}

func applySteerAt(idx int) applierFn {
	return func(_ *testing.T, _ *testFixture, tx *chatstate.Tx, s seededChat, _ chatstate.ExecutionState, r *transitionResult) error {
		var err error
		r.steerQueued, err = tx.SteerQueuedMessage(chatstate.SteerQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[idx]})
		return err
	}
}

func applySetEditing(idx int, editing bool) applierFn {
	return func(_ *testing.T, _ *testFixture, tx *chatstate.Tx, s seededChat, _ chatstate.ExecutionState, r *transitionResult) error {
		var err error
		r.editQueued, err = tx.EditQueuedMessage(chatstate.EditQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[idx], Editing: &editing})
		return err
	}
}

func applyContentEdit(t *testing.T, _ *testFixture, tx *chatstate.Tx, s seededChat, _ chatstate.ExecutionState, r *transitionResult) error {
	var err error
	r.editQueued, err = tx.EditQueuedMessage(chatstate.EditQueuedMessageInput{QueuedMessageID: s.queuedMessageIDs[0], Content: userMessageContent(t, "edited-queued-body")})
	return err
}

func withEditingRow(seed seederFn, idx int) seederFn {
	return func(t *testing.T, f *testFixture, from chatstate.ExecutionState) seededChat {
		s := seed(t, f, from)
		beginQueuedMessageEdit(testutil.Context(t, testutil.WaitShort), t, f, s.chatID, s.queuedMessageIDs[idx])
		s.editingQueuedID = s.queuedMessageIDs[idx]
		return s
	}
}

func seedQueueWith(behaviors ...chatstate.BusyBehavior) seederFn {
	return func(t *testing.T, f *testFixture, from chatstate.ExecutionState) seededChat {
		return seedQueue(t, f, from, behaviors...)
	}
}

func seedSteerHeadUnderEdit(t *testing.T, f *testFixture, from chatstate.ExecutionState) seededChat {
	return seedQueue(t, f, from, chatstate.BusyBehaviorSteer, chatstate.BusyBehaviorQueue)
}

func seedSteerEditBehindHead(t *testing.T, f *testFixture, from chatstate.ExecutionState) seededChat {
	return withEditingRow(seedQueueWith(chatstate.BusyBehaviorSteer, chatstate.BusyBehaviorSteer, chatstate.BusyBehaviorQueue), 1)(t, f, readyHeadOf[from])
}

func seedPausedSteerEditBehindHead(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat {
	return pauseSeeded(t, f, seedSteerEditBehindHead(t, f, chatstate.StateR1P))
}

func assertPromotedRows(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, promoted []database.ChatMessage, idxs []int) {
	t.Helper()
	require.Len(t, promoted, len(idxs))
	afterHist := historyMessageIDs(ctx, t, f, s.chatID)
	require.GreaterOrEqual(t, len(afterHist), len(base.historyIDs)+len(idxs))
	for i, idx := range idxs {
		msg := requireChatMessageByID(ctx, t, f, promoted[i].ID)
		requireQueuedMessageLink(t, msg, s.queuedMessageIDs[idx])
		assertChatMessageText(t, msg, s.queuedMessageBodies[idx])
		requireQueuedMessageDeleted(ctx, t, f, s.chatID, s.queuedMessageIDs[idx])
	}
}

func assertQueueAndEdit(wantQueue func(seededChat) []int64, editingIdx int, promotedIdxs ...int) assertFn {
	return func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, r transitionResult) {
		require.Equal(t, wantQueue(s), queuedIDsByPosition(ctx, t, f, s.chatID))
		var wantEditID int64
		if editingIdx >= 0 {
			wantEditID = s.queuedMessageIDs[editingIdx]
		}
		assertQueueEditMarkers(ctx, t, f, s.chatID, wantEditID)
		if len(promotedIdxs) > 0 {
			var promoted []database.ChatMessage
			switch {
			case len(r.steerQueued.InsertedMessages) > 0:
				promoted = r.steerQueued.InsertedMessages
			case len(r.finishTurn.PromotedMessages) > 0:
				promoted = r.finishTurn.PromotedMessages
			case len(r.finishInterruption.PromotedMessages) > 0:
				promoted = r.finishInterruption.PromotedMessages
			case len(r.deliverSteer.DeliveredMessages) > 0:
				promoted = r.deliverSteer.DeliveredMessages
			default:
				for _, id := range historyMessageIDs(ctx, t, f, s.chatID)[len(base.historyIDs):] {
					promoted = append(promoted, requireChatMessageByID(ctx, t, f, id))
				}
			}
			assertPromotedRows(ctx, t, f, s, base, promoted, promotedIdxs)
		}
	}
}

func allRows(s seededChat) []int64  { return s.queuedMessageIDs }
func tailRows(s seededChat) []int64 { return slices.Clone(s.queuedMessageIDs[1:]) }
func noRows(seededChat) []int64     { return []int64{} }
func headOnly(s seededChat) []int64 { return s.queuedMessageIDs[:1] }
func fromIdx(i int) func(seededChat) []int64 {
	return func(s seededChat) []int64 { return slices.Clone(s.queuedMessageIDs[i:]) }
}

func matrixCases() []caseSpec {
	Q, S := chatstate.BusyBehaviorQueue, chatstate.BusyBehaviorSteer
	multi := seedStateMultiQueued
	multiEdit1 := withEditingRow(seedStateMultiQueued, 1)
	var cases []caseSpec
	add := func(cs ...caseSpec) { cases = append(cases, cs...) }
	addSimple := func(tr chatstate.Transition, pairs [][2]chatstate.ExecutionState, assert assertFn) {
		for _, p := range pairs {
			add(caseSpec{transition: tr, from: p[0], want: p[1], assert: assert})
		}
	}

	// SetArchived, SetProject, EditMessage, RequestCompaction, ClearContext, RecordGenerationAttempt, RecordRetryState, CommitStep, FinishError.
	addSimple(chatstate.TransitionSetArchived, [][2]chatstate.ExecutionState{
		{chatstate.StateW, chatstate.StateXW}, {chatstate.StateE0, chatstate.StateXE0}, {chatstate.StateE1, chatstate.StateXE1}, {chatstate.StateE1P, chatstate.StateXE1P},
		{chatstate.StateXW, chatstate.StateW}, {chatstate.StateXE0, chatstate.StateE0}, {chatstate.StateXE1, chatstate.StateE1}, {chatstate.StateXE1P, chatstate.StateE1P},
	}, func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, _ transitionResult) {
		after := f.readChat(ctx, t, s.chatID)
		require.Equal(t, !base.chat.Archived, after.Archived)
		require.Equal(t, base.queueIDs, queuedIDsByPosition(ctx, t, f, s.chatID))
		assertQueueEditMarkers(ctx, t, f, s.chatID, s.editingQueuedID)
	})
	addSimple(chatstate.TransitionSetProject, [][2]chatstate.ExecutionState{
		{chatstate.StateW, chatstate.StateW}, {chatstate.StateE0, chatstate.StateE0}, {chatstate.StateE1, chatstate.StateE1}, {chatstate.StateE1P, chatstate.StateE1P}, {chatstate.StateP, chatstate.StateP},
	}, func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, _ snapshotBaseline, r transitionResult) {
		require.True(t, r.setProject.Chat.ProjectID.Valid)
		require.Equal(t, r.setProject.Chat.ProjectID, f.readChat(ctx, t, s.chatID).ProjectID)
	})
	for _, from := range []chatstate.ExecutionState{
		chatstate.StateW, chatstate.StateE0, chatstate.StateE1, chatstate.StateE1P, chatstate.StateP,
		chatstate.StateR0, chatstate.StateR1, chatstate.StateR1P, chatstate.StateI0, chatstate.StateI1, chatstate.StateI1P,
		chatstate.StateA0, chatstate.StateA1, chatstate.StateA1P,
	} {
		add(caseSpec{transition: chatstate.TransitionEditMessage, from: from, want: chatstate.StateR0, assert: func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, _ snapshotBaseline, r transitionResult) {
			require.Empty(t, queuedIDsByPosition(ctx, t, f, s.chatID))
			require.False(t, f.readChat(ctx, t, s.chatID).LastError.Valid)
			assertChatMessageText(t, requireChatMessageByID(ctx, t, f, r.editMessage.ReplacementMessage.ID), "edited")
		}})
	}
	addSimple(chatstate.TransitionRequestCompaction, [][2]chatstate.ExecutionState{
		{chatstate.StateW, chatstate.StateR0}, {chatstate.StateE0, chatstate.StateR0}, {chatstate.StateE1, chatstate.StateR1}, {chatstate.StateE1P, chatstate.StateR1P},
	}, func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, _ transitionResult) {
		require.Equal(t, database.ChatStatusRunning, f.readChat(ctx, t, s.chatID).Status)
		require.Equal(t, base.queueIDs, queuedIDsByPosition(ctx, t, f, s.chatID))
		assertQueueEditMarkers(ctx, t, f, s.chatID, s.editingQueuedID)
	})
	addSimple(chatstate.TransitionClearContext, [][2]chatstate.ExecutionState{
		{chatstate.StateW, chatstate.StateW}, {chatstate.StateE0, chatstate.StateW},
	}, func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, _ snapshotBaseline, r transitionResult) {
		require.Len(t, r.clearContext.InsertedMessages, 3)
	})
	addSimple(chatstate.TransitionRecordGenerationAttempt, [][2]chatstate.ExecutionState{
		{chatstate.StateR0, chatstate.StateR0}, {chatstate.StateR1, chatstate.StateR1}, {chatstate.StateR1P, chatstate.StateR1P},
	}, nil)
	addSimple(chatstate.TransitionRecordRetryState, [][2]chatstate.ExecutionState{
		{chatstate.StateR0, chatstate.StateR0}, {chatstate.StateR1, chatstate.StateR1}, {chatstate.StateR1P, chatstate.StateR1P},
	}, nil)
	addSimple(chatstate.TransitionCommitStep, [][2]chatstate.ExecutionState{
		{chatstate.StateR0, chatstate.StateR0}, {chatstate.StateR1, chatstate.StateR1}, {chatstate.StateR1P, chatstate.StateR1P},
	}, func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, r transitionResult) {
		require.Len(t, r.commitStep.InsertedMessages, 1)
		require.Len(t, historyMessageIDs(ctx, t, f, s.chatID), len(base.historyIDs)+1)
		require.Equal(t, base.chat.QueueVersion, f.readChat(ctx, t, s.chatID).QueueVersion)
	})
	addSimple(chatstate.TransitionFinishError, [][2]chatstate.ExecutionState{
		{chatstate.StateR0, chatstate.StateE0}, {chatstate.StateR1, chatstate.StateE1}, {chatstate.StateR1P, chatstate.StateE1P}, {chatstate.StateW, chatstate.StateE0},
	}, func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, _ transitionResult) {
		after := f.readChat(ctx, t, s.chatID)
		require.Equal(t, database.ChatStatusError, after.Status)
		require.True(t, after.LastError.Valid)
		require.Equal(t, base.queueIDs, queuedIDsByPosition(ctx, t, f, s.chatID))
	})

	// SendMessage (queue + steer).
	for _, p := range [][2]chatstate.ExecutionState{
		{chatstate.StateW, chatstate.StateR0}, {chatstate.StateE0, chatstate.StateR0},
		{chatstate.StateE1, chatstate.StateR1}, {chatstate.StateE1P, chatstate.StateE1P}, {chatstate.StateP, chatstate.StateP},
		{chatstate.StateR0, chatstate.StateR1}, {chatstate.StateR1, chatstate.StateR1}, {chatstate.StateR1P, chatstate.StateR1P},
		{chatstate.StateI0, chatstate.StateI1}, {chatstate.StateI1, chatstate.StateI1}, {chatstate.StateI1P, chatstate.StateI1P},
		{chatstate.StateA0, chatstate.StateA1}, {chatstate.StateA1, chatstate.StateA1}, {chatstate.StateA1P, chatstate.StateA1P},
	} {
		add(caseSpec{transition: chatstate.TransitionSendMessage, from: p[0], want: p[1], scenario: "queue"})
	}
	add(
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateE1, want: chatstate.StateR1P, scenario: "edit_behind_head", seed: multiEdit1},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateE1, want: chatstate.StateR1, scenario: "queue_steer_jumps", seed: seedQueueWith(Q, S, Q)},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateW, want: chatstate.StateR0, scenario: "steer", apply: applySendSteer},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateE0, want: chatstate.StateR0, scenario: "steer", apply: applySendSteer},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateE1, want: chatstate.StateR0, scenario: "steer", seed: seedQueueWith(S, S), apply: applySendSteer},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateE1, want: chatstate.StateR1, scenario: "steer", seed: seedQueueWith(Q, S, Q), apply: applySendSteer},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateE1P, want: chatstate.StateR1P, scenario: "steer", apply: applySendSteer},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateP, want: chatstate.StateR1P, scenario: "steer", apply: applySendSteer},
		caseSpec{transition: chatstate.TransitionSendMessage, from: chatstate.StateP, want: chatstate.StateP, scenario: "steer_edit_behind_head", seed: seedPausedSteerEditBehindHead, apply: applySendSteer},
	)
	for _, s := range []chatstate.ExecutionState{chatstate.StateE1P, chatstate.StateR1P, chatstate.StateI1P, chatstate.StateA1P} {
		add(caseSpec{transition: chatstate.TransitionSendMessage, from: s, want: s, scenario: "edit_steer_head", seed: seedSteerHeadUnderEdit, apply: applySendSteer})
	}
	for _, p := range [][2]chatstate.ExecutionState{
		{chatstate.StateR0, chatstate.StateR1}, {chatstate.StateR1, chatstate.StateR1}, {chatstate.StateR1P, chatstate.StateR1},
		{chatstate.StateI0, chatstate.StateI1}, {chatstate.StateI1, chatstate.StateI1}, {chatstate.StateI1P, chatstate.StateI1},
		{chatstate.StateA0, chatstate.StateA1}, {chatstate.StateA1, chatstate.StateA1}, {chatstate.StateA1P, chatstate.StateA1},
	} {
		add(caseSpec{transition: chatstate.TransitionSendMessage, from: p[0], want: p[1], scenario: "steer", apply: applySendSteer})
	}

	// DeleteQueuedMessage.
	for _, p := range [][3]chatstate.ExecutionState{
		{chatstate.StateE1, chatstate.StateE0, chatstate.StateE1P},
		{chatstate.StateR1, chatstate.StateR0, chatstate.StateR1P},
		{chatstate.StateI1, chatstate.StateI0, chatstate.StateI1P},
		{chatstate.StateA1, chatstate.StateA0, chatstate.StateA1P},
	} {
		ready, empty, blocked := p[0], p[1], p[2]
		add(
			caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: ready, want: empty},
			caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: ready, want: ready, scenario: "multi", seed: multi},
			caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: ready, want: blocked, scenario: "edit_behind_head", seed: multiEdit1},
			caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: blocked, want: empty},
			caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: blocked, want: ready, scenario: "multi", seed: multi},
			caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: blocked, want: blocked, scenario: "target_behind_head", seed: multi, apply: applyDeleteAt(1)},
		)
	}
	add(
		caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: chatstate.StateP, want: chatstate.StateW, assert: assertQueueAndEdit(noRows, -1)},
		caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: chatstate.StateP, want: chatstate.StateR0, seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat { return seedPaused(t, f, 1) }, assert: assertQueueAndEdit(noRows, -1, 1)},
		caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: chatstate.StateP, want: chatstate.StateR1, seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat { return seedPaused(t, f, 2) }, assert: assertQueueAndEdit(fromIdx(2), -1, 1)},
		caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: chatstate.StateP, want: chatstate.StateP, scenario: "target_behind_head", seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat { return seedPaused(t, f, 1) }, apply: applyDeleteAt(1), assert: assertQueueAndEdit(headOnly, 0)},
		caseSpec{transition: chatstate.TransitionDeleteQueuedMessage, from: chatstate.StateP, want: chatstate.StateP, scenario: "steer_edit_behind_head", seed: seedPausedSteerEditBehindHead, apply: applyDeleteAt(0), assert: assertQueueAndEdit(tailRows, 1)},
	)

	// SteerQueuedMessage.
	add(
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateE1, want: chatstate.StateR0},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateE1, want: chatstate.StateR1, scenario: "multi", seed: multi},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateE1, want: chatstate.StateR1, scenario: "steer_jumps", seed: seedQueueWith(Q, S, Q), apply: applySteerAt(2)},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateE1, want: chatstate.StateR1P, scenario: "edit_behind_head", seed: multiEdit1},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateE1P, want: chatstate.StateR0},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateE1P, want: chatstate.StateR1, scenario: "multi", seed: multi},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateE1P, want: chatstate.StateR1P, scenario: "target_behind_head", seed: multi, apply: applySteerAt(1)},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateR1, want: chatstate.StateR1, scenario: "steer_jumps", seed: seedQueueWith(Q, S, Q)},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateP, want: chatstate.StateR0, assert: assertQueueAndEdit(noRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateP, want: chatstate.StateR1, seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat { return seedPaused(t, f, 1) }, assert: assertQueueAndEdit(tailRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateP, want: chatstate.StateR1P, scenario: "target_behind_head", seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat { return seedPaused(t, f, 1) }, apply: applySteerAt(1), assert: assertQueueAndEdit(headOnly, 0, 1)},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateP, want: chatstate.StateP, scenario: "edit_steer_head", seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat {
			return pauseSeeded(t, f, seedSteerHeadUnderEdit(t, f, chatstate.StateR1P))
		}, apply: applySteerAt(1), assert: assertQueueAndEdit(allRows, 0)},
		caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: chatstate.StateP, want: chatstate.StateP, scenario: "steer_edit_behind_head", seed: seedPausedSteerEditBehindHead, apply: applySteerAt(0), assert: assertQueueAndEdit(allRows, 1)},
	)
	for _, s := range []chatstate.ExecutionState{chatstate.StateE1P, chatstate.StateR1P, chatstate.StateI1P, chatstate.StateA1P} {
		add(caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: s, want: s, scenario: "edit_steer_head", seed: seedSteerHeadUnderEdit, apply: applySteerAt(1)})
	}
	for _, p := range [][2]chatstate.ExecutionState{
		{chatstate.StateR1, chatstate.StateR1P}, {chatstate.StateI1, chatstate.StateI1P}, {chatstate.StateA1, chatstate.StateA1P},
	} {
		add(
			caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: p[0], want: p[0], scenario: "multi", seed: multi, apply: applySteerAt(1)},
			caseSpec{transition: chatstate.TransitionSteerQueuedMessage, from: p[1], want: p[0], scenario: "multi", seed: multi},
		)
	}

	// EditQueuedMessage (P + E1/R1/I1/A1 + blocked siblings).
	add(
		caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: chatstate.StateP, want: chatstate.StateP, scenario: "content_edit", apply: applyContentEdit, assert: assertQueueAndEdit(allRows, 0)},
		caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: chatstate.StateP, want: chatstate.StateR0, scenario: "end_edit", apply: applySetEditing(0, false), assert: assertQueueAndEdit(noRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: chatstate.StateP, want: chatstate.StateR1, scenario: "end_edit", seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat { return seedPaused(t, f, 1) }, apply: applySetEditing(0, false), assert: assertQueueAndEdit(tailRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: chatstate.StateP, want: chatstate.StateR1, scenario: "steer_edit_behind_head", seed: seedPausedSteerEditBehindHead, apply: applySetEditing(1, false), assert: assertQueueAndEdit(fromIdx(2), -1, 0, 1)},
		caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: chatstate.StateP, want: chatstate.StateP, scenario: "refused", seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat { return seedPaused(t, f, 1) }, apply: applySetEditing(1, true), assertFailure: func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, err error) {
			require.ErrorIs(t, err, chatstate.ErrPausedQueuedHeadUnderEdit)
			assertNoMutationOrPublish(ctx, t, f, s.chatID, base)
		}},
	)
	for _, blocked := range []chatstate.ExecutionState{chatstate.StateE1P, chatstate.StateR1P, chatstate.StateI1P, chatstate.StateA1P} {
		ready := readyHeadOf[blocked]
		add(
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: ready, want: blocked, scenario: "begin_edit", seed: multi, apply: applySetEditing(0, true), assert: assertQueueAndEdit(allRows, 0)},
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: ready, want: ready, scenario: "target_behind_head", seed: multi, apply: applySetEditing(1, true), assert: assertQueueAndEdit(allRows, 1)},
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: ready, want: blocked, scenario: "steer_edit_behind_head", seed: seedQueueWith(S, S, Q), apply: applySetEditing(1, true), assert: assertQueueAndEdit(allRows, 1)},
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: ready, want: ready, scenario: "end_edit", seed: multiEdit1, apply: applySetEditing(1, false), assert: assertQueueAndEdit(allRows, -1)},
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: blocked, want: blocked, scenario: "begin_edit", seed: multi, apply: applySetEditing(0, true), assert: assertQueueAndEdit(allRows, 0)},
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: blocked, want: blocked, scenario: "content_edit", seed: multi, apply: applyContentEdit, assert: assertQueueAndEdit(allRows, 0)},
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: blocked, want: ready, scenario: "move_edit", seed: multi, apply: applySetEditing(1, true), assert: assertQueueAndEdit(allRows, 1)},
			caseSpec{transition: chatstate.TransitionEditQueuedMessage, from: blocked, want: ready, scenario: "end_edit", seed: multi, apply: applySetEditing(0, false), assert: assertQueueAndEdit(allRows, -1)},
		)
	}

	// Interrupt, CompleteRequiresAction, CancelRequiresAction, EnterRequiresAction.
	for _, s := range []chatstate.ExecutionState{chatstate.StateW, chatstate.StateE0, chatstate.StateE1, chatstate.StateE1P, chatstate.StateP, chatstate.StateI0, chatstate.StateI1, chatstate.StateI1P} {
		add(caseSpec{transition: chatstate.TransitionInterrupt, from: s, want: s})
	}
	addSimple(chatstate.TransitionInterrupt, [][2]chatstate.ExecutionState{
		{chatstate.StateR0, chatstate.StateI0}, {chatstate.StateR1, chatstate.StateI1}, {chatstate.StateR1P, chatstate.StateI1P},
		{chatstate.StateA0, chatstate.StateR0}, {chatstate.StateA1, chatstate.StateR1}, {chatstate.StateA1P, chatstate.StateR1P},
	}, nil)
	addSimple(chatstate.TransitionCompleteRequiresAction, [][2]chatstate.ExecutionState{
		{chatstate.StateA0, chatstate.StateR0}, {chatstate.StateA1, chatstate.StateR1}, {chatstate.StateA1P, chatstate.StateR1P},
	}, func(_ context.Context, t *testing.T, _ *testFixture, s seededChat, _ snapshotBaseline, r transitionResult) {
		require.Len(t, r.completeRequiresAction.InsertedMessages, 1)
		assertToolResult(t, r.completeRequiresAction.InsertedMessages[0], s.pendingToolCallID, false, `{"ok":true}`)
	})
	add(
		caseSpec{transition: chatstate.TransitionCancelRequiresAction, from: chatstate.StateA0, want: chatstate.StateR0},
		caseSpec{transition: chatstate.TransitionCancelRequiresAction, from: chatstate.StateA1, want: chatstate.StateR1, seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat {
			return seedAOrA1(t, f, 1, "seed_tool_a1_cancel", true)
		}},
		caseSpec{transition: chatstate.TransitionCancelRequiresAction, from: chatstate.StateA1P, want: chatstate.StateR1P},
	)
	for _, p := range [][2]chatstate.ExecutionState{{chatstate.StateR0, chatstate.StateA0}, {chatstate.StateR1, chatstate.StateA1}, {chatstate.StateR1P, chatstate.StateA1P}} {
		add(caseSpec{transition: chatstate.TransitionEnterRequiresAction, from: p[0], want: p[1], seed: seedForEnterRequiresAction, assert: func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, _ snapshotBaseline, _ transitionResult) {
			require.True(t, f.readChat(ctx, t, s.chatID).RequiresActionDeadlineAt.Valid)
		}})
	}

	// DeliverSteerMessages, FinishTurn, FinishInterruption, ReconcileInvalidState.
	add(
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR0, want: chatstate.StateR0},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1, want: chatstate.StateR1},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1, want: chatstate.StateR0, scenario: "steer_batch", seed: seedQueueWith(S, S), assert: assertQueueAndEdit(noRows, -1, 0, 1)},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1, want: chatstate.StateR1, scenario: "steer_jumps", seed: seedQueueWith(Q, S, Q), assert: assertQueueAndEdit(func(s seededChat) []int64 { return []int64{s.queuedMessageIDs[0], s.queuedMessageIDs[2]} }, -1, 1)},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1, want: chatstate.StateR1P, scenario: "edit_behind_head", seed: withEditingRow(seedQueueWith(S, Q), 1), assert: assertQueueAndEdit(tailRows, 1, 0)},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1P, want: chatstate.StateR1P},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1P, want: chatstate.StateR1P, scenario: "edit_steer_head", seed: seedSteerHeadUnderEdit},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1P, want: chatstate.StateR1P, scenario: "steer_edit_behind_head", seed: seedSteerEditBehindHead},
		caseSpec{transition: chatstate.TransitionDeliverSteerMessages, from: chatstate.StateR1, want: chatstate.StateR1, scenario: "reject_outstanding_tool_call",
			seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat {
				s := seedForEnterRequiresAction(t, f, chatstate.StateR0)
				sm := sendMessageWithBehavior(t, f, f.machine(s.chatID), "steer", S)
				s.queuedMessageIDs = []int64{sm.QueuedMessage.ID}
				return s
			},
			assertFailure: func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, err error) {
				require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
				assertNoMutationOrPublish(ctx, t, f, s.chatID, base)
			},
		},
		caseSpec{transition: chatstate.TransitionFinishTurn, from: chatstate.StateR0, want: chatstate.StateW},
		caseSpec{transition: chatstate.TransitionFinishTurn, from: chatstate.StateR1, want: chatstate.StateR0, assert: assertQueueAndEdit(noRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionFinishTurn, from: chatstate.StateR1, want: chatstate.StateR1, scenario: "multi", seed: multi, assert: assertQueueAndEdit(tailRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionFinishTurn, from: chatstate.StateR1, want: chatstate.StateR1, scenario: "steer_jumps", seed: seedQueueWith(Q, S, Q, S), assert: assertQueueAndEdit(func(s seededChat) []int64 { return []int64{s.queuedMessageIDs[0], s.queuedMessageIDs[2]} }, -1, 1, 3)},
		caseSpec{transition: chatstate.TransitionFinishTurn, from: chatstate.StateR1, want: chatstate.StateR1P, scenario: "edit_behind_head", seed: multiEdit1, assert: assertQueueAndEdit(tailRows, 1, 0)},
		caseSpec{transition: chatstate.TransitionFinishTurn, from: chatstate.StateR1P, want: chatstate.StateP, assert: assertQueueAndEdit(allRows, 0)},
		caseSpec{transition: chatstate.TransitionFinishTurn, from: chatstate.StateR1P, want: chatstate.StateP, scenario: "steer_edit_behind_head", seed: seedSteerEditBehindHead, assert: assertQueueAndEdit(allRows, 1)},

		caseSpec{transition: chatstate.TransitionFinishInterruption, from: chatstate.StateI0, want: chatstate.StateW},
		caseSpec{transition: chatstate.TransitionFinishInterruption, from: chatstate.StateI0, want: chatstate.StateI0, scenario: "reject_non_dynamic_outstanding_tool_call",
			seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat {
				ctx := testutil.Context(t, testutil.WaitShort)
				c := createTestChat(t, f)
				f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
					if _, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{assistantToolCallMessage(t, f.Model.ID, "non_dynamic_tool", "call_"+uuid.NewString())}}); err != nil {
						return err
					}
					if err := ownChat(ctx, tx, store, c.Chat.ID); err != nil {
						return err
					}
					_, err := tx.Interrupt(chatstate.InterruptInput{Reason: "seed"})
					return err
				})
				return seededChat{chatID: c.Chat.ID, exists: true}
			},
			assertFailure: func(ctx context.Context, t *testing.T, f *testFixture, s seededChat, base snapshotBaseline, err error) {
				require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
				assertNoMutationOrPublish(ctx, t, f, s.chatID, base)
			},
		},
		caseSpec{transition: chatstate.TransitionFinishInterruption, from: chatstate.StateI1, want: chatstate.StateR0, assert: assertQueueAndEdit(noRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionFinishInterruption, from: chatstate.StateI1, want: chatstate.StateR1, scenario: "multi", seed: multi, assert: assertQueueAndEdit(tailRows, -1, 0)},
		caseSpec{transition: chatstate.TransitionFinishInterruption, from: chatstate.StateI1, want: chatstate.StateR1, scenario: "steer_jumps", seed: seedQueueWith(Q, S, Q, S), assert: assertQueueAndEdit(func(s seededChat) []int64 { return []int64{s.queuedMessageIDs[0], s.queuedMessageIDs[2]} }, -1, 1, 3)},
		caseSpec{transition: chatstate.TransitionFinishInterruption, from: chatstate.StateI1, want: chatstate.StateR1P, scenario: "edit_behind_head", seed: multiEdit1, assert: assertQueueAndEdit(tailRows, 1, 0)},
		caseSpec{transition: chatstate.TransitionFinishInterruption, from: chatstate.StateI1P, want: chatstate.StateP, assert: assertQueueAndEdit(allRows, 0)},

		caseSpec{transition: chatstate.TransitionReconcileInvalidState, from: chatstate.StateInvalid, want: chatstate.StateE0},
		caseSpec{transition: chatstate.TransitionReconcileInvalidState, from: chatstate.StateInvalid, want: chatstate.StateE1, scenario: "with_queue", seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat {
			return seedInvalidWithQueue(t, f, false)
		}},
		caseSpec{transition: chatstate.TransitionReconcileInvalidState, from: chatstate.StateInvalid, want: chatstate.StateE1P, scenario: "with_blocked_queue", seed: func(t *testing.T, f *testFixture, _ chatstate.ExecutionState) seededChat {
			return seedInvalidWithQueue(t, f, true)
		}},
	)
	return cases
}

func TestTransitionMatrix_AllCombinations(t *testing.T) {
	t.Parallel()

	fixture := newTestFixture(t)
	cases := matrixCases()

	expectedPositive := map[caseKey]struct{}{}
	for _, from := range allExecutionStates {
		for _, tr := range allowedExecutionTransitionsFrom(from) {
			for _, to := range chatstate.AllowedExecutionTransitionOutputs(from, tr) {
				expectedPositive[caseKey{tr, from, to}] = struct{}{}
			}
		}
	}
	expectedDisallowed := map[disallowedCaseKey]struct{}{}
	for _, tr := range allExecutionTransitions {
		for _, from := range allExecutionStates {
			if chatstate.AllowedExecutionTransitionOutputs(from, tr) == nil {
				expectedDisallowed[disallowedCaseKey{tr, from}] = struct{}{}
			}
		}
	}

	seenFull := map[fullCaseKey]struct{}{}
	var mu sync.Mutex
	actualPositive := map[caseKey]struct{}{}
	actualDisallowed := map[disallowedCaseKey]struct{}{}

	t.Cleanup(func() {
		require.Equal(t, expectedPositive, actualPositive, "positive matrix coverage mismatch")
		require.Equal(t, expectedDisallowed, actualDisallowed, "disallowed matrix coverage mismatch")
	})

	for _, tc := range cases {
		require.NotContains(t, seenFull, tc.fullKey(), "duplicate case %s", tc.subtestName())
		seenFull[tc.fullKey()] = struct{}{}
		if tc.assertFailure == nil {
			require.Contains(t, expectedPositive, tc.key(), "unexpected positive case %s", tc.subtestName())
		}
		t.Run("positive/"+tc.subtestName(), func(t *testing.T) {
			t.Parallel()
			f := fixture.withFreshPub()
			ctx := testutil.Context(t, testutil.WaitShort)
			seeder := tc.seed
			if seeder == nil {
				seeder = seedState
			}
			applier := tc.apply
			if applier == nil {
				applier = applyDefault(tc.transition)
			}
			seeded := seeder(t, f, tc.from)
			if seeded.exists {
				require.Equal(t, tc.from, f.classify(ctx, t, seeded.chatID))
			}
			base := captureBaseline(ctx, t, f, seeded)
			var res transitionResult
			_, err := f.machine(seeded.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				return applier(t, f, tx, seeded, tc.from, &res)
			})
			if tc.assertFailure != nil {
				tc.assertFailure(ctx, t, f, seeded, base, err)
				return
			}
			require.NoError(t, err)
			assertSnapshotBumpedOnce(ctx, t, f, seeded.chatID, base)
			require.Equal(t, tc.want, f.classify(ctx, t, seeded.chatID))
			if tc.assert != nil {
				tc.assert(ctx, t, f, seeded, base, res)
			}
			mu.Lock()
			actualPositive[tc.key()] = struct{}{}
			mu.Unlock()
		})
	}

	for dk := range expectedDisallowed {
		t.Run(fmt.Sprintf("disallowed/%s/%s", dk.tr, dk.from), func(t *testing.T) {
			t.Parallel()
			f := fixture.withFreshPub()
			ctx := testutil.Context(t, testutil.WaitShort)
			seeded := seedState(t, f, dk.from)
			if seeded.exists {
				require.Equal(t, dk.from, f.classify(ctx, t, seeded.chatID))
			}
			base := captureBaseline(ctx, t, f, seeded)
			var res transitionResult
			_, err := f.machine(seeded.chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
				return applyDefault(dk.tr)(t, f, tx, seeded, dk.from, &res)
			})
			wantErr := chatstate.ErrTransitionNotAllowed
			switch {
			case dk.from == chatstate.StateN:
				wantErr = chatstate.ErrChatNotFound
			case dk.from == chatstate.StateInvalid && dk.tr != chatstate.TransitionReconcileInvalidState:
				wantErr = chatstate.ErrInvalidState
			case (dk.tr == chatstate.TransitionDeleteQueuedMessage || dk.tr == chatstate.TransitionSteerQueuedMessage || dk.tr == chatstate.TransitionEditQueuedMessage) && len(seeded.queuedMessageIDs) == 0:
				wantErr = chatstate.ErrQueuedMessageNotFound
			}
			require.ErrorIs(t, err, wantErr)
			assertNoMutationOrPublish(ctx, t, f, seeded.chatID, base)
			mu.Lock()
			actualDisallowed[dk] = struct{}{}
			mu.Unlock()
		})
	}
}
