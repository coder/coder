package chatd_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agenttest"
	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/coderd/workspacestats"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/provisioner/echo"
	proto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type passiveEnv struct {
	ctx    context.Context
	db     database.Store
	ps     dbpubsub.Pubsub
	server *chatd.Server
	user   database.User
	org    database.Organization
	model  database.ChatModelConfig
}

func newPassiveEnv(t *testing.T, opts ...func(*chatd.Config)) *passiveEnv {
	t.Helper()
	db, ps := dbtestutil.NewDB(t)
	user, org, model := seedChatDependencies(t, db)
	return &passiveEnv{
		ctx: t.Context(), db: db, ps: ps,
		server: newTestServer(t, db, ps, uuid.New(), opts...),
		user:   user, org: org, model: model,
	}
}

func (e *passiveEnv) createChat(t *testing.T, title, text string, mut ...func(*chatd.CreateOptions)) database.Chat {
	t.Helper()
	opts := chatd.CreateOptions{OrganizationID: e.org.ID, OwnerID: e.user.ID, Title: title, ModelConfigID: e.model.ID}
	if text != "" {
		opts.InitialUserContent = []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}
	}
	for _, fn := range mut {
		fn(&opts)
	}
	chat, err := e.server.CreateChat(e.ctx, opts)
	require.NoError(t, err)
	return chat
}

func (e *passiveEnv) insertFile(t *testing.T, name string) database.InsertChatFileRow {
	t.Helper()
	f, err := e.db.InsertChatFile(e.ctx, database.InsertChatFileParams{
		OwnerID: e.user.ID, OrganizationID: e.org.ID, Name: name, Mimetype: "image/png", Data: []byte("png-bytes"),
	})
	require.NoError(t, err)
	return f
}

func (e *passiveEnv) insertMsg(t *testing.T, chatID uuid.UUID, role database.ChatMessageRole, text string) database.ChatMessage {
	t.Helper()
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	seed := database.ChatMessage{
		ChatID: chatID, Role: role, Content: content, ContentVersion: chatprompt.CurrentContentVersion,
		ModelConfigID: uuid.NullUUID{UUID: e.model.ID, Valid: true},
	}
	if role == database.ChatMessageRoleUser {
		seed.CreatedBy = uuid.NullUUID{UUID: e.user.ID, Valid: true}
	}
	return dbgen.ChatMessage(t, e.db, seed)
}

func waitForRequiresAction(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, toolName string) (database.Chat, string) {
	t.Helper()
	var c database.Chat
	require.Eventually(t, func() bool {
		got, err := db.GetChatByID(ctx, chatID)
		if err != nil {
			return false
		}
		c = got
		return got.Status == database.ChatStatusRequiresAction || got.Status == database.ChatStatusError
	}, testutil.WaitLong, testutil.IntervalFast)
	require.Equal(t, database.ChatStatusRequiresAction, c.Status, "last_error=%q", chatLastErrorMessage(c.LastError))
	return c, requireToolCallPart(t, chatToolParts(ctx, t, db, chatID), toolName).ToolCallID
}

func anthropicInterruptURL(t *testing.T, msgID string, started chan struct{}, blocks []chattest.AnthropicChunk, followUp string) (string, *atomic.Int32) {
	t.Helper()
	var reqCount atomic.Int32
	var once sync.Once
	url := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
		if !req.Stream {
			return chattest.AnthropicNonStreamingResponse("title")
		}
		if reqCount.Add(1) == 1 {
			ch := make(chan chattest.AnthropicChunk, len(blocks)+1)
			go func() {
				defer close(ch)
				ch <- chattest.AnthropicChunk{Type: "message_start", Message: chattest.AnthropicChunkMessage{ID: msgID, Type: "message", Role: "assistant", Model: "claude-3-opus-20240229"}}
				for _, b := range blocks {
					ch <- b
				}
				once.Do(func() { close(started) })
				<-req.Context().Done()
			}()
			return chattest.AnthropicResponse{StreamingChunks: ch}
		}
		return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks(followUp)...)
	})
	return url, &reqCount
}

func TestArchiveAndArchivedMutations(t *testing.T) {
	t.Parallel()
	env := newPassiveEnv(t)

	for _, tc := range []struct {
		name, act                                    string
		childArchived, parentArchived, wantUnarchive bool
	}{
		{name: "ArchiveActiveChild"},
		{name: "ArchiveArchivedChild", childArchived: true},
		{name: "UnarchiveActiveChild", wantUnarchive: true},
		{name: "UnarchiveArchivedChild", childArchived: true, wantUnarchive: true},
		{name: "UnarchiveChildOfArchivedParent", childArchived: true, parentArchived: true, wantUnarchive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parent := dbgen.Chat(t, env.db, database.Chat{OrganizationID: env.org.ID, OwnerID: env.user.ID, LastModelConfigID: env.model.ID})
			child := dbgen.Chat(t, env.db, database.Chat{
				OrganizationID: env.org.ID, OwnerID: env.user.ID, LastModelConfigID: env.model.ID,
				ParentChatID: uuid.NullUUID{UUID: parent.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: parent.ID, Valid: true},
			})
			if tc.childArchived {
				_, err := env.db.ArchiveChatByID(env.ctx, child.ID)
				require.NoError(t, err)
			}
			if tc.parentArchived {
				_, err := env.db.ArchiveChatByID(env.ctx, parent.ID)
				require.NoError(t, err)
			}
			child, err := env.db.GetChatByID(env.ctx, child.ID)
			require.NoError(t, err)
			if tc.wantUnarchive {
				err = env.server.UnarchiveChat(env.ctx, child)
			} else {
				err = env.server.ArchiveChat(env.ctx, child)
			}
			require.ErrorIs(t, err, chatd.ErrArchiveRequiresRootChat)
			cAfter, err := env.db.GetChatByID(env.ctx, child.ID)
			require.NoError(t, err)
			require.Equal(t, tc.childArchived, cAfter.Archived)
			pAfter, err := env.db.GetChatByID(env.ctx, parent.ID)
			require.NoError(t, err)
			require.Equal(t, tc.parentArchived, pAfter.Archived)
		})
	}

	t.Run("ArchivedChatRejectsMutations", func(t *testing.T) {
		t.Parallel()
		chat := dbgen.Chat(t, env.db, database.Chat{OrganizationID: env.org.ID, OwnerID: env.user.ID, LastModelConfigID: env.model.ID})
		msg := env.insertMsg(t, chat.ID, database.ChatMessageRoleUser, "before archive")
		_, err := env.db.ArchiveChatByID(env.ctx, chat.ID)
		require.NoError(t, err)
		chat, err = env.db.GetChatByID(env.ctx, chat.ID)
		require.NoError(t, err)
		parts := []codersdk.ChatMessagePart{codersdk.ChatMessageText("after archive")}

		_, err = env.server.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: chat.ID, Content: parts})
		require.ErrorIs(t, err, chatd.ErrChatArchived)
		_, err = env.server.EditMessage(env.ctx, chatd.EditMessageOptions{ChatID: chat.ID, EditedMessageID: msg.ID, Content: parts})
		require.ErrorIs(t, err, chatd.ErrChatArchived)
		err = env.server.PromoteQueued(env.ctx, chatd.PromoteQueuedOptions{ChatID: chat.ID, QueuedMessageID: 1})
		require.ErrorIs(t, err, chatd.ErrChatArchived)
		require.ErrorIs(t, env.server.SubmitToolResults(env.ctx, chatd.SubmitToolResultsOptions{ChatID: chat.ID, UserID: env.user.ID}), chatd.ErrChatArchived)
		_, err = env.server.CompactChat(env.ctx, chat)
		require.ErrorIs(t, err, chatd.ErrChatArchived)
		_, err = env.server.ClearChat(env.ctx, chat)
		require.ErrorIs(t, err, chatd.ErrChatArchived)
	})
}

func TestPassiveChatLifecycle(t *testing.T) {
	t.Parallel()
	env := newPassiveEnv(t)

	t.Run("HeartbeatsRequireOwnership", func(t *testing.T) {
		t.Parallel()
		chat := env.createChat(t, "heartbeat-ownership", "hello")
		workerID := uuid.New()
		now := time.Now().UTC()
		_, err := env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{
			ID: chat.ID, Status: database.ChatStatusRunning,
			WorkerID:  uuid.NullUUID{UUID: workerID, Valid: true},
			StartedAt: sql.NullTime{Time: now, Valid: true}, HeartbeatAt: sql.NullTime{Time: now, Valid: true},
		})
		require.NoError(t, err)
		ids, err := env.db.UpdateChatHeartbeats(env.ctx, database.UpdateChatHeartbeatsParams{IDs: []uuid.UUID{chat.ID}, WorkerID: uuid.New()})
		require.NoError(t, err)
		require.Empty(t, ids)
		ids, err = env.db.UpdateChatHeartbeats(env.ctx, database.UpdateChatHeartbeatsParams{IDs: []uuid.UUID{chat.ID}, WorkerID: workerID})
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{chat.ID}, ids)
	})

	t.Run("QueueWhenBusyAndRejectInvalidModel", func(t *testing.T) {
		t.Parallel()
		chat := env.createChat(t, "queue-when-busy", "hello")
		w, now := uuid.New(), time.Now().UTC()
		_, err := env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{
			ID: chat.ID, Status: database.ChatStatusRunning, WorkerID: uuid.NullUUID{UUID: w, Valid: true},
			StartedAt: sql.NullTime{Time: now, Valid: true}, HeartbeatAt: sql.NullTime{Time: now, Valid: true},
		})
		require.NoError(t, err)
		res, err := env.server.SendMessage(env.ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("queued")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
		})
		require.NoError(t, err)
		require.True(t, res.Queued)
		require.NotNil(t, res.QueuedMessage)
		require.Equal(t, database.ChatStatusRunning, res.Chat.Status)
		require.Equal(t, uuid.NullUUID{UUID: w, Valid: true}, res.Chat.WorkerID)
		queued, err := env.db.GetChatQueuedMessages(env.ctx, chat.ID)
		require.NoError(t, err)
		require.Len(t, queued, 1)
		require.Len(t, chatMessages(env.ctx, t, env.db, chat.ID), 1)

		busy := dbgen.Chat(t, env.db, database.Chat{OrganizationID: env.org.ID, OwnerID: env.user.ID, LastModelConfigID: env.model.ID, Status: database.ChatStatusRunning})
		_, err = env.server.SendMessage(env.ctx, chatd.SendMessageOptions{
			ChatID: busy.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("bad")}, ModelConfigID: uuid.New(),
		})
		require.ErrorIs(t, err, chatd.ErrInvalidModelConfigID)
		q2, err := env.db.GetChatQueuedMessages(env.ctx, busy.ID)
		require.NoError(t, err)
		require.Empty(t, q2)
	})

	t.Run("WorkspaceAwarenessAndEmptyCreate", func(t *testing.T) {
		t.Parallel()
		tv := dbgen.TemplateVersion(t, env.db, database.TemplateVersion{OrganizationID: env.org.ID, CreatedBy: env.user.ID})
		tmpl := dbgen.Template(t, env.db, database.Template{OrganizationID: env.org.ID, ActiveVersionID: tv.ID, CreatedBy: env.user.ID})
		ws := dbgen.Workspace(t, env.db, database.WorkspaceTable{OwnerID: env.user.ID, OrganizationID: env.org.ID, TemplateID: tmpl.ID})

		findSystem := func(chatID uuid.UUID, substr string) (database.ChatMessage, string) {
			msgs, err := env.db.GetChatMessagesForPromptByChatID(env.ctx, chatID)
			require.NoError(t, err)
			for _, m := range msgs {
				if m.Role != database.ChatMessageRoleSystem {
					continue
				}
				parts, err := chatprompt.ParseContent(m)
				require.NoError(t, err)
				for _, p := range parts {
					if strings.Contains(p.Text, substr) {
						return m, p.Text
					}
				}
			}
			t.Fatalf("missing system message containing %q", substr)
			return database.ChatMessage{}, ""
		}

		cWith := env.createChat(t, "ws-aware", "hello", func(o *chatd.CreateOptions) { o.WorkspaceID = uuid.NullUUID{UUID: ws.ID, Valid: true} })
		mWith, _ := findSystem(cWith.ID, "attached to a workspace")
		require.Equal(t, database.ChatMessageVisibilityModel, mWith.Visibility)

		cWithout := env.createChat(t, "no-ws-aware", "hello")
		mWithout, txt := findSystem(cWithout.ID, "This chat started without an attached workspace")
		require.Equal(t, database.ChatMessageVisibilityModel, mWithout.Visibility)
		require.Contains(t, txt, "missing tools, skills, MCPs, or context prevent progress")
		require.Contains(t, txt, "create a suitable workspace with create_workspace")
		require.Contains(t, txt, "Use the workspace's available context and capabilities to continue the user's request")
		require.NotContains(t, txt, "start_workspace")
		require.NotContains(t, txt, "Do not create or start a workspace by default")

		cEmpty := env.createChat(t, "empty-create", "")
		require.Equal(t, database.ChatStatusWaiting, cEmpty.Status)
		promptMsgs, err := env.db.GetChatMessagesForPromptByChatID(env.ctx, cEmpty.ID)
		require.NoError(t, err)
		require.NotEmpty(t, promptMsgs)
		for _, m := range promptMsgs {
			require.Equal(t, database.ChatMessageRoleSystem, m.Role)
		}
	})

	t.Run("FirstUserTurnFallbackTitle", func(t *testing.T) {
		t.Parallel()
		const text = "investigate the flaky workspace upload tests today"

		// Placeholder title receives fallback & watch event
		c1 := env.createChat(t, chatprompt.DefaultChatTitle, "", func(o *chatd.CreateOptions) { o.TitleSource = database.ChatTitleSourceFallback })
		watchCh := make(chan codersdk.ChatWatchEvent, 4)
		cancelWatch, err := env.ps.Subscribe(coderdpubsub.ChatWatchEventChannel(c1.OwnerID), func(_ context.Context, payload []byte) {
			var ev codersdk.ChatWatchEvent
			if json.Unmarshal(payload, &ev) == nil && ev.Kind == codersdk.ChatWatchEventKindTitleChange && ev.Chat.ID == c1.ID {
				watchCh <- ev
			}
		})
		require.NoError(t, err)
		t.Cleanup(cancelWatch)
		res1, err := env.server.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: c1.ID, CreatedBy: env.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}})
		require.NoError(t, err)
		require.False(t, res1.Queued)
		require.True(t, res1.FirstUserTurn)
		wantTitle := chatprompt.FallbackTitle(text)
		require.Equal(t, wantTitle, res1.Chat.Title)
		stored1, err := env.db.GetChatByID(env.ctx, c1.ID)
		require.NoError(t, err)
		require.Equal(t, wantTitle, stored1.Title)
		require.Equal(t, wantTitle, testutil.RequireReceive(env.ctx, t, watchCh).Chat.Title)

		// Existing user title preserved
		c2 := env.createChat(t, "custom title", "", func(o *chatd.CreateOptions) { o.TitleSource = database.ChatTitleSourceUser })
		res2, err := env.server.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: c2.ID, CreatedBy: env.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}})
		require.NoError(t, err)
		require.False(t, res2.FirstUserTurn)
		stored2, err := env.db.GetChatByID(env.ctx, c2.ID)
		require.NoError(t, err)
		require.Equal(t, "custom title", stored2.Title)
		require.Equal(t, database.ChatTitleSourceUser, stored2.TitleSource)

		// Prior visible message suppresses first-turn fallback
		c3 := env.createChat(t, chatprompt.DefaultChatTitle, "", func(o *chatd.CreateOptions) { o.TitleSource = database.ChatTitleSourceFallback })
		_, err = env.server.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: c3.ID, CreatedBy: env.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}})
		require.NoError(t, err)
		_, err = env.db.UpdateChatTitleByID(env.ctx, database.UpdateChatTitleByIDParams{ID: c3.ID, Title: chatprompt.DefaultChatTitle, TitleSource: database.ChatTitleSourceFallback})
		require.NoError(t, err)
		_, err = env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{ID: c3.ID, Status: database.ChatStatusWaiting})
		require.NoError(t, err)
		res3, err := env.server.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: c3.ID, CreatedBy: env.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}})
		require.NoError(t, err)
		require.False(t, res3.FirstUserTurn)
		stored3, err := env.db.GetChatByID(env.ctx, c3.ID)
		require.NoError(t, err)
		require.Equal(t, chatprompt.DefaultChatTitle, stored3.Title)
	})

	t.Run("UpdateChatStatusPersistsLastError", func(t *testing.T) {
		t.Parallel()
		chat := dbgen.Chat(t, env.db, database.Chat{OrganizationID: env.org.ID, OwnerID: env.user.ID, LastModelConfigID: env.model.ID})
		want := codersdk.ChatError{Message: "stream response: status 500: internal server error", Kind: codersdk.ChatErrorKindGeneric}
		u1, err := env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{
			ID: chat.ID, Status: database.ChatStatusError, LastError: mustChatLastErrorRawMessage(t, want),
		})
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusError, u1.Status)
		require.Equal(t, want, requireChatLastErrorPayload(t, u1.LastError))
		f1, err := env.db.GetChatByID(env.ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, want, requireChatLastErrorPayload(t, f1.LastError))

		u2, err := env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{ID: chat.ID, Status: database.ChatStatusRunning})
		require.NoError(t, err)
		require.False(t, u2.LastError.Valid)
		f2, err := env.db.GetChatByID(env.ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, f2.LastError.Valid)
	})
}

func TestMessageFileLinking(t *testing.T) {
	t.Parallel()
	env := newPassiveEnv(t)

	t.Run("LinksAcrossCreateSendEditAndQueue", func(t *testing.T) {
		t.Parallel()
		fCreate, fSend, fQueued, fEdit, fQEdit := env.insertFile(t, "create.png"), env.insertFile(t, "send.png"), env.insertFile(t, "queued.png"), env.insertFile(t, "edit.png"), env.insertFile(t, "queued-edit.png")
		fileIDs := func(chatID uuid.UUID) []uuid.UUID {
			meta, err := env.db.GetChatFileMetadataByChatID(env.ctx, chatID)
			require.NoError(t, err)
			out := make([]uuid.UUID, len(meta))
			for i, m := range meta {
				out[i] = m.ID
			}
			return out
		}
		part := func(f database.InsertChatFileRow) codersdk.ChatMessagePart {
			return codersdk.ChatMessageFile(f.ID, f.Mimetype, f.Name)
		}

		chat := env.createChat(t, "file-linking", "", func(o *chatd.CreateOptions) {
			o.InitialUserContent = []codersdk.ChatMessagePart{codersdk.ChatMessageText("init"), part(fCreate)}
		})
		require.Contains(t, fileIDs(chat.ID), fCreate.ID)

		_, err := env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{ID: chat.ID, Status: database.ChatStatusWaiting})
		require.NoError(t, err)
		resSend, err := env.server.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: env.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("send"), part(fSend)}})
		require.NoError(t, err)
		require.False(t, resSend.Queued)
		require.Contains(t, fileIDs(chat.ID), fSend.ID)

		_, err = env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{ID: chat.ID, Status: database.ChatStatusWaiting})
		require.NoError(t, err)
		_, err = env.server.EditMessage(env.ctx, chatd.EditMessageOptions{
			ChatID: chat.ID, CreatedBy: env.user.ID, EditedMessageID: resSend.Message.ID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edit"), part(fEdit)},
		})
		require.NoError(t, err)
		require.Contains(t, fileIDs(chat.ID), fEdit.ID)
		require.Contains(t, fileIDs(chat.ID), fCreate.ID)

		now := time.Now().UTC()
		_, err = env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{
			ID: chat.ID, Status: database.ChatStatusRunning, WorkerID: uuid.NullUUID{UUID: uuid.New(), Valid: true},
			StartedAt: sql.NullTime{Time: now, Valid: true}, HeartbeatAt: sql.NullTime{Time: now, Valid: true},
		})
		require.NoError(t, err)
		resQ, err := env.server.SendMessage(env.ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: env.user.ID, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("queued"), part(fQueued)},
		})
		require.NoError(t, err)
		require.True(t, resQ.Queued)
		require.Contains(t, fileIDs(chat.ID), fQueued.ID)

		require.NoError(t, env.server.EditQueuedMessage(env.ctx, chatd.EditQueuedMessageOptions{
			ChatID: chat.ID, QueuedMessageID: resQ.QueuedMessage.ID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("q-edit"), part(fQEdit)},
		}))
		require.Contains(t, fileIDs(chat.ID), fQEdit.ID)
	})

	for _, tt := range []struct {
		name   string
		limits chatd.Limits
		cap    int
	}{
		{name: "CapRollsBack_Default", cap: codersdk.DefaultChatMaxAttachmentsPerChat},
		{name: "CapRollsBack_Configured3", limits: chatd.Limits{MaxAttachmentsPerChat: 3}, cap: 3},
		{name: "CapRollsBack_Configured60", limits: chatd.Limits{MaxAttachmentsPerChat: 60}, cap: 60},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newTestServer(t, env.db, env.ps, uuid.New(), func(cfg *chatd.Config) { cfg.Limits = tt.limits })
			chat := env.createChat(t, "cap-test", "hi")
			_, err := env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{ID: chat.ID, Status: database.ChatStatusWaiting})
			require.NoError(t, err)
			fileParts := make([]codersdk.ChatMessagePart, tt.cap+1)
			for i := range fileParts {
				f := env.insertFile(t, fmt.Sprintf("f-%d.png", i))
				fileParts[i] = codersdk.ChatMessageFile(f.ID, f.Mimetype, f.Name)
			}
			before := len(chatMessages(env.ctx, t, env.db, chat.ID))
			_, err = srv.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: env.user.ID, Content: fileParts})
			require.ErrorIs(t, err, chatstate.ErrChatFileCapExceeded)
			require.Len(t, chatMessages(env.ctx, t, env.db, chat.ID), before)
			meta, err := env.db.GetChatFileMetadataByChatID(env.ctx, chat.ID)
			require.NoError(t, err)
			require.Empty(t, meta)

			res, err := srv.SendMessage(env.ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: env.user.ID, Content: fileParts[:tt.cap]})
			require.NoError(t, err)
			require.False(t, res.Queued)
			meta, err = env.db.GetChatFileMetadataByChatID(env.ctx, chat.ID)
			require.NoError(t, err)
			require.Len(t, meta, tt.cap)
		})
	}
}

func TestChatSubscriptions(t *testing.T) {
	t.Parallel()
	env := newPassiveEnv(t)
	isHistoryReset := func(e codersdk.ChatStreamEvent) bool { return e.Type == codersdk.ChatStreamEventTypeHistoryReset }

	t.Run("SnapshotIncludesStatusAndNoDuplicateParts", func(t *testing.T) {
		t.Parallel()
		chat := env.createChat(t, "sub-status", "hello")
		snap, events, cancel, ok := env.server.Subscribe(env.ctx, chat.ID, nil, 0, 0)
		require.True(t, ok)
		t.Cleanup(cancel)
		require.NotEmpty(t, snap)
		var sawStatus bool
		for _, ev := range snap {
			if ev.Type == codersdk.ChatStreamEventTypeStatus && ev.Status != nil {
				sawStatus = true
			}
		}
		require.True(t, sawStatus)
		require.Never(t, func() bool {
			select {
			case <-events:
				return true
			default:
				return false
			}
		}, 200*time.Millisecond, testutil.IntervalFast)
	})

	t.Run("AfterMessageID", func(t *testing.T) {
		t.Parallel()
		chat := dbgen.Chat(t, env.db, database.Chat{OrganizationID: env.org.ID, OwnerID: env.user.ID, LastModelConfigID: env.model.ID, Status: database.ChatStatusWaiting})
		env.insertMsg(t, chat.ID, database.ChatMessageRoleUser, "first")
		msg2 := env.insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, "second")
		env.insertMsg(t, chat.ID, database.ChatMessageRoleUser, "third")

		snap, _, cancel, ok := env.server.Subscribe(env.ctx, chat.ID, nil, 0, 0)
		require.True(t, ok)
		cancel()
		require.Len(t, filterMessageEvents(snap), 3)

		snap, _, cancel, ok = env.server.Subscribe(env.ctx, chat.ID, nil, msg2.ID, 0)
		require.True(t, ok)
		cancel()
		filtered := filterMessageEvents(snap)
		require.Len(t, filtered, 1)
		require.Equal(t, codersdk.ChatMessageRoleUser, filtered[0].Message.Role)

		err := env.db.SoftDeleteChatMessagesAfterID(env.ctx, database.SoftDeleteChatMessagesAfterIDParams{ChatID: chat.ID, AfterID: msg2.ID - 1})
		require.NoError(t, err)
		snap, _, cancel, ok = env.server.Subscribe(env.ctx, chat.ID, nil, msg2.ID, 0)
		require.True(t, ok)
		cancel()
		resets := 0
		for _, e := range snap {
			if isHistoryReset(e) {
				resets++
			}
		}
		require.Equal(t, 1, resets)
		filtered = filterMessageEvents(snap)
		require.Len(t, filtered, 1)
		require.Equal(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("first")}, filtered[0].Message.Content)
	})

	t.Run("AfterMessageIDWithEdit", func(t *testing.T) {
		t.Parallel()
		chat := dbgen.Chat(t, env.db, database.Chat{OrganizationID: env.org.ID, OwnerID: env.user.ID, LastModelConfigID: env.model.ID, Status: database.ChatStatusWaiting})
		first := env.insertMsg(t, chat.ID, database.ChatMessageRoleUser, "first")
		firstReply := env.insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, "first reply")
		second := env.insertMsg(t, chat.ID, database.ChatMessageRoleUser, "second")
		secondReply := env.insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, "second reply")

		edit, err := env.server.EditMessage(env.ctx, chatd.EditMessageOptions{
			ChatID: chat.ID, CreatedBy: env.user.ID, EditedMessageID: second.ID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("second edited")},
		})
		require.NoError(t, err)
		require.ElementsMatch(t, []int64{second.ID, secondReply.ID}, edit.DeletedMessageIDs)
		require.NotEmpty(t, edit.InsertedMessages)
		newest := edit.InsertedMessages[len(edit.InsertedMessages)-1]

		snap, _, cancel, ok := env.server.Subscribe(env.ctx, chat.ID, nil, newest.ID, 0)
		require.True(t, ok)
		cancel()
		require.False(t, slices.ContainsFunc(snap, isHistoryReset))
		require.Empty(t, filterMessageEvents(snap))

		snap, _, cancel, ok = env.server.Subscribe(env.ctx, chat.ID, nil, secondReply.ID, 0)
		require.True(t, ok)
		cancel()
		require.True(t, slices.ContainsFunc(snap, isHistoryReset))
		wantIDs := []int64{first.ID, firstReply.ID}
		for _, m := range edit.InsertedMessages {
			wantIDs = append(wantIDs, m.ID)
		}
		var gotIDs []int64
		for _, e := range filterMessageEvents(snap) {
			gotIDs = append(gotIDs, e.Message.ID)
		}
		require.Equal(t, wantIDs, gotIDs)
	})
}

func TestEditMessagePassiveAndMCP(t *testing.T) {
	t.Parallel()
	env := newPassiveEnv(t)

	t.Run("RejectsMissingAndNonUser", func(t *testing.T) {
		t.Parallel()
		chat := env.createChat(t, "edit-rejects", "hello")
		_, err := env.server.EditMessage(env.ctx, chatd.EditMessageOptions{ChatID: chat.ID, CreatedBy: env.user.ID, EditedMessageID: 999999, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("x")}})
		require.ErrorIs(t, err, chatd.ErrEditedMessageNotFound)
		asst := env.insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, "assistant")
		_, err = env.server.EditMessage(env.ctx, chatd.EditMessageOptions{ChatID: chat.ID, CreatedBy: env.user.ID, EditedMessageID: asst.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("x")}})
		require.ErrorIs(t, err, chatd.ErrEditedMessageNotUser)
	})

	t.Run("MCPServerIDs", func(t *testing.T) {
		t.Parallel()
		user, org, model := seedChatDependencies(t, env.db)
		optCfg := dbgen.MCPServerConfig(t, env.db, database.MCPServerConfig{OrganizationID: org.ID, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, Slug: "optional-mcp"})
		chat, err := env.server.CreateChat(env.ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "mcp-edit", ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("first")},
		})
		require.NoError(t, err)
		editAndCheck := func(chatID uuid.UUID, msgID int64, ids *[]uuid.UUID, want []uuid.UUID) int64 {
			res, err := env.server.EditMessage(env.ctx, chatd.EditMessageOptions{
				ChatID: chatID, CreatedBy: user.ID, EditedMessageID: msgID, MCPServerIDs: ids,
				Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")},
			})
			require.NoError(t, err)
			c, err := env.db.GetChatByID(env.ctx, chatID)
			require.NoError(t, err)
			require.ElementsMatch(t, want, c.MCPServerIDs)
			return res.Message.ID
		}
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		msgID := editAndCheck(chat.ID, msgs[len(msgs)-1].ID, &[]uuid.UUID{optCfg.ID}, []uuid.UUID{optCfg.ID})
		msgID = editAndCheck(chat.ID, msgID, nil, []uuid.UUID{optCfg.ID})

		forcedCfg := dbgen.MCPServerConfig(t, env.db, database.MCPServerConfig{OrganizationID: org.ID, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, Slug: "forced-mcp", Availability: "force_on"})
		editAndCheck(chat.ID, msgID, &[]uuid.UUID{}, []uuid.UUID{forcedCfg.ID})

		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("explore")})
		require.NoError(t, err)
		explore, err := chatstate.CreateChat(env.ctx, env.db, env.ps, chatstate.CreateChatInput{
			OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Title: "explore", ClientType: database.ChatClientTypeApi,
			ParentChatID: uuid.NullUUID{UUID: chat.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: chat.ID, Valid: true},
			Mode: database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}, MCPServerIDs: []uuid.UUID{optCfg.ID},
			InitialMessages: []chatstate.Message{{
				Role: database.ChatMessageRoleUser, Content: content, Visibility: database.ChatMessageVisibilityBoth,
				ContentVersion: chatprompt.CurrentContentVersion, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true},
			}},
		})
		require.NoError(t, err)
		editAndCheck(explore.Chat.ID, explore.InitialMessages[0].ID, &[]uuid.UUID{}, []uuid.UUID{optCfg.ID})
	})
}

func TestDebugRunCleanup(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	user, org, model := seedChatDependencies(t, db)
	insertRun := func(ctx context.Context, t *testing.T, chatID uuid.UUID, status string, triggerID int64, ts time.Time) database.ChatDebugRun {
		t.Helper()
		run, err := db.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
			ChatID: chatID, Kind: string(codersdk.ChatDebugRunKindChatTurn), Status: status,
			Provider: sql.NullString{String: "openai", Valid: true}, Model: sql.NullString{String: model.Model, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true},
			TriggerMessageID:    sql.NullInt64{Int64: triggerID, Valid: triggerID != 0},
			HistoryTipMessageID: sql.NullInt64{Int64: triggerID, Valid: triggerID != 0},
			StartedAt:           sql.NullTime{Time: ts, Valid: true}, UpdatedAt: sql.NullTime{Time: ts, Valid: true},
		})
		require.NoError(t, err)
		return run
	}

	t.Run("ArchiveDeletesRuns", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		replica := newDebugEnabledTestServer(t, db, ps, uuid.New())
		chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID})
		run := insertRun(ctx, t, chat.ID, "completed", 0, time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond))
		err := replica.ArchiveChat(ctx, chat)
		require.NoError(t, err)
		require.NoError(t, chatd.WaitUntilIdleForTest(ctx, replica))
		_, err = db.GetChatDebugRunByID(ctx, run.ID)
		require.ErrorIs(t, err, sql.ErrNoRows)
	})

	t.Run("EditDeletesPreEditAndPreservesRecent", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		replica := newDebugEnabledTestServer(t, db, ps, uuid.New())
		chat, err := replica.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "debug-edit", ModelConfigID: model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("first")},
		})
		require.NoError(t, err)
		msgs := chatMessages(ctx, t, db, chat.ID)
		editedID := msgs[len(msgs)-1].ID
		staleTS := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
		staleRun := insertRun(ctx, t, chat.ID, "in_progress", editedID, staleTS)
		unrelatedRun := insertRun(ctx, t, chat.ID, "completed", editedID-1, staleTS)
		recentRun := insertRun(ctx, t, chat.ID, "in_progress", editedID, time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond))

		_, err = replica.EditMessage(ctx, chatd.EditMessageOptions{
			ChatID: chat.ID, CreatedBy: user.ID, EditedMessageID: editedID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")},
		})
		require.NoError(t, err)
		require.NoError(t, chatd.WaitUntilIdleForTest(ctx, replica))
		_, err = db.GetChatDebugRunByID(ctx, staleRun.ID)
		require.ErrorIs(t, err, sql.ErrNoRows)
		_, err = db.GetChatDebugRunByID(ctx, unrelatedRun.ID)
		require.NoError(t, err)
		_, err = db.GetChatDebugRunByID(ctx, recentRun.ID)
		require.NoError(t, err)
	})
}

func TestAutoPromoteQueuedMessagesPreservesPerTurnModelOrder(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	firstStarted, allowFinish := make(chan struct{}), make(chan struct{})
	secondStarted, thirdStarted := make(chan struct{}, 1), make(chan struct{}, 1)
	var reqCount atomic.Int32
	var startOnce sync.Once
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch reqCount.Add(1) {
		case 1:
			ch := make(chan chattest.OpenAIChunk, 1)
			go func() {
				defer close(ch)
				ch <- chattest.OpenAITextChunks("first run partial")[0]
				startOnce.Do(func() { close(firstStarted) })
				<-allowFinish
			}()
			return chattest.OpenAIResponse{StreamingChunks: ch}
		case 2:
			secondStarted <- struct{}{}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("second run done")...)
		default:
			thirdStarted <- struct{}{}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("third run done")...)
		}
	})
	user, org, modelA := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	modelB := insertChatModelConfigWithCallConfig(t, db, user.ID, "openai-compat", "gpt-4o-b-"+uuid.NewString(), codersdk.ChatModelCallConfig{})
	modelC := insertChatModelConfigWithCallConfig(t, db, user.ID, "openai-compat", "gpt-4o-c-"+uuid.NewString(), codersdk.ChatModelCallConfig{})
	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.PendingChatAcquireInterval = time.Hour
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})
	chat := createChatThroughServer(ctx, t, db, server, org.ID, user.ID, modelA.ID, "hello")
	testutil.TryReceive(ctx, t, firstStarted)

	for _, q := range []struct {
		text    string
		modelID uuid.UUID
	}{{"queued b", modelB.ID}, {"queued c", modelC.ID}} {
		res, err := server.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: user.ID, ModelConfigID: q.modelID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(q.text)}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
		})
		require.NoError(t, err)
		require.True(t, res.Queued)
	}
	close(allowFinish)
	testutil.RequireReceive(ctx, t, secondStarted)
	testutil.RequireReceive(ctx, t, thirdStarted)
	require.Eventually(t, func() bool { return reqCount.Load() >= 3 }, testutil.WaitLong, testutil.IntervalFast)
	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.NoError(t, chatd.WaitUntilIdleForTest(ctx, server))

	queued, err := db.GetChatQueuedMessages(ctx, chat.ID)
	require.NoError(t, err)
	require.Empty(t, queued)
	stored, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, modelC.ID, stored.LastModelConfigID)
	var texts []string
	var modelIDs []uuid.UUID
	for _, m := range chatMessages(ctx, t, db, chat.ID) {
		if m.Role != database.ChatMessageRoleUser {
			continue
		}
		parts, err := chatprompt.ParseContent(m)
		require.NoError(t, err)
		texts = append(texts, parts[0].Text)
		modelIDs = append(modelIDs, m.ModelConfigID.UUID)
	}
	require.Equal(t, []string{"hello", "queued b", "queued c"}, texts)
	require.Equal(t, []uuid.UUID{modelA.ID, modelB.ID, modelC.ID}, modelIDs)
}

func TestSteerDuringMultiStepTurnDeliveredBeforeNextModelCall(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	firstStarted, allowFinish := make(chan struct{}), make(chan struct{})
	var startOnce sync.Once
	rec := &openAIRequestRecorder{}
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if rec.record(req) == 1 {
			ch := make(chan chattest.OpenAIChunk, 1)
			go func() {
				defer close(ch)
				ch <- chattest.OpenAIToolCallChunk("list_templates", "{}")
				startOnce.Do(func() { close(firstStarted) })
				<-allowFinish
			}()
			return chattest.OpenAIResponse{StreamingChunks: ch}
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})
	chat := createChatThroughServer(ctx, t, db, server, org.ID, user.ID, model.ID, "hello")
	testutil.TryReceive(ctx, t, firstStarted)

	rQ, err := server.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("queued")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue})
	require.NoError(t, err)
	require.True(t, rQ.Queued)
	rS, err := server.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("steer")}})
	require.NoError(t, err)
	require.True(t, rS.Queued)
	close(allowFinish)

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.NoError(t, chatd.WaitUntilIdleForTest(ctx, server))
	reqs := rec.messages()
	require.Len(t, reqs, 3)
	second := reqs[1]
	require.GreaterOrEqual(t, len(second), 2)
	require.Equal(t, "tool", second[len(second)-2].Role)
	require.Equal(t, chattest.OpenAIMessage{Role: "user", Content: "steer"}, second[len(second)-1])
	require.Equal(t, [][]string{{"hello"}, {"hello", "steer"}, {"hello", "steer", "queued"}}, rec.userTexts())
	require.Equal(t, []string{"hello", "steer", "queued"}, chatUserTexts(ctx, t, db, chat.ID))
	q, err := db.GetChatQueuedMessages(ctx, chat.ID)
	require.NoError(t, err)
	require.Empty(t, q)
}

func TestRecoverStaleRequiresActionChat(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai", openAIURL)
	userContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("call tool")})
	require.NoError(t, err)
	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Title: "stale-ra",
		DynamicTools: nullRawMessage(dynamicToolJSON(t, "my_dynamic_tool")), ClientType: database.ChatClientTypeApi, InitialStatus: database.ChatStatusRunning,
		InitialMessages: []chatstate.Message{{
			Role: database.ChatMessageRoleUser, Content: userContent, Visibility: database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true},
		}},
	})
	require.NoError(t, err)
	callID := "call_" + uuid.NewString()
	asstContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: callID, ToolName: "my_dynamic_tool", Args: json.RawMessage(`{}`)}})
	require.NoError(t, err)
	_, err = chatstate.NewChatMachine(db, ps, created.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{{
			Role: database.ChatMessageRoleAssistant, Content: asstContent, Visibility: database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true},
		}}}); err != nil {
			return err
		}
		_, err := tx.EnterRequiresAction(chatstate.EnterRequiresActionInput{})
		return err
	})
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, "UPDATE chats SET requires_action_deadline_at = $1 WHERE id = $2", time.Now().UTC().Add(-time.Hour), created.Chat.ID)
	require.NoError(t, err)

	srv := newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})
	srv.Start()
	done := waitForTerminalChat(ctx, t, db, created.Chat.ID)
	require.Equal(t, database.ChatStatusWaiting, done.Status)
	require.False(t, done.RequiresActionDeadlineAt.Valid)
	msgs := chatMessages(ctx, t, db, created.Chat.ID)
	require.Len(t, msgs, 4)
	parts, err := chatprompt.ParseContent(msgs[2])
	require.NoError(t, err)
	require.Len(t, parts, 1)
	require.Equal(t, callID, parts[0].ToolCallID)
	require.Equal(t, "my_dynamic_tool", parts[0].ToolName)
	require.True(t, parts[0].IsError)
	require.JSONEq(t, `"Tool execution timed out"`, string(parts[0].Result))
}

func TestNewReplicaRecoversStaleChatFromDeadReplica(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai", openAIURL)
	userContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")})
	require.NoError(t, err)
	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Title: "stale-dead",
		ClientType: database.ChatClientTypeApi, InitialStatus: database.ChatStatusRunning,
		InitialMessages: []chatstate.Message{{
			Role: database.ChatMessageRoleUser, Content: userContent, Visibility: database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true},
		}},
	})
	require.NoError(t, err)
	deadWorker, deadRunner := uuid.New(), uuid.New()
	_, err = chatstate.NewChatMachine(db, ps, created.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: deadWorker, RunnerID: deadRunner})
		return err
	})
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, "UPDATE chat_heartbeats SET heartbeat_at = $1 WHERE chat_id = $2 AND runner_id = $3", time.Now().UTC().Add(-time.Hour), created.Chat.ID, deadRunner)
	require.NoError(t, err)

	srv := newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})
	srv.Start()
	require.Eventually(t, func() bool {
		c, err := db.GetChatByID(ctx, created.Chat.ID)
		return err == nil && c.Status == database.ChatStatusWaiting && !c.WorkerID.Valid && !c.RunnerID.Valid
	}, testutil.WaitMedium, testutil.IntervalFast)
}

func TestWaitingChatsAreNotRecoveredAsStale(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	user, org, model := seedChatDependencies(t, db)
	chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Status: database.ChatStatusWaiting})
	srv := newChatdServer(t, ps, chatd.Config{
		Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
		PendingChatAcquireInterval: testutil.WaitLong, InFlightChatStaleAfter: 500 * time.Millisecond,
	})
	t.Cleanup(func() { _ = srv.Close() })
	srv.Start()
	require.Never(t, func() bool {
		c, err := db.GetChatByID(ctx, chat.ID)
		return err == nil && c.Status != database.ChatStatusWaiting
	}, time.Second, testutil.IntervalFast)
}

func TestHeartbeatNoWorkspaceNoBump(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	user, org, model := seedChatDependencies(t, db)
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("ok")
		}
		ch := make(chan chattest.OpenAIChunk)
		go func() { defer close(ch); <-req.Context().Done() }()
		return chattest.OpenAIResponse{StreamingChunks: ch}
	})
	setOpenAIProviderBaseURL(ctx, t, db, openAIURL)
	tickCh, flushCh := make(chan time.Time), make(chan int, 1)
	tracker := workspacestats.NewTracker(db, workspacestats.TrackerWithTickFlush(tickCh, flushCh), workspacestats.TrackerWithLogger(slogtest.Make(t, nil)))
	t.Cleanup(func() { tracker.Close() })
	srv := newChatdServer(t, ps, chatd.Config{
		Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
		UsageTracker: tracker, PendingChatAcquireInterval: 10 * time.Millisecond, InFlightChatStaleAfter: testutil.WaitLong,
		ChatHeartbeatInterval:    100 * time.Millisecond,
		AIBridgeTransportFactory: chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL)),
	})
	t.Cleanup(func() { _ = srv.Close() })
	srv.Start()
	chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "hello")
	var firstHB time.Time
	require.Eventually(t, func() bool {
		c, err := db.GetChatByID(ctx, chat.ID)
		if err != nil || c.Status != database.ChatStatusRunning || !c.RunnerID.Valid {
			return false
		}
		hb, err := db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: chat.ID, RunnerID: c.RunnerID.UUID})
		if err != nil {
			return false
		}
		if firstHB.IsZero() {
			firstHB = hb.HeartbeatAt
			return false
		}
		return hb.HeartbeatAt.After(firstHB)
	}, testutil.WaitLong, testutil.IntervalFast)
	testutil.RequireSend(ctx, t, tickCh, time.Now())
	require.Zero(t, testutil.RequireReceive(ctx, t, flushCh))
}

func TestPlanTurnPromptContract(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	const planInst = "Ask about deployment sequencing before finalizing the plan."
	err := db.UpsertChatPlanModeInstructions(dbauthz.AsSystemRestricted(ctx), planInst)
	require.NoError(t, err)

	var mu sync.Mutex
	var recorded []recordedOpenAIRequest
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		mu.Lock()
		recorded = append(recorded, recordOpenAIRequest(t, req))
		mu.Unlock()
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("plan acknowledged")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
	server := newWorkspaceToolTestServer(t, db, ps, dbAgent.ID, "# Plan\n", func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})
	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "plan-prompt", ModelConfigID: model.ID,
		WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Plan the rollout.")},
	})
	require.NoError(t, err)
	waitForChatProcessed(ctx, t, db, chat.ID, server)

	mu.Lock()
	reqs := slices.Clone(recorded)
	mu.Unlock()
	require.Len(t, reqs, 1)
	for _, want := range []string{
		"You are in Plan Mode.",
		"The only intentional authored workspace artifact is the plan file",
		"You may use execute and process_output for exploration",
		"approved external MCP tools when available",
		"Workspace MCP tools are not available in root plan mode",
		planInst,
	} {
		require.True(t, requestHasSystemSubstring(reqs[0], want), "missing %q", want)
	}
	require.False(t, requestHasSystemSubstring(reqs[0], "After a successful propose_plan call, stop immediately"))
	overlay := strings.TrimSuffix(chatd.PlanningOverlayPrompt(), "{{CODER_CHAT_PLAN_FILE_PATH_BLOCK}}")
	for _, m := range reqs[0].Messages {
		if m.Role == "system" {
			require.NotContains(t, strings.ReplaceAll(m.Content, overlay, ""), "propose_plan")
		}
	}
}

func TestPersistToolResultWithBinaryData(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	binaryOutput, err := base64.StdEncoding.DecodeString("SEVBREVSAAAAc29tZSBkYXRhAABtb3JlIGRhdGEARU5E")
	require.NoError(t, err)

	var callCount atomic.Int32
	var mu sync.Mutex
	var secondMsgs []chattest.OpenAIMessage
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if callCount.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("execute", `{"command":"cat /home/coder/binary_file.bin"}`))
		}
		mu.Lock()
		secondMsgs = append([]chattest.OpenAIMessage(nil), req.Messages...)
		mu.Unlock()
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("The file contains \u0000 null bytes.")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	ws, _ := seedWorkspaceWithAgent(t, db, user.ID)
	mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
	mockConn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
	mockConn.EXPECT().ContextConfig(gomock.Any()).Return(workspacesdk.ContextConfigResponse{}, xerrors.New("not supported")).AnyTimes()
	mockConn.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).Return(workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil).AnyTimes()
	mockConn.EXPECT().ReadFile(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(io.NopCloser(strings.NewReader("")), "", nil).AnyTimes()
	mockConn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req workspacesdk.StartProcessRequest) (workspacesdk.StartProcessResponse, error) {
		require.Equal(t, "cat /home/coder/binary_file.bin", req.Command)
		return workspacesdk.StartProcessResponse{ID: "proc-binary", Started: true}, nil
	}).Times(1)
	mockConn.EXPECT().ProcessOutput(gomock.Any(), "proc-binary", gomock.Any()).Return(workspacesdk.ProcessOutputResponse{
		Output: string(binaryOutput), Running: false, ExitCode: ptr.Ref(0),
	}, nil).AnyTimes()

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			return mockConn, func() {}, nil
		}
	})
	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "binary-tool", ModelConfigID: model.ID,
		WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("cat binary")},
	})
	require.NoError(t, err)
	done := waitForTerminalChat(ctx, t, db, chat.ID)
	require.Equal(t, database.ChatStatusWaiting, done.Status)
	require.GreaterOrEqual(t, callCount.Load(), int32(2))

	res := requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "execute")
	var execRes struct {
		Success  bool   `json:"success"`
		Output   string `json:"output"`
		ExitCode int    `json:"exit_code"`
	}
	require.NoError(t, json.Unmarshal(res.Result, &execRes))
	require.True(t, execRes.Success)
	require.Equal(t, string(binaryOutput), execRes.Output)
	require.Zero(t, execRes.ExitCode)

	mu.Lock()
	msgs := slices.Clone(secondMsgs)
	mu.Unlock()
	var sawInPrompt bool
	for _, m := range msgs {
		if m.Role == "tool" && json.Unmarshal([]byte(m.Content), &execRes) == nil && execRes.Output == string(binaryOutput) {
			sawInPrompt = true
		}
	}
	require.True(t, sawInPrompt)
}

func TestChatTurnStopsAtStepLimit(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name           string
		limits         chatd.Limits
		stepLimit      int
		preseededSteps int
	}{
		{name: "Configured1", limits: chatd.Limits{MaxStepsPerTurn: 1}, stepLimit: 1},
		{name: "Configured3", limits: chatd.Limits{MaxStepsPerTurn: 3}, stepLimit: 3},
		{name: "Default", stepLimit: codersdk.DefaultChatMaxStepsPerTurn, preseededSteps: codersdk.DefaultChatMaxStepsPerTurn - 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			var calls atomic.Int32
			openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				calls.Add(1)
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", "{}"))
			})
			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
			passive := newTestServer(t, db, ps, uuid.New())
			chat := createChatThroughServer(ctx, t, db, passive, org.ID, user.ID, model.ID, "loop")
			if tt.preseededSteps > 0 {
				params := database.InsertChatMessagesParams{ChatID: chat.ID}
				for i := range tt.preseededSteps {
					id := fmt.Sprintf("preseeded-%d", i)
					ac, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageToolCall(id, "list_templates", json.RawMessage(`{}`))})
					require.NoError(t, err)
					tc, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageToolResult(id, "list_templates", json.RawMessage(`{"templates":[]}`), false, false)})
					require.NoError(t, err)
					appendChatMessageInsertParams(&params, database.ChatMessageRoleAssistant, ac, model.ID, uuid.Nil)
					appendChatMessageInsertParams(&params, database.ChatMessageRoleTool, tc, model.ID, uuid.Nil)
				}
				_, err := db.InsertChatMessages(ctx, params)
				require.NoError(t, err)
			}
			srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.Limits = tt.limits
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			})
			done := waitForTerminalChat(ctx, t, db, chat.ID)
			require.NoError(t, chatd.WaitUntilIdleForTest(ctx, srv))
			require.Equal(t, database.ChatStatusWaiting, done.Status)
			require.EqualValues(t, tt.stepLimit-tt.preseededSteps, calls.Load())
			msgs := chatMessages(ctx, t, db, chat.ID)
			asst := 0
			for _, m := range msgs {
				if m.Role == database.ChatMessageRoleAssistant {
					asst++
				}
			}
			require.Equal(t, tt.stepLimit, asst)
			last := msgs[len(msgs)-1]
			require.Equal(t, database.ChatMessageRoleTool, last.Role)
			parts, err := chatprompt.ParseContent(last)
			require.NoError(t, err)
			require.Len(t, parts, 1)
			require.Equal(t, "list_templates", parts[0].ToolName)
			require.False(t, parts[0].IsError)
		})
	}
}

func TestActiveServer_InterruptionBehavior(t *testing.T) {
	t.Parallel()

	t.Run("PartialStreamCommitsSyntheticToolResultAndPromotesQueued", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		started := make(chan struct{})
		url, reqCount := anthropicInterruptURL(t, "msg-partial-interrupt", started, []chattest.AnthropicChunk{
			{Type: "content_block_start", Index: 0, ContentBlock: chattest.AnthropicContentBlock{Type: "text"}},
			{Type: "content_block_delta", Index: 0, Delta: chattest.AnthropicDeltaBlock{Type: "text_delta", Text: "partial assistant output"}},
			{Type: "content_block_start", Index: 1, ContentBlock: chattest.AnthropicContentBlock{Type: "tool_use", ID: "interrupt-tool-1", Name: "read_file"}},
			{Type: "content_block_delta", Index: 1, Delta: chattest.AnthropicDeltaBlock{Type: "input_json_delta", PartialJSON: `{"path":"main.go"}`}},
		}, "queued response")
		user, org, model := seedAnthropicChatDependencies(t, db, url)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, mockConn)
		mockConn.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath()))
			cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				return mockConn, func() {}, nil
			}
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title: "partial-interrupt", ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("start and call a tool")},
		})
		require.NoError(t, err)
		testutil.TryReceive(ctx, t, started)
		r1, err := srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("queued")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue})
		require.NoError(t, err)
		require.True(t, r1.Queued)
		r2, err := srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("steer")}})
		require.NoError(t, err)
		require.True(t, r2.Queued)
		_, _, err = srv.InterruptChat(ctx, chat)
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		require.GreaterOrEqual(t, reqCount.Load(), int32(3))
		require.Equal(t, []string{"start and call a tool", "steer", "queued"}, chatUserTexts(ctx, t, db, chat.ID))
		var sawPartial bool
		for _, m := range chatMessages(ctx, t, db, chat.ID) {
			if m.Role == database.ChatMessageRoleAssistant && strings.Contains(string(m.Content.RawMessage), "partial assistant output") {
				require.True(t, m.RuntimeMs.Valid)
				sawPartial = true
			}
		}
		require.True(t, sawPartial)
		parts := chatToolParts(ctx, t, db, chat.ID)
		call := requireToolCallPart(t, parts, "read_file")
		require.Equal(t, "interrupt-tool-1", call.ToolCallID)
		require.Empty(t, call.Args)
		require.Nil(t, call.CreatedAt)
		res := requireToolResultPart(t, parts, "read_file")
		require.Equal(t, "interrupt-tool-1", res.ToolCallID)
		require.True(t, res.IsError)
		require.JSONEq(t, `{"error":"tool call was interrupted before it produced a result"}`, string(res.Result))
		require.NotNil(t, res.CreatedAt)
	})

	t.Run("ToolExecutionCancellationCommitsInterruptedResult", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var reqCount atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if reqCount.Add(1) == 1 {
				tc := chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/slow.txt"}`)
				tc.Choices[0].ToolCalls[0].ID = "tc-slow"
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("calling tool")[0], tc)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("after interrupt")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		toolStarted := make(chan struct{})
		mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, mockConn)
		mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/slow.txt", int64(1), int64(0), gomock.Any()).DoAndReturn(
			func(callCtx context.Context, _ string, _, _ int64, _ workspacesdk.ReadFileLinesLimits) (workspacesdk.ReadFileLinesResponse, error) {
				close(toolStarted)
				<-callCtx.Done()
				return workspacesdk.ReadFileLinesResponse{}, callCtx.Err()
			},
		).Times(1)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				return mockConn, func() {}, nil
			}
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title: "tool-cancel", ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("read slow")},
		})
		require.NoError(t, err)
		testutil.TryReceive(ctx, t, toolStarted)
		_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue after interrupt")}})
		require.NoError(t, err)
		_, _, err = srv.InterruptChat(ctx, chat)
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		require.GreaterOrEqual(t, reqCount.Load(), int32(2))
		parts := chatToolParts(ctx, t, db, chat.ID)
		call := requireToolCallPart(t, parts, "read_file")
		res := requireToolResultPart(t, parts, "read_file")
		require.Equal(t, "tc-slow", call.ToolCallID)
		require.Equal(t, "tc-slow", res.ToolCallID)
		require.True(t, res.IsError)
		require.JSONEq(t, `{"error":"tool call was interrupted before it produced a result"}`, string(res.Result))
		require.NotNil(t, call.CreatedAt)
		require.NotNil(t, res.CreatedAt)
		require.False(t, res.CreatedAt.Before(*call.CreatedAt))
	})

	t.Run("AnthropicProviderMixedAndReasoningInterrupts", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			msgID  string
			blocks []chattest.AnthropicChunk
			withWS bool
			reason bool
		}{
			{
				name: "ProviderOnly", msgID: "msg-provider-interrupt",
				blocks: []chattest.AnthropicChunk{{Type: "content_block_start", Index: 0, ContentBlock: chattest.AnthropicContentBlock{Type: "server_tool_use", ID: "ws-interrupt", Name: "web_search", Input: json.RawMessage(`{"query":"coder"}`)}}},
			},
			{
				name: "MixedProviderAndLocal", msgID: "msg-mixed-interrupt", withWS: true,
				blocks: []chattest.AnthropicChunk{
					{Type: "content_block_start", Index: 0, ContentBlock: chattest.AnthropicContentBlock{Type: "server_tool_use", ID: "ws-interrupt", Name: "web_search", Input: json.RawMessage(`{"query":"coder"}`)}},
					{Type: "content_block_start", Index: 1, ContentBlock: chattest.AnthropicContentBlock{Type: "tool_use", ID: "tc-local", Name: "read_file"}},
					{Type: "content_block_delta", Index: 1, Delta: chattest.AnthropicDeltaBlock{Type: "input_json_delta", PartialJSON: `{"path":"main.go"}`}},
				},
			},
			{
				name: "ReasoningTimestamps", msgID: "msg-reasoning-interrupt", reason: true,
				blocks: []chattest.AnthropicChunk{
					{Type: "content_block_start", Index: 0, ContentBlock: chattest.AnthropicContentBlock{Type: "thinking"}},
					{Type: "content_block_delta", Index: 0, Delta: chattest.AnthropicDeltaBlock{Type: "thinking_delta", Thinking: "interrupted thought"}},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db, ps := dbtestutil.NewDB(t)
				ctx := testutil.Context(t, testutil.WaitLong)
				started := make(chan struct{})
				url, _ := anthropicInterruptURL(t, tc.msgID, started, tc.blocks, "after interrupt")
				user, org, model := seedAnthropicChatDependencies(t, db, url)
				if tc.reason {
					model = updateChatModelCallConfig(t, db, model, codersdk.ChatModelCallConfig{
						ProviderOptions: &codersdk.ChatModelProviderOptions{
							Anthropic: &codersdk.ChatModelAnthropicProviderOptions{SendReasoning: ptr.Ref(true), Thinking: &codersdk.ChatModelAnthropicThinkingOptions{BudgetTokens: ptr.Ref(int64(1024))}},
						},
					})
				} else {
					model = enableAnthropicWebSearchForTest(t, db, model)
				}
				opts := []func(*chatd.Config){func(cfg *chatd.Config) {
					cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath()))
				}}
				var wsID, agentID uuid.NullUUID
				if tc.withWS {
					ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
					wsID, agentID = uuid.NullUUID{UUID: ws.ID, Valid: true}, uuid.NullUUID{UUID: ag.ID, Valid: true}
					mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
					setupToolExecutionAgentConn(t, mc)
					mc.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
					opts = append(opts, func(cfg *chatd.Config) {
						cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return mc, func() {}, nil }
					})
				}
				srv := newActiveTestServer(t, db, ps, opts...)
				chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
					OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: wsID, AgentID: agentID,
					Title: tc.name, ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("go")},
				})
				require.NoError(t, err)
				testutil.TryReceive(ctx, t, started)
				_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")}})
				require.NoError(t, err)
				_, _, err = srv.InterruptChat(ctx, chat)
				require.NoError(t, err)
				waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

				if tc.reason {
					var rp []codersdk.ChatMessagePart
					for _, m := range chatMessages(ctx, t, db, chat.ID) {
						if m.Role == database.ChatMessageRoleAssistant {
							rp = append(rp, reasoningPartsFromMessage(t, m)...)
						}
					}
					require.Len(t, rp, 1)
					require.Equal(t, "interrupted thought", strings.TrimSpace(rp[0].Text))
					require.NotNil(t, rp[0].CreatedAt)
					require.NotNil(t, rp[0].CompletedAt)
					require.False(t, rp[0].CreatedAt.IsZero())
					require.False(t, rp[0].CompletedAt.Before(*rp[0].CreatedAt))
					return
				}
				parts := chatToolParts(ctx, t, db, chat.ID)
				require.False(t, toolResultPartExists(parts, "web_search"))
				if tc.withWS {
					call := requireToolCallPart(t, parts, "read_file")
					res := requireToolResultPart(t, parts, "read_file")
					require.Equal(t, "tc-local", call.ToolCallID)
					require.False(t, call.ProviderExecuted)
					require.Equal(t, "tc-local", res.ToolCallID)
					require.False(t, res.ProviderExecuted)
					require.True(t, res.IsError)
					require.JSONEq(t, `{"error":"tool call was interrupted before it produced a result"}`, string(res.Result))
				}
			})
		}
	})
}

func TestActiveServer_DynamicToolsAndStopAfterTool(t *testing.T) {
	t.Parallel()

	t.Run("RequiresActionPersistsWaitingLabelWithoutWebPush", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var calls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			calls.Add(1)
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("my_dynamic_tool", `{"query":"test"}`))
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		mockPush := &mockWebpushDispatcher{}
		srv := newChatdServer(t, ps, chatd.Config{
			Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
			PendingChatAcquireInterval: 10 * time.Millisecond, InFlightChatStaleAfter: testutil.WaitSuperLong,
			WebpushDispatcher:        mockPush,
			AIBridgeTransportFactory: chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL)),
		})
		t.Cleanup(func() { _ = srv.Close() })
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "ra-label", ModelConfigID: model.ID,
			DynamicTools: dynamicToolJSON(t, "my_dynamic_tool"), InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("call dynamic")},
		})
		require.NoError(t, err)
		seedLastTurnSummary(ctx, t, db, chat, "previous summary")
		srv.Start()
		var got database.Chat
		require.Eventually(t, func() bool {
			c, err := db.GetChatByID(ctx, chat.ID)
			if err != nil {
				return false
			}
			got = c
			return c.Status == database.ChatStatusError || (c.Status == database.ChatStatusRequiresAction && c.LastTurnSummary == sql.NullString{String: "Waiting for user input", Valid: true})
		}, testutil.WaitLong, testutil.IntervalFast)
		require.NoError(t, srv.Close())
		require.Equal(t, database.ChatStatusRequiresAction, got.Status)
		require.True(t, got.RequiresActionDeadlineAt.Valid)
		require.EqualValues(t, 1, calls.Load())
		require.Zero(t, mockPush.dispatchCount.Load())
		parts := chatToolParts(ctx, t, db, chat.ID)
		require.JSONEq(t, `{"query":"test"}`, string(requireToolCallPart(t, parts, "my_dynamic_tool").Args))
		require.False(t, toolResultPartExists(parts, "my_dynamic_tool"))
	})

	for _, tc := range []struct {
		name, args, wantText string
		wantCalls            int32
		wantErr              bool
	}{
		{name: "StopAfterPlan_Success", args: `{"path":""}`, wantCalls: 1},
		{name: "StopAfterPlan_ErrorContinues", args: `{"path":"/tmp/not-plan.txt"}`, wantCalls: 2, wantErr: true, wantText: "tool failed, continue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			var calls atomic.Int32
			openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if calls.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("propose_plan", tc.args))
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("tool failed, continue")...)
			})
			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
			ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
			srv := newWorkspaceToolTestServer(t, db, ps, dbAgent.ID, "# Plan\n", func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			})
			chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: tc.name, ModelConfigID: model.ID,
				WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("propose")},
			})
			require.NoError(t, err)
			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
			require.Equal(t, tc.wantCalls, calls.Load())
			require.Equal(t, tc.wantErr, requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "propose_plan").IsError)
			if tc.wantText != "" {
				msgs := chatMessages(ctx, t, db, chat.ID)
				requireTextPart(t, msgs[len(msgs)-1], tc.wantText)
			}
		})
	}

	t.Run("DisabledDynamicToolsAndProposePlanOutsidePlanMode", func(t *testing.T) {
		t.Parallel()
		// Disabled caller-supplied tools skips dynamic tool & returns inactive error
		db1, ps1 := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var calls1 atomic.Int32
		var offeredDyn atomic.Bool
		url1 := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if slices.Contains(offeredToolNames(t, req), "my_dynamic_tool") {
				offeredDyn.Store(true)
			}
			if calls1.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("my_dynamic_tool", `{}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})
		u1, o1, m1 := seedChatDependenciesWithProvider(t, db1, "openai-compat", url1)
		srv1 := newActiveTestServer(t, db1, ps1, func(cfg *chatd.Config) {
			cfg.DisableCallerSuppliedTools = true
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url1))
		})
		c1, err := srv1.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: o1.ID, OwnerID: u1.ID, Title: "disabled-dyn", ModelConfigID: m1.ID,
			DynamicTools: dynamicToolJSON(t, "my_dynamic_tool"), InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")},
		})
		require.NoError(t, err)
		got1 := waitForChatStatus(ctx, t, db1, c1.ID, database.ChatStatusWaiting)
		require.False(t, got1.RequiresActionDeadlineAt.Valid)
		require.EqualValues(t, 2, calls1.Load())
		require.False(t, offeredDyn.Load())
		res1 := requireToolResultPart(t, chatToolParts(ctx, t, db1, c1.ID), "my_dynamic_tool")
		require.True(t, res1.IsError)
		require.JSONEq(t, `{"error":"Tool not active in this turn: my_dynamic_tool"}`, string(res1.Result))

		// Dynamic tool named propose_plan remains available outside plan mode
		db2, ps2 := dbtestutil.NewDB(t)
		var mu sync.Mutex
		var toolsSeen []string
		url2 := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			mu.Lock()
			toolsSeen = offeredToolNames(t, req)
			mu.Unlock()
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("ok")...)
		})
		u2, o2, m2 := seedChatDependenciesWithProvider(t, db2, "openai-compat", url2)
		srv2 := newActiveTestServer(t, db2, ps2, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url2))
		})
		c2, err := srv2.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: o2.ID, OwnerID: u2.ID, Title: "dyn-propose", ModelConfigID: m2.ID,
			DynamicTools: dynamicToolJSON(t, "propose_plan"), InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db2, c2.ID, database.ChatStatusWaiting)
		mu.Lock()
		require.Contains(t, toolsSeen, "propose_plan")
		mu.Unlock()
	})

	t.Run("PausesResumesAndMixedWithBuiltIn", func(t *testing.T) {
		t.Parallel()
		for _, mixed := range []bool{false, true} {
			name := "PausesAndResumes"
			if mixed {
				name = "MixedWithBuiltIn"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				db, ps := dbtestutil.NewDB(t)
				ctx := testutil.Context(t, testutil.WaitLong)
				var calls atomic.Int32
				var mu sync.Mutex
				var recorded []recordedOpenAIRequest
				openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					mu.Lock()
					recorded = append(recorded, recordOpenAIRequest(t, req))
					mu.Unlock()
					if calls.Add(1) == 1 {
						if mixed {
							c := chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/test.txt"}`)
							d := chattest.OpenAIToolCallChunk("my_dynamic_tool", `{"input":"hello world"}`).Choices[0].ToolCalls[0]
							d.Index = 1
							c.Choices[0].ToolCalls = append(c.Choices[0].ToolCalls, d)
							return chattest.OpenAIStreamingResponse(c)
						}
						return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("my_dynamic_tool", `{"input":"hello world"}`))
					}
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Dynamic tool result received.")...)
				})
				user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
				srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
					cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
				})
				chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
					OrganizationID: org.ID, OwnerID: user.ID, Title: name, ModelConfigID: model.ID,
					DynamicTools: dynamicToolJSON(t, "my_dynamic_tool"), InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("run")},
				})
				require.NoError(t, err)
				_, callID := waitForRequiresAction(ctx, t, db, chat.ID, "my_dynamic_tool")
				if mixed {
					require.True(t, toolResultPartExists(chatToolParts(ctx, t, db, chat.ID), "read_file"))
				}
				require.NoError(t, srv.SubmitToolResults(ctx, chatd.SubmitToolResultsOptions{
					ChatID: chat.ID, UserID: user.ID, ModelConfigID: model.ID,
					Results: []codersdk.ToolResult{{ToolCallID: callID, Output: json.RawMessage(`{"result":"dynamic tool output"}`)}},
				}))
				waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
				require.EqualValues(t, 2, calls.Load())
				mu.Lock()
				require.Contains(t, recorded[0].Offered, "my_dynamic_tool")
				require.True(t, openAIMessagesContain(recorded[1].Messages, "dynamic tool output"))
				mu.Unlock()
			})
		}
	})
}

func TestSubmitToolResultsConcurrency(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	var calls atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if calls.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("my_dynamic_tool", `{"input":"race"}`))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Done.")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})
	chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "race", ModelConfigID: model.ID,
		DynamicTools: dynamicToolJSON(t, "my_dynamic_tool"), InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("race")},
	})
	require.NoError(t, err)
	_, callID := waitForRequiresAction(ctx, t, db, chat.ID, "my_dynamic_tool")

	const n = 10
	ready := make(chan struct{})
	var successes, conflicts atomic.Int32
	var unexpected []error
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			<-ready
			err := srv.SubmitToolResults(ctx, chatd.SubmitToolResultsOptions{
				ChatID: chat.ID, UserID: user.ID, ModelConfigID: model.ID,
				Results: []codersdk.ToolResult{{ToolCallID: callID, Output: json.RawMessage(`{"ok":true}`)}},
			})
			if err == nil {
				successes.Add(1)
				return
			}
			var conflict *chatd.ToolResultStatusConflictError
			if errors.As(err, &conflict) && err.Error() == conflict.Error() {
				conflicts.Add(1)
				return
			}
			mu.Lock()
			unexpected = append(unexpected, err)
			mu.Unlock()
		})
	}
	close(ready)
	wg.Wait()
	require.Empty(t, unexpected)
	require.EqualValues(t, 1, successes.Load())
	require.EqualValues(t, n-1, conflicts.Load())
}

func TestCreateWorkspaceTool_EndToEnd(t *testing.T) {
	t.Parallel()
	const (
		instruction      = "Run the workspace checks before reporting completion."
		skillName        = "workspace-checks"
		skillDescription = "Validate the newly created workspace."
		mcpToolName      = "workspace__check"
	)
	ctx := testutil.Context(t, testutil.WaitLong)
	dv := coderdtest.DeploymentValues(t)
	dv.DisableWorkspaceAgentContextSync = true
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: dv, IncludeProvisionerDaemon: true})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	user := coderdtest.CreateFirstUser(t, client)
	expClient := codersdk.NewExperimentalClient(client)

	agentToken := uuid.NewString()
	ver := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
		Parse: echo.ParseComplete, ProvisionPlan: echo.PlanComplete, ProvisionApply: echo.ApplyComplete,
		ProvisionGraph: echo.ProvisionGraphWithAgent(agentToken, func(g *proto.GraphComplete) {
			g.Resources[0].Agents[0].Scripts = []*proto.Script{{DisplayName: "setup", Script: "sleep 5", RunOnStart: true}}
		}),
	})
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, ver.ID)
	tmpl := coderdtest.CreateTemplate(t, client, user.OrganizationID, ver.ID)
	wsName := "chat-ws-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]

	var calls atomic.Int32
	var mu sync.Mutex
	var recorded []recordedOpenAIRequest
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("Create workspace test")
		}
		mu.Lock()
		recorded = append(recorded, recordOpenAIRequest(t, req))
		mu.Unlock()
		if calls.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("create_workspace", fmt.Sprintf(`{"template_id":%q,"name":%q}`, tmpl.ID, wsName)))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Workspace created and ready.")...)
	})
	coderdtest.CreateOpenAICompatChatModel(t, expClient, openAIURL)
	chat, err := expClient.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: user.OrganizationID, Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "Create a workspace."}},
	})
	require.NoError(t, err)

	var wsAgentID uuid.UUID
	require.Eventually(t, func() bool {
		got, err := expClient.GetChat(ctx, chat.ID)
		if err != nil || got.WorkspaceID == nil {
			return false
		}
		ws, err := client.Workspace(ctx, *got.WorkspaceID)
		if err != nil || ws.LatestBuild.Status != codersdk.WorkspaceStatusRunning {
			return false
		}
		for _, r := range ws.LatestBuild.Resources {
			for _, a := range r.Agents {
				wsAgentID = a.ID
			}
		}
		return wsAgentID != uuid.Nil
	}, testutil.WaitLong, testutil.IntervalFast)
	require.EqualValues(t, 1, calls.Load())

	instBody, err := protojson.Marshal(&agentproto.InstructionFileBody{Content: []byte(instruction)})
	require.NoError(t, err)
	skillBody, err := protojson.Marshal(&agentproto.SkillMetaBody{
		Name: skillName, Description: skillDescription,
		Meta: []byte("---\nname: " + skillName + "\ndescription: " + skillDescription + "\n---\nRun workspace checks.\n"),
	})
	require.NoError(t, err)
	schema, err := structpb.NewStruct(map[string]any{"type": "object"})
	require.NoError(t, err)
	mcpBody, err := protojson.Marshal(&agentproto.MCPServerBody{ServerName: "workspace", Tools: []*agentproto.MCPTool{{Name: "check", Description: "Check.", InputSchema: schema}}})
	require.NoError(t, err)
	sysCtx, now := dbauthz.AsSystemRestricted(ctx), dbtime.Now()
	for _, r := range []database.UpsertWorkspaceAgentContextResourceParams{
		{Source: "/workspace/AGENTS.md", BodyKind: database.WorkspaceAgentContextBodyKindInstructionFile, Body: instBody},
		{Source: "/workspace/skills/" + skillName, BodyKind: database.WorkspaceAgentContextBodyKindSkill, Body: skillBody},
		{Source: "workspace", BodyKind: database.WorkspaceAgentContextBodyKindMcpServer, Body: mcpBody},
	} {
		r.WorkspaceAgentID, r.ContentHash, r.SizeBytes, r.Status, r.Now = wsAgentID, []byte(r.Source), int64(len(r.Body)), database.WorkspaceAgentContextResourceStatusOk, now
		_, err = api.Database.UpsertWorkspaceAgentContextResource(sysCtx, r)
		require.NoError(t, err)
	}
	_, err = api.Database.UpsertWorkspaceAgentContextSnapshot(sysCtx, database.UpsertWorkspaceAgentContextSnapshotParams{
		WorkspaceAgentID: wsAgentID, Version: 1, AggregateHash: []byte("created-workspace-context"), ReceivedAt: now,
	})
	require.NoError(t, err)
	_ = agenttest.New(t, client.URL, agentToken)

	var chatRes codersdk.Chat
	require.Eventually(t, func() bool {
		got, err := expClient.GetChat(ctx, chat.ID)
		if err != nil {
			return false
		}
		chatRes = got
		return got.Status == codersdk.ChatStatusWaiting || got.Status == codersdk.ChatStatusError
	}, testutil.WaitLong, testutil.IntervalFast)
	require.Equal(t, codersdk.ChatStatusWaiting, chatRes.Status)
	require.NotNil(t, chatRes.WorkspaceID)
	ws, err := client.Workspace(ctx, *chatRes.WorkspaceID)
	require.NoError(t, err)
	require.Equal(t, wsName, ws.Name)
	var lifecycle codersdk.WorkspaceAgentLifecycle
	for _, r := range ws.LatestBuild.Resources {
		for _, a := range r.Agents {
			lifecycle = a.LifecycleState
		}
	}
	require.Equal(t, codersdk.WorkspaceAgentLifecycleReady, lifecycle)

	msgs, err := expClient.GetChatMessages(ctx, chat.ID, nil)
	require.NoError(t, err)
	require.Len(t, slice.Filter(msgs.Messages, func(m codersdk.ChatMessage) bool { return m.Role == codersdk.ChatMessageRoleUser }), 1)
	var sawCreated bool
	for _, m := range msgs.Messages {
		for _, p := range m.Content {
			if p.Type == codersdk.ChatMessagePartTypeToolResult && p.ToolName == "create_workspace" {
				var out map[string]any
				require.NoError(t, json.Unmarshal(p.Result, &out))
				require.Equal(t, true, out["created"])
				sawCreated = true
			}
		}
	}
	require.True(t, sawCreated)

	mu.Lock()
	reqs := slices.Clone(recorded)
	mu.Unlock()
	require.Len(t, reqs, 2)
	require.False(t, requestHasSystemSubstring(reqs[0], instruction))
	require.NotContains(t, reqs[0].Offered, mcpToolName)
	for _, want := range []string{"<workspace-context>", instruction, "<available-skills>", skillName, skillDescription} {
		require.True(t, requestHasSystemSubstring(reqs[1], want), want)
	}
	require.Contains(t, reqs[1].Offered, mcpToolName)
	var sawInSecond bool
	for _, m := range reqs[1].Messages {
		var out map[string]any
		if m.Role == "tool" && json.Unmarshal([]byte(m.Content), &out) == nil && out["created"] == true {
			sawInSecond = true
		}
	}
	require.True(t, sawInSecond)
}

func TestCreateWorkspaceTool_BindFailureCreatesNoWorkspace(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{Database: failChatBindStore{db}, Pubsub: ps, IncludeProvisionerDaemon: true})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	user := coderdtest.CreateFirstUser(t, client)
	expClient := codersdk.NewExperimentalClient(client)
	ver := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, ver.ID)
	tmpl := coderdtest.CreateTemplate(t, client, user.OrganizationID, ver.ID)

	var calls atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("Bind failure")
		}
		if calls.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("create_workspace", fmt.Sprintf(`{"template_id":%q,"name":"chat-bind-fails"}`, tmpl.ID)))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Workspace creation failed.")...)
	})
	coderdtest.CreateOpenAICompatChatModel(t, expClient, openAIURL)
	chat, err := expClient.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: user.OrganizationID, Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "Create."}},
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		got, err := expClient.GetChat(ctx, chat.ID)
		return err == nil && got.Status == codersdk.ChatStatusWaiting
	}, testutil.WaitLong, testutil.IntervalFast)
	require.Contains(t, string(requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "create_workspace").Result), "bind chat to workspace")
	wss, err := client.Workspaces(ctx, codersdk.WorkspaceFilter{Owner: codersdk.Me})
	require.NoError(t, err)
	require.Empty(t, wss.Workspaces)
}

func TestStartWorkspaceTool_EndToEnd(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: coderdtest.DeploymentValues(t), IncludeProvisionerDaemon: true})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	user := coderdtest.CreateFirstUser(t, client)
	expClient := codersdk.NewExperimentalClient(client)

	ver := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{Parse: echo.ParseComplete, ProvisionPlan: echo.PlanComplete, ProvisionApply: echo.ApplyComplete})
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, ver.ID)
	tmpl := coderdtest.CreateTemplate(t, client, user.OrganizationID, ver.ID)
	owner, err := client.User(ctx, codersdk.Me)
	require.NoError(t, err)
	require.NoError(t, api.Database.UpdateTemplateAccessControlByID(dbauthz.As(ctx, coderdtest.AuthzUserSubject(owner)), database.UpdateTemplateAccessControlByIDParams{ID: tmpl.ID, RequireActiveVersion: true}))

	ws := coderdtest.CreateWorkspace(t, client, tmpl.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, ws.LatestBuild.ID)
	ws = coderdtest.MustTransitionWorkspace(t, client, ws.ID, codersdk.WorkspaceTransitionStart, codersdk.WorkspaceTransitionStop)

	activeVer := coderdtest.UpdateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
		Parse: echo.ParseComplete,
		ProvisionGraph: []*proto.Response{{Type: &proto.Response_Graph{Graph: &proto.GraphComplete{
			Parameters: []*proto.RichParameter{{Name: "region", Type: "string", Required: true}},
		}}}},
	}, tmpl.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, activeVer.ID)
	coderdtest.UpdateActiveTemplateVersion(t, client, tmpl.ID, activeVer.ID)

	var calls atomic.Int32
	var mu sync.Mutex
	var recorded [][]chattest.OpenAIMessage
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("Start workspace")
		}
		mu.Lock()
		recorded = append(recorded, append([]chattest.OpenAIMessage(nil), req.Messages...))
		mu.Unlock()
		switch calls.Add(1) {
		case 1:
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("start_workspace", "{}"))
		case 2:
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("start_workspace", `{"parameters":{"region":"us"}}`))
		default:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Workspace started and ready.")...)
		}
	})
	coderdtest.CreateOpenAICompatChatModel(t, expClient, openAIURL)
	chat, err := expClient.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: user.OrganizationID, WorkspaceID: &ws.ID,
		Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "Start."}},
	})
	require.NoError(t, err)
	var chatRes codersdk.Chat
	require.Eventually(t, func() bool {
		got, err := expClient.GetChat(ctx, chat.ID)
		if err != nil {
			return false
		}
		chatRes = got
		return got.Status == codersdk.ChatStatusWaiting || got.Status == codersdk.ChatStatusError
	}, testutil.WaitSuperLong, testutil.IntervalFast)
	require.Equal(t, codersdk.ChatStatusWaiting, chatRes.Status)
	updatedWS, err := client.Workspace(ctx, ws.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.WorkspaceTransitionStart, updatedWS.LatestBuild.Transition)
	require.Equal(t, activeVer.ID, updatedWS.LatestBuild.TemplateVersionID)

	msgs, err := expClient.GetChatMessages(ctx, chat.ID, nil)
	require.NoError(t, err)
	var results []map[string]any
	for _, m := range msgs.Messages {
		for _, p := range m.Content {
			if p.Type == codersdk.ChatMessagePartTypeToolResult && p.ToolName == "start_workspace" {
				var out map[string]any
				require.NoError(t, json.Unmarshal(p.Result, &out))
				results = append(results, out)
			}
		}
	}
	require.Len(t, results, 2)
	started, rejected := results[0], results[1]
	require.Contains(t, rejected["error"], "retry start_workspace")
	require.Equal(t, tmpl.ID.String(), rejected["template_id"])
	require.Equal(t, true, started["started"])
	require.Equal(t, true, started["updated_to_active_version"])

	mu.Lock()
	reqs := slices.Clone(recorded)
	mu.Unlock()
	require.GreaterOrEqual(t, len(reqs), 3)
	var sawStarted bool
	for _, m := range reqs[2] {
		var out map[string]any
		if m.Role == "tool" && json.Unmarshal([]byte(m.Content), &out) == nil && out["started"] == true {
			sawStarted = true
		}
	}
	require.True(t, sawStarted)
}

func TestStoppedWorkspaceWithPersistedAgentBindingDoesNotBlockChat(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	var calls atomic.Int32
	var mu sync.Mutex
	var recorded []recordedOpenAIRequest
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("Stopped ws")
		}
		mu.Lock()
		recorded = append(recorded, recordOpenAIRequest(t, req))
		mu.Unlock()
		if calls.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("execute", `{"command":"echo hi"}`))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Workspace unavailable.")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
	inactive := newTestServer(t, db, ps, uuid.New())
	chat, err := inactive.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "stopped-ws", ModelConfigID: model.ID,
		WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Run echo hi.")},
	})
	require.NoError(t, err)
	require.NoError(t, inactive.Close())

	build, err := db.GetLatestWorkspaceBuildByWorkspaceID(ctx, ws.ID)
	require.NoError(t, err)
	_, err = db.UpdateChatBuildAgentBinding(ctx, database.UpdateChatBuildAgentBindingParams{
		ID: chat.ID, BuildID: uuid.NullUUID{UUID: build.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
	})
	require.NoError(t, err)
	dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionStop, BuildNumber: 2}).Do()

	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	trap := clock.Trap().NewTimer("chatd", "dial-validation-delay")
	defer trap.Close()
	dialStarted := make(chan struct{})
	var dialCalls atomic.Int32
	_ = newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.Clock = clock
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.AgentConn = func(callCtx context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			dialCalls.Add(1)
			require.Equal(t, dbAgent.ID, agentID)
			close(dialStarted)
			<-callCtx.Done()
			return nil, nil, callCtx.Err()
		}
	})
	timer := trap.MustWait(ctx)
	timer.MustRelease(ctx)
	testutil.TryReceive(ctx, t, dialStarted)
	advanceMockClockBy(ctx, t, clock, timer.Duration)

	done := waitForTerminalChat(ctx, t, db, chat.ID)
	require.Equal(t, database.ChatStatusWaiting, done.Status)
	require.EqualValues(t, 1, dialCalls.Load())
	require.GreaterOrEqual(t, calls.Load(), int32(2))
	mu.Lock()
	reqs := slices.Clone(recorded)
	mu.Unlock()
	require.Contains(t, reqs[0].Offered, "execute")
	require.Contains(t, reqs[0].Offered, "start_workspace")
	require.True(t, openAIMessagesContain(reqs[1].Messages, "workspace has no running agent"))
	res := requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "execute")
	require.True(t, res.IsError)
	require.Contains(t, string(res.Result), "workspace has no running agent")
}
