package chatd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// zeroReader is an io.Reader that produces zero-valued bytes
// without allocating large buffers.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// partSpec describes a single part for buildMultipartResponse.
type partSpec struct {
	contentType string
	data        []byte
}

// buildMultipartResponse constructs a StopDesktopRecordingResponse
// with the given content type/data pairs encoded as multipart/mixed.
func buildMultipartResponse(parts ...partSpec) workspacesdk.StopDesktopRecordingResponse {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		partWriter, _ := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type": {p.contentType},
		})
		_, _ = partWriter.Write(p.data)
	}
	_ = mw.Close()
	return workspacesdk.StopDesktopRecordingResponse{
		Body:        io.NopCloser(bytes.NewReader(buf.Bytes())),
		ContentType: "multipart/mixed; boundary=" + mw.Boundary(),
	}
}

func validRecordingMP4(extra int, fill byte) []byte {
	data := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0x00, 0x00, 0x00, 0x00, 'm', 'p', '4', '1', 'i', 's', 'o', 'm'}
	if extra <= 0 {
		return data
	}
	return append(data, bytes.Repeat([]byte{fill}, extra)...)
}

func validRecordingJPEG(extra int, fill byte) []byte {
	data := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00}
	if extra <= 0 {
		return data
	}
	return append(data, bytes.Repeat([]byte{fill}, extra)...)
}

// createComputerUseParentChild creates a parent chat and a
// computer_use child chat bound to the given workspace/agent.
// Both chats are inserted directly via DB to avoid triggering
// background processing (which would try to call the LLM and
// use the agent connection mock).
func createComputerUseParentChild(
	t *testing.T,
	server *Server,
	user database.User,
	org database.Organization,
	model database.ChatModelConfig,
	workspace database.WorkspaceTable,
	agent database.WorkspaceAgent,
	parentTitle, childTitle string,
) (parent, child database.Chat) {
	t.Helper()

	// Insert the parent chat directly via DB to avoid triggering
	// the server's background processing.
	parent = dbgen.Chat(t, server.db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		WorkspaceID:       uuid.NullUUID{UUID: workspace.ID, Valid: true},
		AgentID:           uuid.NullUUID{UUID: agent.ID, Valid: true},
		LastModelConfigID: model.ID,
		Title:             parentTitle,
		Status:            database.ChatStatusRunning,
	})

	// Insert the child chat directly via DB to avoid triggering
	// the server's background processing (which would try to run
	// the chat without an LLM and get stuck).
	child = dbgen.Chat(t, server.db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		WorkspaceID:       uuid.NullUUID{UUID: workspace.ID, Valid: true},
		AgentID:           uuid.NullUUID{UUID: agent.ID, Valid: true},
		ParentChatID:      uuid.NullUUID{UUID: parent.ID, Valid: true},
		RootChatID:        uuid.NullUUID{UUID: parent.ID, Valid: true},
		LastModelConfigID: model.ID,
		Title:             childTitle,
		Mode:              database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true},
		Status:            database.ChatStatusRunning,
	})

	return parent, child
}

// invokeWaitAgentTool builds the wait_agent tool from the server and
// invokes it with the given child chat ID and timeout.
func invokeWaitAgentTool(
	ctx context.Context,
	t *testing.T,
	server *Server,
	db database.Store,
	parentID uuid.UUID,
	childID uuid.UUID,
	timeoutSeconds int,
) (fantasy.ToolResponse, error) {
	t.Helper()

	// Re-fetch the parent so LastModelConfigID is populated.
	parentChat, err := db.GetChatByID(ctx, parentID)
	require.NoError(t, err)

	tools, err := server.subagentTools(ctx, func() database.Chat { return parentChat }, parentChat.LastModelConfigID)
	require.NoError(t, err)
	tool := findToolByName(tools, "wait_agent")
	require.NotNil(t, tool, "wait_agent tool must be present")

	argsJSON, err := json.Marshal(map[string]any{
		"chat_id":         childID.String(),
		"timeout_seconds": timeoutSeconds,
	})
	require.NoError(t, err)

	return tool.Run(ctx, fantasy.ToolCall{
		ID:    "test-call",
		Name:  "wait_agent",
		Input: string(argsJSON),
	})
}

type recordingTestEnv struct {
	*internalTestEnv
	mockConn  *agentconnmock.MockAgentConn
	workspace database.WorkspaceTable
	agent     database.WorkspaceAgent
}

func newRecordingTestEnv(t *testing.T, opts ...internalTestServerOpt) *recordingTestEnv {
	t.Helper()
	env := newInternalTestEnv(t, opts...)
	ctrl := gomock.NewController(t)
	mockConn := agentconnmock.NewMockAgentConn(ctrl)
	workspace, _, agent := seedWorkspaceBinding(t, env.db, env.user.ID)
	return &recordingTestEnv{
		internalTestEnv: env,
		mockConn:        mockConn,
		workspace:       workspace,
		agent:           agent,
	}
}

func (e *recordingTestEnv) wireMockAgentConn(onAgentID func(uuid.UUID)) {
	e.server.agentConnFn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
		if onAgentID != nil {
			onAgentID(agentID)
		}
		return e.mockConn, func() {}, nil
	}
}

func (e *recordingTestEnv) requireStoredFile(fileID, wantMime string, wantData []byte, wantPrefix string) uuid.UUID {
	e.t.Helper()
	require.NotEmpty(e.t, fileID)
	fileUUID, err := uuid.Parse(fileID)
	require.NoError(e.t, err)
	file, err := e.db.GetChatFileByID(e.ctx, fileUUID)
	require.NoError(e.t, err)
	assert.Equal(e.t, wantMime, file.Mimetype)
	assert.Equal(e.t, wantData, file.Data)
	if wantPrefix != "" {
		assert.True(e.t, strings.HasPrefix(file.Name, wantPrefix),
			"expected name to start with %q, got: %s", wantPrefix, file.Name)
		assert.Equal(e.t, e.user.ID, file.OwnerID)
	}
	return fileUUID
}

// TestWaitAgentRecording covers desktop recording behavior during wait_agent:
// computer_use happy paths (video-only and video+thumbnail), non-computer_use
// chats (no recording attempted), and best-effort handling when start or stop
// fails.
func TestWaitAgentRecording(t *testing.T) {
	t.Parallel()

	fakeMP4 := validRecordingMP4(32, 0xA1)
	fakeMP4Thumb := validRecordingMP4(48, 0xA2)
	fakeThumb := validRecordingJPEG(32, 0xB1)

	tests := []struct {
		name           string
		computerUse    bool
		assistantText  string
		waitIdle       bool
		checkAgentID   bool
		setupMock      func(m *agentconnmock.MockAgentConn)
		wantType       string
		wantVideo      []byte
		wantThumb      []byte
		wantNamePrefix string
	}{
		{
			// Happy-path recording flow: for a computer_use child chat that
			// completes successfully, the recording is stopped, the MP4 is
			// stored in chat_files, and the file ID is returned.
			name:          "ComputerUseVideoOnly",
			computerUse:   true,
			assistantText: "I opened Firefox.",
			waitIdle:      true,
			checkAgentID:  true,
			setupMock: func(m *agentconnmock.MockAgentConn) {
				m.EXPECT().
					StartDesktopRecording(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, req workspacesdk.StartDesktopRecordingRequest) error {
						require.NotEmpty(t, req.RecordingID, "recording ID should be non-empty")
						return nil
					}).
					Times(1)
				m.EXPECT().
					StopDesktopRecording(gomock.Any(), gomock.Any()).
					Return(buildMultipartResponse(partSpec{"video/mp4", fakeMP4}), nil).
					Times(1)
			},
			wantType:       subagentTypeComputerUse,
			wantVideo:      fakeMP4,
			wantNamePrefix: "recording-",
		},
		{
			// Recording flow when the agent produces both video and thumbnail:
			// both file IDs appear in the wait_agent tool response.
			name:          "ComputerUseWithThumbnail",
			computerUse:   true,
			assistantText: "I opened Firefox and took a screenshot.",
			waitIdle:      true,
			checkAgentID:  true,
			setupMock: func(m *agentconnmock.MockAgentConn) {
				m.EXPECT().
					StartDesktopRecording(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, req workspacesdk.StartDesktopRecordingRequest) error {
						require.NotEmpty(t, req.RecordingID)
						return nil
					}).
					Times(1)
				m.EXPECT().
					StopDesktopRecording(gomock.Any(), gomock.Any()).
					Return(buildMultipartResponse(
						partSpec{"video/mp4", fakeMP4Thumb},
						partSpec{"image/jpeg", fakeThumb},
					), nil).
					Times(1)
			},
			wantType:  subagentTypeComputerUse,
			wantVideo: fakeMP4Thumb,
			wantThumb: fakeThumb,
		},
		{
			// When the child chat is NOT a computer_use chat, no recording is
			// attempted: StartDesktopRecording must never be called.
			name:          "NonComputerUseNoRecording",
			computerUse:   false,
			assistantText: "Done.",
			waitIdle:      true,
			setupMock:     func(*agentconnmock.MockAgentConn) {},
			wantType:      subagentTypeGeneral,
		},
		{
			// When StartDesktopRecording returns an error, wait_agent still
			// succeeds and no recording_file_id is produced.
			// StopDesktopRecording must NOT be called since recordingID is
			// cleared on start failure.
			name:          "StartFails",
			computerUse:   true,
			assistantText: "Opened the browser.",
			setupMock: func(m *agentconnmock.MockAgentConn) {
				m.EXPECT().
					StartDesktopRecording(gomock.Any(), gomock.Any()).
					Return(xerrors.New("ffmpeg not found")).
					Times(1)
			},
			wantType: subagentTypeComputerUse,
		},
		{
			// When StopDesktopRecording returns an error, wait_agent still
			// succeeds but no recording_file_id is produced.
			name:          "StopFails",
			computerUse:   true,
			assistantText: "Checked settings.",
			setupMock: func(m *agentconnmock.MockAgentConn) {
				m.EXPECT().
					StartDesktopRecording(gomock.Any(), gomock.Any()).
					Return(nil).
					Times(1)
				m.EXPECT().
					StopDesktopRecording(gomock.Any(), gomock.Any()).
					Return(workspacesdk.StopDesktopRecordingResponse{}, xerrors.New("disk full")).
					Times(1)
			},
			wantType: subagentTypeComputerUse,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := newRecordingTestEnv(t)

			var parent, child database.Chat
			if tt.computerUse {
				parent, child = createComputerUseParentChild(
					t, env.server, env.user, env.org, env.model, env.workspace, env.agent,
					"parent-"+tt.name, "child-"+tt.name,
				)
			} else {
				parent, child = createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
			}

			insertAssistantMessage(t, env.db, child.ID, env.model.ID, tt.assistantText)
			if tt.waitIdle {
				// Wait for background processing triggered by CreateChat to
				// settle before setting up the mock agent connection.
				require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))
			}

			var onAgentID func(uuid.UUID)
			if tt.checkAgentID {
				onAgentID = func(agentID uuid.UUID) {
					require.Equal(t, env.agent.ID, agentID)
				}
			}
			env.wireMockAgentConn(onAgentID)
			setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusWaiting, "")
			tt.setupMock(env.mockConn)

			resp, err := invokeWaitAgentTool(env.ctx, t, env.server, env.db, parent.ID, child.ID, 5)
			require.NoError(t, err)
			require.False(t, resp.IsError, "expected successful response, got: %s", resp.Content)

			var result map[string]any
			require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
			require.Equal(t, tt.wantType, result["type"])

			if tt.wantVideo == nil {
				_, hasRecording := result["recording_file_id"]
				assert.False(t, hasRecording, "expected no recording_file_id")
				return
			}

			storedFileID, ok := result["recording_file_id"].(string)
			require.True(t, ok, "recording_file_id must be present in response")
			fileUUID := env.requireStoredFile(storedFileID, "video/mp4", tt.wantVideo, tt.wantNamePrefix)

			wantParentIDs := []uuid.UUID{fileUUID}
			if tt.wantThumb != nil {
				thumbFileID, ok := result["thumbnail_file_id"].(string)
				require.True(t, ok, "thumbnail_file_id must be present in response")
				thumbUUID := env.requireStoredFile(thumbFileID, "image/jpeg", tt.wantThumb, "")
				wantParentIDs = append(wantParentIDs, thumbUUID)
			}

			parentFiles, err := env.db.GetChatFileMetadataByChatID(env.ctx, parent.ID)
			require.NoError(t, err)
			require.Len(t, parentFiles, len(wantParentIDs))
			for i, wantID := range wantParentIDs {
				assert.Equal(t, wantID, parentFiles[i].ID)
			}

			childFiles, err := env.db.GetChatFileMetadataByChatID(env.ctx, child.ID)
			require.NoError(t, err)
			assert.Empty(t, childFiles)
		})
	}
}

// TestWaitAgentTimeoutLeavesRecordingRunning verifies that when the
// subagent times out, StopDesktopRecording is NOT called. The
// recording is left running on the agent so the next wait_agent
// call continues it seamlessly.
func TestWaitAgentTimeoutLeavesRecordingRunning(t *testing.T) {
	t.Parallel()

	mClock := quartz.NewMock(t)
	env := newRecordingTestEnv(t, withInternalTestServerClock(mClock))

	// Create parent + computer_use child.
	parent, child := createComputerUseParentChild(
		t, env.server, env.user, env.org, env.model, env.workspace, env.agent,
		"parent-timeout", "computer-use-timeout",
	)

	// Set child to running so it never completes.
	setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusRunning, "")

	// Now wire up the mock agent connection.
	env.wireMockAgentConn(nil)

	// Start recording succeeds. StopDesktopRecording must NOT be called on
	// timeout — gomock enforces this: any unexpected call fails the test.
	env.mockConn.EXPECT().
		StartDesktopRecording(gomock.Any(), gomock.Any()).
		Return(nil).
		Times(1)

	// Trap the timeout timer to know when the function has entered
	// its poll loop.
	timerTrap := mClock.Trap().NewTimer("chatd", "subagent_await")

	type toolResult struct {
		resp fantasy.ToolResponse
		err  error
	}
	resultCh := make(chan toolResult, 1)
	go func() {
		resp, runErr := invokeWaitAgentTool(env.ctx, t, env.server, env.db, parent.ID, child.ID, 1)
		resultCh <- toolResult{resp: resp, err: runErr}
	}()

	// Wait for the timer to be created, then release it.
	timerTrap.MustWait(env.ctx).MustRelease(env.ctx)
	timerTrap.Close()

	// Advance past the 1s timeout.
	mClock.Advance(time.Second).MustWait(env.ctx)

	result := testutil.RequireReceive(env.ctx, t, resultCh)
	require.NoError(t, result.err)
	// On timeout the agent is still working, so wait_agent now
	// returns a non-error payload rather than a tool error. The
	// recording is intentionally left running: the gomock controller
	// fails the test if StopDesktopRecording is called.
	require.False(t, result.resp.IsError, "timeout must return a non-error payload, not an error")
	assert.Contains(t, result.resp.Content, `"timed_out":true`)
}

// TestStopAndStoreRecording_EvictsOldestAtCap verifies that storing a
// recording on a chat at the configured file cap evicts the oldest files and
// that a cap of one keeps the recording instead of storing its thumbnail.
func TestStopAndStoreRecording_EvictsOldestAtCap(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		limits         Limits
		maxAttachments int32
	}{
		{name: "Default", maxAttachments: codersdk.DefaultChatMaxAttachmentsPerChat},
		{name: "ConfiguredOne", limits: Limits{MaxAttachmentsPerChat: 1}, maxAttachments: 1},
		{name: "ConfiguredBelowDefault", limits: Limits{MaxAttachmentsPerChat: 3}, maxAttachments: 3},
		{name: "ConfiguredAboveDefault", limits: Limits{MaxAttachmentsPerChat: 60}, maxAttachments: 60},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := newRecordingTestEnv(t, withInternalTestServerLimits(tt.limits))
			parent, _ := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
			existing := make([]uuid.UUID, 0, tt.maxAttachments)
			for i := range tt.maxAttachments {
				file, err := env.db.InsertChatFile(env.ctx, database.InsertChatFileParams{
					OwnerID:        env.user.ID,
					OrganizationID: env.workspace.OrganizationID,
					Name:           fmt.Sprintf("existing-%02d.txt", i),
					Mimetype:       "text/plain",
					Data:           []byte("existing"),
				})
				require.NoError(t, err)
				rejected, err := env.db.LinkChatFiles(env.ctx, database.LinkChatFilesParams{
					ChatID:       parent.ID,
					MaxFileLinks: tt.maxAttachments,
					FileIds:      []uuid.UUID{file.ID},
				})
				require.NoError(t, err)
				require.Zero(t, rejected)
				existing = append(existing, file.ID)
			}

			env.mockConn.EXPECT().
				StopDesktopRecording(gomock.Any(), gomock.Any()).
				Return(buildMultipartResponse(
					partSpec{"video/mp4", validRecordingMP4(1000, 0xDE)},
					partSpec{"image/jpeg", validRecordingJPEG(492, 0xD8)},
				), nil).
				Times(1)

			result := env.server.stopAndStoreRecording(
				env.ctx, env.mockConn, uuid.New().String(), parent.ID, env.user.ID,
				uuid.NullUUID{UUID: env.workspace.ID, Valid: true},
			)

			require.NotEmpty(t, result.recordingFileID)
			_, err := env.db.GetChatFileByID(env.ctx, uuid.MustParse(result.recordingFileID))
			require.NoError(t, err, "the returned recording must still exist")
			evicted := 2
			if tt.maxAttachments == 1 {
				evicted = 1
				assert.Empty(t, result.thumbnailFileID, "no second slot for a thumbnail")
			} else {
				assert.NotEmpty(t, result.thumbnailFileID)
			}
			for i, id := range existing {
				_, err := env.db.GetChatFileByID(env.ctx, id)
				if i < evicted {
					require.ErrorIs(t, err, sql.ErrNoRows, "file %d should be evicted", i)
				} else {
					require.NoError(t, err, "file %d should be kept", i)
				}
			}
		})
	}
}

// TestStopAndStoreRecording_LimitsConcurrentUploads verifies that no more
// than the configured number of recordings are stopped and stored at once.
func TestStopAndStoreRecording_LimitsConcurrentUploads(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		limits      Limits
		maxInFlight int
	}{
		{name: "Default", maxInFlight: codersdk.DefaultChatMaxConcurrentRecordingUploads},
		{name: "ConfiguredOne", limits: Limits{MaxConcurrentRecordingUploads: 1}, maxInFlight: 1},
		{name: "ConfiguredTwo", limits: Limits{MaxConcurrentRecordingUploads: 2}, maxInFlight: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := newInternalTestEnv(t, withInternalTestServerLimits(tt.limits))
			calls := tt.maxInFlight + 1
			entered := make(chan struct{}, calls)
			release := make(chan struct{})
			ctrl := gomock.NewController(t)
			mockConn := agentconnmock.NewMockAgentConn(ctrl)
			mockConn.EXPECT().
				StopDesktopRecording(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, _ workspacesdk.StopDesktopRecordingRequest) (workspacesdk.StopDesktopRecordingResponse, error) {
					entered <- struct{}{}
					select {
					case <-release:
					case <-ctx.Done():
					}
					return workspacesdk.StopDesktopRecordingResponse{}, xerrors.New("recording released")
				}).
				Times(calls)

			ctx := testutil.Context(t, testutil.WaitLong)
			done := make(chan struct{}, calls)
			for range calls {
				go func(ctx context.Context) {
					env.server.stopAndStoreRecording(ctx, mockConn, uuid.NewString(), uuid.New(), uuid.New(), uuid.NullUUID{})
					done <- struct{}{}
				}(ctx)
			}

			for range tt.maxInFlight {
				testutil.TryReceive(ctx, t, entered)
			}
			require.Never(t, func() bool { return len(entered) > 0 },
				testutil.IntervalMedium, testutil.IntervalFast,
				"a call must wait while %d uploads are in flight", tt.maxInFlight)

			testutil.RequireSend(ctx, t, release, struct{}{})
			testutil.TryReceive(ctx, t, entered)
			close(release)
			for range calls {
				testutil.TryReceive(ctx, t, done)
			}
		})
	}
}

// TestStopAndStoreRecording_CanceledWhileWaitingForUpload verifies that a call
// waiting for an upload slot gives up when its context is canceled.
func TestStopAndStoreRecording_CanceledWhileWaitingForUpload(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t, withInternalTestServerLimits(Limits{MaxConcurrentRecordingUploads: 1}))
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	ctrl := gomock.NewController(t)
	mockConn := agentconnmock.NewMockAgentConn(ctrl)
	mockConn.EXPECT().
		StopDesktopRecording(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, workspacesdk.StopDesktopRecordingRequest) (workspacesdk.StopDesktopRecordingResponse, error) {
			entered <- struct{}{}
			<-release
			return workspacesdk.StopDesktopRecordingResponse{}, xerrors.New("recording released")
		}).
		Times(1)

	ctx := testutil.Context(t, testutil.WaitLong)
	holderDone := make(chan struct{})
	go func(ctx context.Context) {
		defer close(holderDone)
		env.server.stopAndStoreRecording(ctx, mockConn, uuid.NewString(), uuid.New(), uuid.New(), uuid.NullUUID{})
	}(ctx)
	testutil.TryReceive(ctx, t, entered)

	waitCtx, cancel := context.WithCancel(ctx)
	cancel()
	result := env.server.stopAndStoreRecording(waitCtx, mockConn, uuid.NewString(), uuid.New(), uuid.New(), uuid.NullUUID{})
	require.Equal(t, recordingResult{}, result)

	close(release)
	testutil.TryReceive(ctx, t, holderDone)
}

// TestStopAndStoreRecording verifies storing multipart responses from
// StopDesktopRecording across video+thumbnail, video-only, mismatched bytes,
// and download failure cases.
func TestStopAndStoreRecording(t *testing.T) {
	t.Parallel()

	videoData := validRecordingMP4(1000, 0xDE)
	videoOnlyData := validRecordingMP4(1000, 0xCC)
	thumbData := validRecordingJPEG(492, 0xD8)

	tests := []struct {
		name      string
		resp      workspacesdk.StopDesktopRecordingResponse
		respErr   error
		wantVideo []byte
		wantThumb []byte
	}{
		{
			// A multipart response containing both a video/mp4 part and an
			// image/jpeg part stores both files with correct mimetypes.
			name: "WithThumbnail",
			resp: buildMultipartResponse(
				partSpec{"video/mp4", videoData},
				partSpec{"image/jpeg", thumbData},
			),
			wantVideo: videoData,
			wantThumb: thumbData,
		},
		{
			// A multipart response with only a video/mp4 part stores the
			// recording and leaves thumbnailFileID empty.
			name:      "VideoOnly",
			resp:      buildMultipartResponse(partSpec{"video/mp4", videoOnlyData}),
			wantVideo: videoOnlyData,
		},
		{
			// A part labeled video/mp4 is skipped when its bytes do not sniff
			// as MP4.
			name: "MismatchedVideoBytesSkipped",
			resp: buildMultipartResponse(partSpec{"video/mp4", validRecordingJPEG(32, 0x44)}),
		},
		{
			// When StopDesktopRecording returns an error, stopAndStoreRecording
			// returns an empty recordingResult without panicking.
			name:    "DownloadFailure",
			respErr: xerrors.New("network error"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := newRecordingTestEnv(t)
			parent, _ := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)

			env.mockConn.EXPECT().
				StopDesktopRecording(gomock.Any(), gomock.Any()).
				Return(tt.resp, tt.respErr).
				Times(1)

			result := env.server.stopAndStoreRecording(
				env.ctx, env.mockConn, uuid.New().String(), parent.ID, env.user.ID,
				uuid.NullUUID{UUID: env.workspace.ID, Valid: true},
			)

			if tt.wantVideo != nil {
				env.requireStoredFile(result.recordingFileID, "video/mp4", tt.wantVideo, "")
			} else {
				assert.Empty(t, result.recordingFileID)
			}
			if tt.wantThumb != nil {
				env.requireStoredFile(result.thumbnailFileID, "image/jpeg", tt.wantThumb, "")
			} else {
				assert.Empty(t, result.thumbnailFileID)
			}
			if tt.wantVideo == nil && tt.wantThumb == nil && tt.respErr == nil {
				parentFiles, err := env.db.GetChatFileMetadataByChatID(env.ctx, parent.ID)
				require.NoError(t, err)
				assert.Empty(t, parentFiles)
			}
		})
	}
}

type streamedPart struct {
	contentType string
	data        io.Reader
}

// Use a pipe to avoid buffering the multipart response in the test helper.
func streamRecordingParts(t *testing.T, parts ...streamedPart) (io.Reader, string) {
	t.Helper()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pr.Close() })
	mw := multipart.NewWriter(pw)
	go func() {
		for _, p := range parts {
			w, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {p.contentType}})
			if err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			if _, err := io.Copy(w, p.data); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		_ = pw.CloseWithError(mw.Close())
	}()
	return pr, mw.Boundary()
}

func TestReadRecordingParts(t *testing.T) {
	t.Parallel()

	video := validRecordingMP4(512, 0x01)
	otherVideo := validRecordingMP4(512, 0x02)
	thumb := validRecordingJPEG(492, 0x22)
	otherThumb := validRecordingJPEG(492, 0x33)
	largeVideo := validRecordingMP4(1<<20, 0x44)
	largeThumb := validRecordingJPEG(1<<20, 0x55)
	midVideo := validRecordingMP4(int(workspacesdk.MaxThumbnailSize), 0x66)
	limitThumb := bytes.Repeat([]byte{0x77}, workspacesdk.MaxThumbnailSize)
	unknown := make([]byte, 256)
	zeros := func(n int) io.Reader { return io.LimitReader(zeroReader{}, int64(n)) }

	tests := []struct {
		name          string
		canceled      bool
		parts         []streamedPart
		wantVideo     []byte
		wantThumbnail []byte
	}{
		{
			name: "VideoAndThumbnail",
			parts: []streamedPart{
				{"video/mp4", bytes.NewReader(video)},
				{"image/jpeg", bytes.NewReader(thumb)},
				{"application/octet-stream", bytes.NewReader(unknown)},
			},
			wantVideo:     video,
			wantThumbnail: thumb,
		},
		{
			name: "PartsAboveUnknownTypeLimit",
			parts: []streamedPart{
				{"video/mp4", bytes.NewReader(largeVideo)},
				{"image/jpeg", bytes.NewReader(largeThumb)},
			},
			wantVideo:     largeVideo,
			wantThumbnail: largeThumb,
		},
		{
			name:      "VideoAboveThumbnailLimit",
			parts:     []streamedPart{{"video/mp4", bytes.NewReader(midVideo)}},
			wantVideo: midVideo,
		},
		{
			name: "ThumbnailAtLimit",
			parts: []streamedPart{
				{"video/mp4", bytes.NewReader(video)},
				{"image/jpeg", bytes.NewReader(limitThumb)},
			},
			wantVideo:     video,
			wantThumbnail: limitThumb,
		},
		{
			name:  "OversizedVideo",
			parts: []streamedPart{{"video/mp4", zeros(workspacesdk.MaxRecordingSize + 1)}},
		},
		{
			name: "OversizedThumbnailKeepsVideo",
			parts: []streamedPart{
				{"video/mp4", bytes.NewReader(video)},
				{"image/jpeg", zeros(workspacesdk.MaxThumbnailSize + 1)},
			},
			wantVideo: video,
		},
		{
			name:  "EmptyVideo",
			parts: []streamedPart{{"video/mp4", bytes.NewReader(nil)}},
		},
		{
			name: "DuplicateVideoKeepsFirst",
			parts: []streamedPart{
				{"video/mp4", bytes.NewReader(video)},
				{"video/mp4", bytes.NewReader(otherVideo)},
			},
			wantVideo: video,
		},
		{
			name: "DuplicateThumbnailKeepsFirst",
			parts: []streamedPart{
				{"image/jpeg", bytes.NewReader(thumb)},
				{"image/jpeg", bytes.NewReader(otherThumb)},
			},
			wantThumbnail: thumb,
		},
		{
			name: "UnknownPartSkipped",
			parts: []streamedPart{
				{"application/octet-stream", bytes.NewReader(unknown)},
				{"video/mp4", bytes.NewReader(video)},
			},
			wantVideo: video,
		},
		{
			name: "ReadsAtMostTwoParts",
			parts: []streamedPart{
				{"application/octet-stream", bytes.NewReader(unknown)},
				{"application/octet-stream", bytes.NewReader(unknown)},
				{"video/mp4", bytes.NewReader(video)},
			},
		},
		{
			name: "ReadErrorDropsPartialPart",
			parts: []streamedPart{
				{"video/mp4", bytes.NewReader(video)},
				{"image/jpeg", io.MultiReader(bytes.NewReader(thumb), iotest.ErrReader(xerrors.New("connection lost")))},
			},
			wantVideo: video,
		},
		{
			name:     "CanceledContext",
			canceled: true,
			parts:    []streamedPart{{"video/mp4", bytes.NewReader(video)}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
			defer cancel()
			if tt.canceled {
				cancel()
			}
			body, boundary := streamRecordingParts(t, tt.parts...)
			video, thumbnail := readRecordingParts(ctx, slogtest.Make(t, nil), body, boundary)
			require.Equal(t, tt.wantVideo, video)
			require.Equal(t, tt.wantThumbnail, thumbnail)
		})
	}
}

func TestRecordingBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		contentType  string
		wantBoundary string
		wantOK       bool
		wantLogs     []string
	}{
		{
			name:     "Empty",
			wantLogs: []string{"failed to parse content type from recording response"},
		},
		{
			name:        "MissingBoundary",
			contentType: "multipart/mixed",
			wantLogs:    []string{"missing boundary in recording response content type"},
		},
		{
			name:         "Valid",
			contentType:  "multipart/mixed; boundary=abc123",
			wantBoundary: "abc123",
			wantOK:       true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sink := testutil.NewFakeSink(t)
			boundary, ok := recordingBoundary(testutil.Context(t, testutil.WaitShort), sink.Logger(), tt.contentType)
			require.Equal(t, tt.wantBoundary, boundary)
			require.Equal(t, tt.wantOK, ok)
			var logs []string
			for _, e := range sink.Entries() {
				logs = append(logs, e.Message)
			}
			require.Equal(t, tt.wantLogs, logs)
		})
	}
}
