package chatstate_test

import (
	"cmp"
	"context"
	"database/sql"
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
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type testFixture struct {
	DB    database.Store
	SQLDB *sql.DB
	Pub   *recordingPubsub
	User  database.User
	Org   database.Organization
	Model database.ChatModelConfig
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "openai", BaseUrl: "http://example.invalid"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{OrganizationID: org.ID, IsDefault: true})
	return &testFixture{DB: db, SQLDB: sqlDB, Pub: newRecordingPubsub(), User: user, Org: org, Model: model}
}

func (f *testFixture) machine(chatID uuid.UUID) *chatstate.ChatMachine {
	return chatstate.NewChatMachine(f.DB, f.Pub, chatID)
}

func (f *testFixture) mustUpdate(ctx context.Context, t *testing.T, chatID uuid.UUID, fn func(*chatstate.Tx, database.Store, *chatstate.ChatSnapshot) error) database.Chat {
	t.Helper()
	chat, err := f.machine(chatID).Update(ctx, fn)
	require.NoError(t, err)
	return chat
}

func (f *testFixture) readChat(ctx context.Context, t *testing.T, chatID uuid.UUID) database.Chat {
	t.Helper()
	chat, err := f.DB.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return chat
}

func (f *testFixture) classify(ctx context.Context, t *testing.T, chatID uuid.UUID) chatstate.ExecutionState {
	t.Helper()
	chat := f.readChat(ctx, t, chatID)
	queue, err := chatstate.LoadQueueState(ctx, f.DB, chatID)
	require.NoError(t, err)
	return chatstate.ClassifyExecutionState(chat, queue, true)
}

type recordingPubsub struct {
	mu       sync.Mutex
	channels []string
	payloads [][]byte
}

func newRecordingPubsub() *recordingPubsub { return &recordingPubsub{} }

func (r *recordingPubsub) Publish(channel string, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.channels = append(r.channels, channel)
	r.payloads = append(r.payloads, slices.Clone(payload))
	return nil
}

func (r *recordingPubsub) indices(channel string) []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	var idx []int
	for i, c := range r.channels {
		if c == channel {
			idx = append(idx, i)
		}
	}
	return idx
}

func (r *recordingPubsub) ownershipPublishCount() int {
	return len(r.indices(coderdpubsub.ChatStateOwnershipChannel))
}

func (r *recordingPubsub) hasOwnership() bool { return r.ownershipPublishCount() > 0 }

func (r *recordingPubsub) expectChatUpdate(t *testing.T, chatID uuid.UUID, wantSnapshot int64) {
	t.Helper()
	idx := r.indices(coderdpubsub.ChatStateUpdateChannel(chatID))
	require.NotEmpty(t, idx, "no chat:update for %s", chatID)
	var msg coderdpubsub.ChatStateUpdateMessage
	require.NoError(t, json.Unmarshal(r.payloads[idx[len(idx)-1]], &msg))
	require.Equal(t, wantSnapshot, msg.SnapshotVersion)
}

func mustMarshalParts(t *testing.T, parts []codersdk.ChatMessagePart) pqtype.NullRawMessage {
	t.Helper()
	raw, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	return raw
}

func userMessageContent(t *testing.T, text string) []byte {
	t.Helper()
	return mustMarshalParts(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}).RawMessage
}

func userTextMessage(text string, createdBy, modelConfigID uuid.UUID) chatstate.Message {
	raw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	if err != nil {
		panic(err)
	}
	return chatstate.Message{
		Role:           database.ChatMessageRoleUser,
		Content:        raw,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		CreatedBy:      uuid.NullUUID{UUID: createdBy, Valid: true},
		ModelConfigID:  uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

func chatMessage(t *testing.T, modelID uuid.UUID, role database.ChatMessageRole, parts ...codersdk.ChatMessagePart) chatstate.Message {
	t.Helper()
	return chatstate.Message{
		Role:           role,
		Content:        mustMarshalParts(t, parts),
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		ModelConfigID:  uuid.NullUUID{UUID: modelID, Valid: true},
	}
}

func assistantToolCallMessage(t *testing.T, modelID uuid.UUID, toolName, callID string) chatstate.Message {
	t.Helper()
	return chatMessage(t, modelID, database.ChatMessageRoleAssistant,
		codersdk.ChatMessageToolCall(callID, toolName, json.RawMessage(`{"x":1}`)))
}

func mixedAssistantToolCallMessage(t *testing.T, modelID uuid.UUID, dynamicTool, dynCallID, nonDynCallID string) chatstate.Message {
	t.Helper()
	return chatMessage(t, modelID, database.ChatMessageRoleAssistant,
		codersdk.ChatMessageToolCall(dynCallID, dynamicTool, json.RawMessage(`{"x":1}`)),
		codersdk.ChatMessageToolCall(nonDynCallID, "non_dynamic_tool", json.RawMessage(`{"y":2}`)))
}

func dynamicToolJSON(name string) []byte {
	raw, err := json.Marshal([]codersdk.DynamicTool{{
		Name: name, Description: "test dynamic tool", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}})
	if err != nil {
		panic(err)
	}
	return raw
}

func createTestChat(t *testing.T, f *testFixture) chatstate.CreateChatResult {
	t.Helper()
	return createTestChatWithDynamicTools(t, f, "")
}

func createTestChatWithDynamicTools(t *testing.T, f *testFixture, toolName string) chatstate.CreateChatResult {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	in := chatstate.CreateChatInput{
		OrganizationID:    f.Org.ID,
		OwnerID:           f.User.ID,
		LastModelConfigID: f.Model.ID,
		Title:             "test",
		ClientType:        database.ChatClientTypeApi,
		InitialStatus:     database.ChatStatusRunning,
		InitialMessages:   []chatstate.Message{userTextMessage("hello", f.User.ID, f.Model.ID)},
	}
	if toolName != "" {
		in.DynamicTools = pqtype.NullRawMessage{RawMessage: dynamicToolJSON(toolName), Valid: true}
	}
	res, err := chatstate.CreateChat(ctx, f.DB, f.Pub, in)
	require.NoError(t, err)
	return res
}

func ownChat(ctx context.Context, tx *chatstate.Tx, store database.Store, chatID uuid.UUID) error {
	chat, err := store.GetChatByID(ctx, chatID)
	if err != nil || chat.WorkerID.Valid {
		return err
	}
	_, err = tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
	return err
}

func sendMessageWithBehavior(t *testing.T, f *testFixture, m *chatstate.ChatMachine, body string, behavior chatstate.BusyBehavior) chatstate.SendMessageResult {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	var send chatstate.SendMessageResult
	_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		var err error
		send, err = tx.SendMessage(chatstate.SendMessageInput{
			Message:      userTextMessage(body, f.User.ID, f.Model.ID),
			BusyBehavior: behavior,
			MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
		})
		return err
	})
	require.NoError(t, err)
	return send
}

func sendQueuedMessage(t *testing.T, f *testFixture, m *chatstate.ChatMachine, body string) chatstate.SendMessageResult {
	t.Helper()
	return sendMessageWithBehavior(t, f, m, body, chatstate.BusyBehaviorQueue)
}

func sendInterruptMessage(t *testing.T, f *testFixture, m *chatstate.ChatMachine, chatID uuid.UUID, body string) chatstate.SendMessageResult {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	var send chatstate.SendMessageResult
	_, err := m.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		if err := ownChat(ctx, tx, store, chatID); err != nil {
			return err
		}
		if _, err := tx.Interrupt(chatstate.InterruptInput{Reason: "seed"}); err != nil {
			return err
		}
		var err error
		send, err = tx.SendMessage(chatstate.SendMessageInput{
			Message:      userTextMessage(body, f.User.ID, f.Model.ID),
			BusyBehavior: chatstate.BusyBehaviorSteer,
			MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
		})
		return err
	})
	require.NoError(t, err)
	return send
}

func queuedRowsByPosition(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID) []database.ChatQueuedMessage {
	t.Helper()
	rows, err := f.DB.GetChatQueuedMessages(ctx, chatID)
	require.NoError(t, err)
	slices.SortFunc(rows, func(a, b database.ChatQueuedMessage) int {
		return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(a.ID, b.ID))
	})
	return rows
}

func queuedIDsByPosition(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID) []int64 {
	t.Helper()
	rows := queuedRowsByPosition(ctx, t, f, chatID)
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}

func historyMessageIDs(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID) []int64 {
	t.Helper()
	msgs, err := f.DB.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chatID})
	require.NoError(t, err)
	out := make([]int64, len(msgs))
	for i, m := range msgs {
		out[i] = m.ID
	}
	return out
}

func activeHistoryIDs(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID) []int64 {
	return historyMessageIDs(ctx, t, f, chatID)
}

func firstUserMessageID(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID) int64 {
	t.Helper()
	msgs, err := f.DB.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chatID})
	require.NoError(t, err)
	for _, m := range msgs {
		if m.Role == database.ChatMessageRoleUser {
			return m.ID
		}
	}
	t.Fatalf("no user message in chat %s", chatID)
	return 0
}

func requireChatMessageByID(ctx context.Context, t *testing.T, f *testFixture, id int64) database.ChatMessage {
	t.Helper()
	msg, err := f.DB.GetChatMessageByID(ctx, id)
	require.NoError(t, err)
	return msg
}

func requireQueuedMessageByID(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID, id int64) database.ChatQueuedMessage {
	t.Helper()
	for _, r := range queuedRowsByPosition(ctx, t, f, chatID) {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("queued message %d not found", id)
	return database.ChatQueuedMessage{}
}

func requireQueuedMessageDeleted(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID, id int64) {
	t.Helper()
	for _, r := range queuedRowsByPosition(ctx, t, f, chatID) {
		require.NotEqual(t, id, r.ID, "queued message %d still exists", id)
	}
}

func requireQueuedMessageLink(t *testing.T, msg database.ChatMessage, queuedID int64) {
	t.Helper()
	require.True(t, msg.QueuedMessageID.Valid)
	require.Equal(t, queuedID, msg.QueuedMessageID.Int64)
}

func assertChatMessageText(t *testing.T, msg database.ChatMessage, want string) {
	t.Helper()
	parts, err := chatprompt.ParseContent(msg)
	require.NoError(t, err)
	require.Len(t, parts, 1)
	require.Equal(t, codersdk.ChatMessagePartTypeText, parts[0].Type)
	require.Equal(t, want, parts[0].Text)
}

func assertToolResult(t *testing.T, msg database.ChatMessage, wantCallID string, wantErr bool, wantResultJSON string) {
	t.Helper()
	require.Equal(t, database.ChatMessageRoleTool, msg.Role)
	parts, err := chatprompt.ParseContent(msg)
	require.NoError(t, err)
	var found bool
	for _, p := range parts {
		if p.Type == codersdk.ChatMessagePartTypeToolResult && p.ToolCallID == wantCallID {
			require.Equal(t, wantErr, p.IsError)
			if wantResultJSON != "" {
				require.JSONEq(t, wantResultJSON, string(p.Result))
			}
			found = true
		}
	}
	require.True(t, found, "tool result %q not found", wantCallID)
}

type seededChat struct {
	chatID               uuid.UUID
	exists               bool
	initialUserMessageID int64
	queuedMessageIDs     []int64
	queuedMessageBodies  []string
	editingQueuedID      int64
	pendingToolCallID    string
	nonDynamicToolCallID string
}

var readyHeadOf = map[chatstate.ExecutionState]chatstate.ExecutionState{
	chatstate.StateE1P: chatstate.StateE1,
	chatstate.StateR1P: chatstate.StateR1,
	chatstate.StateI1P: chatstate.StateI1,
	chatstate.StateA1P: chatstate.StateA1,
}

func finishErrorInput() chatstate.FinishErrorInput {
	return chatstate.FinishErrorInput{
		LastError: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"message":"boom"}`), Valid: true},
	}
}

func beginQueuedMessageEdit(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID, id int64) {
	t.Helper()
	f.mustUpdate(ctx, t, chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.EditQueuedMessage(chatstate.EditQueuedMessageInput{QueuedMessageID: id, Editing: new(true)})
		return err
	})
}

func assertQueueEditMarkers(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID, wantEditingID int64) {
	t.Helper()
	for _, row := range queuedRowsByPosition(ctx, t, f, chatID) {
		require.Equal(t, wantEditingID != 0 && row.ID == wantEditingID, row.EditingSince.Valid, "row %d editing marker", row.ID)
	}
}

func seedAOrA1(t *testing.T, f *testFixture, queuedExtras int, namePrefix string, mixed bool) seededChat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	callID, nonDynID := "call_"+uuid.NewString(), ""
	created := createTestChatWithDynamicTools(t, f, namePrefix)
	msg := assistantToolCallMessage(t, f.Model.ID, namePrefix, callID)
	if mixed {
		nonDynID = "call_nondyn_" + uuid.NewString()
		msg = mixedAssistantToolCallMessage(t, f.Model.ID, namePrefix, callID, nonDynID)
	}
	f.mustUpdate(ctx, t, created.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{msg}}); err != nil {
			return err
		}
		_, err := tx.EnterRequiresAction(chatstate.EnterRequiresActionInput{})
		return err
	})
	m := f.machine(created.Chat.ID)
	var qIDs []int64
	var qBodies []string
	for i := range queuedExtras {
		body := fmt.Sprintf("queued-%s-%d", namePrefix, i)
		sm := sendQueuedMessage(t, f, m, body)
		qIDs = append(qIDs, sm.QueuedMessage.ID)
		qBodies = append(qBodies, body)
	}
	return seededChat{
		chatID:               created.Chat.ID,
		exists:               true,
		initialUserMessageID: firstUserMessageID(ctx, t, f, created.Chat.ID),
		queuedMessageIDs:     qIDs,
		queuedMessageBodies:  qBodies,
		pendingToolCallID:    callID,
		nonDynamicToolCallID: nonDynID,
	}
}

func seedQueue(t *testing.T, f *testFixture, state chatstate.ExecutionState, behaviors ...chatstate.BusyBehavior) seededChat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	var seeded seededChat
	switch state {
	case chatstate.StateA1, chatstate.StateA1P:
		seeded = seedAOrA1(t, f, 0, "seed_tool_q", false)
	default:
		created := createTestChat(t, f)
		seeded = seededChat{chatID: created.Chat.ID, exists: true, initialUserMessageID: firstUserMessageID(ctx, t, f, created.Chat.ID)}
	}
	m := f.machine(seeded.chatID)
	for i, bb := range behaviors {
		body := fmt.Sprintf("queued-%s-%d", state, i)
		sm := sendMessageWithBehavior(t, f, m, body, bb)
		seeded.queuedMessageIDs = append(seeded.queuedMessageIDs, sm.QueuedMessage.ID)
		seeded.queuedMessageBodies = append(seeded.queuedMessageBodies, body)
	}
	switch state {
	case chatstate.StateE1, chatstate.StateE1P, chatstate.StateXE1, chatstate.StateXE1P:
		f.mustUpdate(ctx, t, seeded.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.FinishError(finishErrorInput())
			return err
		})
	case chatstate.StateI1, chatstate.StateI1P:
		f.mustUpdate(ctx, t, seeded.chatID, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
			if err := ownChat(ctx, tx, store, seeded.chatID); err != nil {
				return err
			}
			_, err := tx.Interrupt(chatstate.InterruptInput{Reason: "seed"})
			return err
		})
	}
	if state == chatstate.StateE1P || state == chatstate.StateR1P || state == chatstate.StateI1P || state == chatstate.StateA1P || state == chatstate.StateXE1P {
		beginQueuedMessageEdit(ctx, t, f, seeded.chatID, seeded.queuedMessageIDs[0])
		seeded.editingQueuedID = seeded.queuedMessageIDs[0]
	}
	if state == chatstate.StateXE1 || state == chatstate.StateXE1P {
		f.mustUpdate(ctx, t, seeded.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.SetArchived(chatstate.SetArchivedInput{Archived: true})
			return err
		})
	}
	return seeded
}

func seedBlockedHead(t *testing.T, f *testFixture, readyState chatstate.ExecutionState, extra int) seededChat {
	t.Helper()
	behaviors := make([]chatstate.BusyBehavior, 1+extra)
	for i := range behaviors {
		behaviors[i] = chatstate.BusyBehaviorQueue
	}
	blocked := map[chatstate.ExecutionState]chatstate.ExecutionState{
		chatstate.StateE1: chatstate.StateE1P, chatstate.StateR1: chatstate.StateR1P,
		chatstate.StateI1: chatstate.StateI1P, chatstate.StateA1: chatstate.StateA1P,
	}[readyState]
	return seedQueue(t, f, blocked, behaviors...)
}

func pauseSeeded(t *testing.T, f *testFixture, seeded seededChat) seededChat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	f.mustUpdate(ctx, t, seeded.chatID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	return seeded
}

func seedPaused(t *testing.T, f *testFixture, extra int) seededChat {
	t.Helper()
	return pauseSeeded(t, f, seedBlockedHead(t, f, chatstate.StateR1, extra))
}

func seedState(t *testing.T, f *testFixture, state chatstate.ExecutionState) seededChat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	switch state {
	case chatstate.StateN:
		return seededChat{chatID: uuid.New(), exists: false}
	case chatstate.StateP:
		return seedPaused(t, f, 0)
	case chatstate.StateR0:
		c := createTestChat(t, f)
		return seededChat{chatID: c.Chat.ID, exists: true, initialUserMessageID: firstUserMessageID(ctx, t, f, c.Chat.ID)}
	case chatstate.StateW, chatstate.StateXW:
		c := createTestChat(t, f)
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			if _, err := tx.FinishTurn(chatstate.FinishTurnInput{}); err != nil {
				return err
			}
			if state == chatstate.StateXW {
				_, err := tx.SetArchived(chatstate.SetArchivedInput{Archived: true})
				return err
			}
			return nil
		})
		return seededChat{chatID: c.Chat.ID, exists: true, initialUserMessageID: firstUserMessageID(ctx, t, f, c.Chat.ID)}
	case chatstate.StateE0, chatstate.StateXE0:
		c := createTestChat(t, f)
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			if _, err := tx.FinishError(finishErrorInput()); err != nil {
				return err
			}
			if state == chatstate.StateXE0 {
				_, err := tx.SetArchived(chatstate.SetArchivedInput{Archived: true})
				return err
			}
			return nil
		})
		return seededChat{chatID: c.Chat.ID, exists: true, initialUserMessageID: firstUserMessageID(ctx, t, f, c.Chat.ID)}
	case chatstate.StateI0:
		c := createTestChat(t, f)
		f.mustUpdate(ctx, t, c.Chat.ID, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
			if err := ownChat(ctx, tx, store, c.Chat.ID); err != nil {
				return err
			}
			_, err := tx.Interrupt(chatstate.InterruptInput{Reason: "seed"})
			return err
		})
		return seededChat{chatID: c.Chat.ID, exists: true, initialUserMessageID: firstUserMessageID(ctx, t, f, c.Chat.ID)}
	case chatstate.StateA0:
		return seedAOrA1(t, f, 0, "seed_tool_a0", false)
	case chatstate.StateE1, chatstate.StateR1, chatstate.StateI1, chatstate.StateA1,
		chatstate.StateE1P, chatstate.StateR1P, chatstate.StateI1P, chatstate.StateA1P,
		chatstate.StateXE1, chatstate.StateXE1P:
		return seedQueue(t, f, state, chatstate.BusyBehaviorQueue)
	case chatstate.StateInvalid:
		c := createTestChat(t, f)
		_, err := f.DB.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
			ID: c.Chat.ID, Status: database.ChatStatusRunning, Archived: true,
			WorkerID: c.Chat.WorkerID, RunnerID: c.Chat.RunnerID, LastError: c.Chat.LastError,
			RequiresActionDeadlineAt: c.Chat.RequiresActionDeadlineAt,
		})
		require.NoError(t, err)
		return seededChat{chatID: c.Chat.ID, exists: true, initialUserMessageID: firstUserMessageID(ctx, t, f, c.Chat.ID)}
	}
	t.Fatalf("seedState: unsupported %s", state)
	return seededChat{}
}

func seedStateMultiQueued(t *testing.T, f *testFixture, state chatstate.ExecutionState) seededChat {
	t.Helper()
	return seedQueue(t, f, state, chatstate.BusyBehaviorQueue, chatstate.BusyBehaviorQueue)
}

func seedInvalidWithQueue(t *testing.T, f *testFixture, blocked bool) seededChat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	st := chatstate.StateR1
	if blocked {
		st = chatstate.StateR1P
	}
	seeded := seedState(t, f, st)
	c := f.readChat(ctx, t, seeded.chatID)
	_, err := f.DB.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
		ID: c.ID, Status: database.ChatStatusRunning, Archived: true,
		WorkerID: c.WorkerID, RunnerID: c.RunnerID, LastError: c.LastError, RequiresActionDeadlineAt: c.RequiresActionDeadlineAt,
	})
	require.NoError(t, err)
	return seeded
}

func seedForEnterRequiresAction(t *testing.T, f *testFixture, state chatstate.ExecutionState) seededChat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	toolName, callID := "enter_req_tool", "call_"+uuid.NewString()
	created := createTestChatWithDynamicTools(t, f, toolName)
	f.mustUpdate(ctx, t, created.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{assistantToolCallMessage(t, f.Model.ID, toolName, callID)}})
		return err
	})
	seeded := seededChat{chatID: created.Chat.ID, exists: true, initialUserMessageID: firstUserMessageID(ctx, t, f, created.Chat.ID), pendingToolCallID: callID}
	if state == chatstate.StateR1 || state == chatstate.StateR1P {
		sm := sendQueuedMessage(t, f, f.machine(created.Chat.ID), "queued")
		seeded.queuedMessageIDs = []int64{sm.QueuedMessage.ID}
		seeded.queuedMessageBodies = []string{"queued"}
		if state == chatstate.StateR1P {
			beginQueuedMessageEdit(ctx, t, f, created.Chat.ID, sm.QueuedMessage.ID)
			seeded.editingQueuedID = sm.QueuedMessage.ID
		}
	}
	return seeded
}

type snapshotBaseline struct {
	exists            bool
	chat              database.Chat
	queueIDs          []int64
	historyIDs        []int64
	publishedCount    int
	ownershipPubCount int
}

func captureBaseline(ctx context.Context, t *testing.T, f *testFixture, seeded seededChat) snapshotBaseline {
	t.Helper()
	base := snapshotBaseline{exists: seeded.exists, publishedCount: len(f.Pub.channels), ownershipPubCount: f.Pub.ownershipPublishCount()}
	if !seeded.exists {
		return base
	}
	base.chat = f.readChat(ctx, t, seeded.chatID)
	base.queueIDs = queuedIDsByPosition(ctx, t, f, seeded.chatID)
	base.historyIDs = historyMessageIDs(ctx, t, f, seeded.chatID)
	return base
}

func assertSnapshotBumpedOnce(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID, base snapshotBaseline) {
	t.Helper()
	after := f.readChat(ctx, t, chatID)
	require.Equal(t, base.chat.SnapshotVersion+1, after.SnapshotVersion)
	f.Pub.expectChatUpdate(t, chatID, after.SnapshotVersion)
}

func assertNoMutationOrPublish(ctx context.Context, t *testing.T, f *testFixture, chatID uuid.UUID, base snapshotBaseline) {
	t.Helper()
	require.Equal(t, base.publishedCount, len(f.Pub.channels))
	if !base.exists {
		_, err := f.DB.GetChatByID(ctx, chatID)
		require.ErrorIs(t, err, sql.ErrNoRows)
		return
	}
	after := f.readChat(ctx, t, chatID)
	require.Equal(t, base.chat.SnapshotVersion, after.SnapshotVersion)
	require.Equal(t, base.chat.Status, after.Status)
	require.Equal(t, base.chat.Archived, after.Archived)
	require.Equal(t, base.chat.HistoryVersion, after.HistoryVersion)
	require.Equal(t, base.chat.QueueVersion, after.QueueVersion)
	require.Equal(t, base.chat.LastError, after.LastError)
	require.Equal(t, base.queueIDs, queuedIDsByPosition(ctx, t, f, chatID))
	require.Equal(t, base.historyIDs, historyMessageIDs(ctx, t, f, chatID))
}

var allExecutionStates = []chatstate.ExecutionState{
	chatstate.StateN, chatstate.StateW, chatstate.StateXW,
	chatstate.StateE0, chatstate.StateE1, chatstate.StateE1P,
	chatstate.StateXE0, chatstate.StateXE1, chatstate.StateXE1P,
	chatstate.StateP,
	chatstate.StateR0, chatstate.StateR1, chatstate.StateR1P,
	chatstate.StateI0, chatstate.StateI1, chatstate.StateI1P,
	chatstate.StateA0, chatstate.StateA1, chatstate.StateA1P,
	chatstate.StateInvalid,
}

var allExecutionTransitions = []chatstate.Transition{
	chatstate.TransitionSetArchived, chatstate.TransitionSetProject, chatstate.TransitionSendMessage,
	chatstate.TransitionEditMessage, chatstate.TransitionEditQueuedMessage, chatstate.TransitionDeleteQueuedMessage,
	chatstate.TransitionSteerQueuedMessage, chatstate.TransitionRequestCompaction, chatstate.TransitionClearContext,
	chatstate.TransitionInterrupt, chatstate.TransitionCompleteRequiresAction, chatstate.TransitionCancelRequiresAction,
	chatstate.TransitionRecordGenerationAttempt, chatstate.TransitionRecordRetryState, chatstate.TransitionDeliverSteerMessages,
	chatstate.TransitionCommitStep, chatstate.TransitionEnterRequiresAction, chatstate.TransitionFinishInterruption,
	chatstate.TransitionFinishTurn, chatstate.TransitionFinishError, chatstate.TransitionReconcileInvalidState,
}

func allowedExecutionTransitionsFrom(from chatstate.ExecutionState) []chatstate.Transition {
	var out []chatstate.Transition
	for _, tr := range allExecutionTransitions {
		if chatstate.AllowedExecutionTransitionOutputs(from, tr) != nil {
			out = append(out, tr)
		}
	}
	return out
}

func allowedInputStates(tr chatstate.Transition) []chatstate.ExecutionState {
	var out []chatstate.ExecutionState
	for _, s := range allExecutionStates {
		if chatstate.AllowedExecutionTransitionOutputs(s, tr) != nil {
			out = append(out, s)
		}
	}
	return out
}
