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
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type partSpec struct {
	contentType string
	data        []byte
}

func buildMultipartResponse(parts ...partSpec) workspacesdk.StopDesktopRecordingResponse {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		w, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {p.contentType}})
		_, _ = w.Write(p.data)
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

func createComputerUseParentChild(t *testing.T, server *Server, user database.User, org database.Organization, model database.ChatModelConfig, ws database.WorkspaceTable, agent database.WorkspaceAgent, parentTitle, childTitle string) (parent, child database.Chat) {
	t.Helper()
	parent = dbgen.Chat(t, server.db, database.Chat{
		OrganizationID: org.ID, OwnerID: user.ID,
		WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true},
		LastModelConfigID: model.ID, Title: parentTitle, Status: database.ChatStatusRunning,
	})
	child = dbgen.Chat(t, server.db, database.Chat{
		OrganizationID: org.ID, OwnerID: user.ID,
		WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true},
		ParentChatID: uuid.NullUUID{UUID: parent.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: parent.ID, Valid: true},
		LastModelConfigID: model.ID, Title: childTitle,
		Mode: database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true}, Status: database.ChatStatusRunning,
	})
	return parent, child
}

func invokeWaitAgentTool(ctx context.Context, t *testing.T, server *Server, db database.Store, parentID, childID uuid.UUID, timeoutSeconds int) (fantasy.ToolResponse, error) {
	t.Helper()
	parentChat, err := db.GetChatByID(ctx, parentID)
	require.NoError(t, err)
	tools, err := server.subagentTools(ctx, func() database.Chat { return parentChat }, parentChat.LastModelConfigID)
	require.NoError(t, err)
	tool := findToolByName(tools, "wait_agent")
	require.NotNil(t, tool)
	argsJSON, err := json.Marshal(map[string]any{"chat_id": childID.String(), "timeout_seconds": timeoutSeconds})
	require.NoError(t, err)
	return tool.Run(ctx, fantasy.ToolCall{ID: "test-call", Name: "wait_agent", Input: string(argsJSON)})
}

func TestWaitAgentRecording(t *testing.T) {
	t.Parallel()
	mp4 := validRecordingMP4(32, 0xA1)
	thumb := validRecordingJPEG(32, 0xB1)

	for _, tc := range []struct {
		name        string
		computerUse bool
		setupMock   func(t *testing.T, mc *agentconnmock.MockAgentConn)
		wantType    string
		wantVideo   []byte
		wantThumb   []byte
	}{
		{
			name: "VideoOnly", computerUse: true, wantType: subagentTypeComputerUse, wantVideo: mp4,
			setupMock: func(t *testing.T, mc *agentconnmock.MockAgentConn) {
				mc.EXPECT().StartDesktopRecording(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r workspacesdk.StartDesktopRecordingRequest) error {
					require.NotEmpty(t, r.RecordingID)
					return nil
				}).Times(1)
				mc.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).Return(buildMultipartResponse(partSpec{"video/mp4", mp4}), nil).Times(1)
			},
		},
		{
			name: "VideoAndThumbnail", computerUse: true, wantType: subagentTypeComputerUse, wantVideo: mp4, wantThumb: thumb,
			setupMock: func(t *testing.T, mc *agentconnmock.MockAgentConn) {
				mc.EXPECT().StartDesktopRecording(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				mc.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).Return(buildMultipartResponse(partSpec{"video/mp4", mp4}, partSpec{"image/jpeg", thumb}), nil).Times(1)
			},
		},
		{
			name: "NonComputerUseNoRecording", computerUse: false, wantType: subagentTypeGeneral,
			setupMock: func(_ *testing.T, _ *agentconnmock.MockAgentConn) {},
		},
		{
			name: "StartFails", computerUse: true, wantType: subagentTypeComputerUse,
			setupMock: func(_ *testing.T, mc *agentconnmock.MockAgentConn) {
				mc.EXPECT().StartDesktopRecording(gomock.Any(), gomock.Any()).Return(xerrors.New("ffmpeg not found")).Times(1)
			},
		},
		{
			name: "StopFails", computerUse: true, wantType: subagentTypeComputerUse,
			setupMock: func(_ *testing.T, mc *agentconnmock.MockAgentConn) {
				mc.EXPECT().StartDesktopRecording(gomock.Any(), gomock.Any()).Return(nil).Times(1)
				mc.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).Return(workspacesdk.StopDesktopRecordingResponse{}, xerrors.New("disk full")).Times(1)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := chatdTestContext(t)
			mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			user, org, model := seedInternalChatDeps(t, db)
			server := newInternalTestServer(t, db, ps)

			var parent, child database.Chat
			var expectedAgentID uuid.UUID
			if tc.computerUse {
				ws, _, ag := seedWorkspaceBinding(t, db, user.ID)
				expectedAgentID = ag.ID
				parent, child = createComputerUseParentChild(t, server, user, org, model, ws, ag, "parent-"+tc.name, "child-"+tc.name)
			} else {
				parent, child = createParentChildChats(ctx, t, server, user, org, model)
			}
			require.NoError(t, WaitUntilIdleForTest(ctx, server))
			server.agentConnFn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				if expectedAgentID != uuid.Nil {
					require.Equal(t, expectedAgentID, agentID)
				}
				return mockConn, func() {}, nil
			}
			insertAssistantMessage(t, db, child.ID, model.ID, "Done.")
			setChatStatus(ctx, t, db, child.ID, database.ChatStatusWaiting, "")
			tc.setupMock(t, mockConn)

			resp, err := invokeWaitAgentTool(ctx, t, server, db, parent.ID, child.ID, 5)
			require.NoError(t, err)
			require.False(t, resp.IsError, resp.Content)

			var res map[string]any
			require.NoError(t, json.Unmarshal([]byte(resp.Content), &res))
			require.Equal(t, tc.wantType, res["type"])

			wantCount := 0
			if tc.wantVideo != nil {
				wantCount++
				id, ok := res["recording_file_id"].(string)
				require.True(t, ok)
				f, err := db.GetChatFileByID(ctx, uuid.MustParse(id))
				require.NoError(t, err)
				assert.Equal(t, "video/mp4", f.Mimetype)
				assert.True(t, strings.HasPrefix(f.Name, "recording-"))
				assert.Equal(t, user.ID, f.OwnerID)
				assert.Equal(t, tc.wantVideo, f.Data)
			} else {
				assert.NotContains(t, res, "recording_file_id")
			}
			if tc.wantThumb != nil {
				wantCount++
				id, ok := res["thumbnail_file_id"].(string)
				require.True(t, ok)
				f, err := db.GetChatFileByID(ctx, uuid.MustParse(id))
				require.NoError(t, err)
				assert.Equal(t, "image/jpeg", f.Mimetype)
				assert.Equal(t, tc.wantThumb, f.Data)
			}
			parentFiles, err := db.GetChatFileMetadataByChatID(ctx, parent.ID)
			require.NoError(t, err)
			require.Len(t, parentFiles, wantCount)
			childFiles, err := db.GetChatFileMetadataByChatID(ctx, child.ID)
			require.NoError(t, err)
			assert.Empty(t, childFiles)
		})
	}

	t.Run("TimeoutLeavesRecordingRunning", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		mClock := quartz.NewMock(t)
		ctx := chatdTestContext(t)
		mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		server := newInternalTestServer(t, db, ps, withInternalTestServerClock(mClock))
		user, org, model := seedInternalChatDeps(t, db)
		ws, _, ag := seedWorkspaceBinding(t, db, user.ID)
		parent, child := createComputerUseParentChild(t, server, user, org, model, ws, ag, "parent-timeout", "child-timeout")
		setChatStatus(ctx, t, db, child.ID, database.ChatStatusRunning, "")
		server.agentConnFn = func(_ context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			return mockConn, func() {}, nil
		}
		mockConn.EXPECT().StartDesktopRecording(gomock.Any(), gomock.Any()).Return(nil).Times(1)

		timerTrap := mClock.Trap().NewTimer("chatd", "subagent_await")
		type toolRes struct {
			resp fantasy.ToolResponse
			err  error
		}
		ch := make(chan toolRes, 1)
		go func() {
			r, err := invokeWaitAgentTool(ctx, t, server, db, parent.ID, child.ID, 1)
			ch <- toolRes{r, err}
		}()
		timerTrap.MustWait(ctx).MustRelease(ctx)
		timerTrap.Close()
		mClock.Advance(time.Second).MustWait(ctx)

		got := testutil.RequireReceive(ctx, t, ch)
		require.NoError(t, got.err)
		require.False(t, got.resp.IsError)
		assert.Contains(t, got.resp.Content, `"timed_out":true`)
	})
}

func TestStopAndStoreRecording(t *testing.T) {
	t.Parallel()
	mp4 := validRecordingMP4(1000, 0xDE)
	thumb := validRecordingJPEG(492, 0xD8)

	for _, tc := range []struct {
		name      string
		resp      workspacesdk.StopDesktopRecordingResponse
		err       error
		wantVideo []byte
		wantThumb []byte
	}{
		{"WithThumbnail", buildMultipartResponse(partSpec{"video/mp4", mp4}, partSpec{"image/jpeg", thumb}), nil, mp4, thumb},
		{"VideoOnly", buildMultipartResponse(partSpec{"video/mp4", mp4}), nil, mp4, nil},
		{"MismatchedVideoSkipped", buildMultipartResponse(partSpec{"video/mp4", validRecordingJPEG(32, 0x44)}), nil, nil, nil},
		{"DownloadFailure", workspacesdk.StopDesktopRecordingResponse{}, xerrors.New("network error"), nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := chatdTestContext(t)
			mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			user, org, model := seedInternalChatDeps(t, db)
			ws, _, _ := seedWorkspaceBinding(t, db, user.ID)
			server := newInternalTestServer(t, db, ps)
			parent, _ := createParentChildChats(ctx, t, server, user, org, model)
			mockConn.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).Return(tc.resp, tc.err).Times(1)

			res := server.stopAndStoreRecording(ctx, mockConn, uuid.NewString(), parent.ID, user.ID, uuid.NullUUID{UUID: ws.ID, Valid: true})
			if tc.wantVideo != nil {
				f, err := db.GetChatFileByID(ctx, uuid.MustParse(res.recordingFileID))
				require.NoError(t, err)
				assert.Equal(t, "video/mp4", f.Mimetype)
				assert.Equal(t, tc.wantVideo, f.Data)
			} else {
				assert.Empty(t, res.recordingFileID)
			}
			if tc.wantThumb != nil {
				f, err := db.GetChatFileByID(ctx, uuid.MustParse(res.thumbnailFileID))
				require.NoError(t, err)
				assert.Equal(t, "image/jpeg", f.Mimetype)
				assert.Equal(t, tc.wantThumb, f.Data)
			} else {
				assert.Empty(t, res.thumbnailFileID)
			}
		})
	}

	for _, tc := range []struct {
		name           string
		limits         Limits
		maxAttachments int32
	}{
		{"EvictDefault", Limits{}, codersdk.DefaultChatMaxAttachmentsPerChat},
		{"EvictOne", Limits{MaxAttachmentsPerChat: 1}, 1},
		{"EvictBelowDefault", Limits{MaxAttachmentsPerChat: 3}, 3},
		{"EvictAboveDefault", Limits{MaxAttachmentsPerChat: 60}, 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := chatdTestContext(t)
			mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			user, org, model := seedInternalChatDeps(t, db)
			ws, _, _ := seedWorkspaceBinding(t, db, user.ID)
			server := newInternalTestServer(t, db, ps, withInternalTestServerLimits(tc.limits))
			parent, _ := createParentChildChats(ctx, t, server, user, org, model)

			existing := make([]uuid.UUID, 0, tc.maxAttachments)
			for i := range tc.maxAttachments {
				f, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
					OwnerID: user.ID, OrganizationID: ws.OrganizationID,
					Name: fmt.Sprintf("existing-%02d.txt", i), Mimetype: "text/plain", Data: []byte("existing"),
				})
				require.NoError(t, err)
				rej, err := db.LinkChatFiles(ctx, database.LinkChatFilesParams{ChatID: parent.ID, MaxFileLinks: tc.maxAttachments, FileIds: []uuid.UUID{f.ID}})
				require.NoError(t, err)
				require.Zero(t, rej)
				existing = append(existing, f.ID)
			}
			mockConn.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).Return(buildMultipartResponse(partSpec{"video/mp4", mp4}, partSpec{"image/jpeg", thumb}), nil).Times(1)

			res := server.stopAndStoreRecording(ctx, mockConn, uuid.NewString(), parent.ID, user.ID, uuid.NullUUID{UUID: ws.ID, Valid: true})
			require.NotEmpty(t, res.recordingFileID)
			_, err := db.GetChatFileByID(ctx, uuid.MustParse(res.recordingFileID))
			require.NoError(t, err)
			evicted := 2
			if tc.maxAttachments == 1 {
				evicted = 1
				assert.Empty(t, res.thumbnailFileID)
			} else {
				assert.NotEmpty(t, res.thumbnailFileID)
			}
			for i, id := range existing {
				_, err := db.GetChatFileByID(ctx, id)
				if i < evicted {
					require.ErrorIs(t, err, sql.ErrNoRows)
				} else {
					require.NoError(t, err)
				}
			}
		})
	}

	for _, tc := range []struct {
		name        string
		limits      Limits
		maxInFlight int
	}{
		{"ConcurrentDefault", Limits{}, codersdk.DefaultChatMaxConcurrentRecordingUploads},
		{"ConcurrentOne", Limits{MaxConcurrentRecordingUploads: 1}, 1},
		{"ConcurrentTwo", Limits{MaxConcurrentRecordingUploads: 2}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			server := newInternalTestServer(t, db, ps, withInternalTestServerLimits(tc.limits))
			calls := tc.maxInFlight + 1
			entered, release, done := make(chan struct{}, calls), make(chan struct{}), make(chan struct{}, calls)
			mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			mockConn.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ workspacesdk.StopDesktopRecordingRequest) (workspacesdk.StopDesktopRecordingResponse, error) {
				entered <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
				}
				return workspacesdk.StopDesktopRecordingResponse{}, xerrors.New("released")
			}).Times(calls)

			ctx := testutil.Context(t, testutil.WaitLong)
			for range calls {
				go func() {
					server.stopAndStoreRecording(ctx, mockConn, uuid.NewString(), uuid.New(), uuid.New(), uuid.NullUUID{})
					done <- struct{}{}
				}()
			}
			for range tc.maxInFlight {
				testutil.TryReceive(ctx, t, entered)
			}
			require.Never(t, func() bool { return len(entered) > 0 }, testutil.IntervalMedium, testutil.IntervalFast)
			testutil.RequireSend(ctx, t, release, struct{}{})
			testutil.TryReceive(ctx, t, entered)
			close(release)
			for range calls {
				testutil.TryReceive(ctx, t, done)
			}
		})
	}

	t.Run("CanceledWhileWaitingForUpload", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		server := newInternalTestServer(t, db, ps, withInternalTestServerLimits(Limits{MaxConcurrentRecordingUploads: 1}))
		entered, release, holderDone := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
		mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		mockConn.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, workspacesdk.StopDesktopRecordingRequest) (workspacesdk.StopDesktopRecordingResponse, error) {
			entered <- struct{}{}
			<-release
			return workspacesdk.StopDesktopRecordingResponse{}, xerrors.New("released")
		}).Times(1)

		ctx := testutil.Context(t, testutil.WaitLong)
		go func() {
			defer close(holderDone)
			server.stopAndStoreRecording(ctx, mockConn, uuid.NewString(), uuid.New(), uuid.New(), uuid.NullUUID{})
		}()
		testutil.TryReceive(ctx, t, entered)

		waitCtx, cancel := context.WithCancel(ctx)
		cancel()
		require.Equal(t, recordingResult{}, server.stopAndStoreRecording(waitCtx, mockConn, uuid.NewString(), uuid.New(), uuid.New(), uuid.NullUUID{}))
		close(release)
		testutil.TryReceive(ctx, t, holderDone)
	})
}

type streamedPart struct {
	contentType string
	data        io.Reader
}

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

func TestReadRecordingPartsAndBoundary(t *testing.T) {
	t.Parallel()
	video, otherVideo := validRecordingMP4(512, 0x01), validRecordingMP4(512, 0x02)
	thumb, otherThumb := validRecordingJPEG(492, 0x22), validRecordingJPEG(492, 0x33)
	largeVideo, largeThumb := validRecordingMP4(1<<20, 0x44), validRecordingJPEG(1<<20, 0x55)
	midVideo := validRecordingMP4(int(workspacesdk.MaxThumbnailSize), 0x66)
	limitThumb := bytes.Repeat([]byte{0x77}, workspacesdk.MaxThumbnailSize)
	unknown := make([]byte, 256)
	zeros := func(n int) io.Reader { return io.LimitReader(zeroReader{}, int64(n)) }
	br := func(b []byte) io.Reader { return bytes.NewReader(b) }

	for _, tc := range []struct {
		name          string
		canceled      bool
		parts         []streamedPart
		wantVideo     []byte
		wantThumbnail []byte
	}{
		{"VideoAndThumbnail", false, []streamedPart{{"video/mp4", br(video)}, {"image/jpeg", br(thumb)}, {"application/octet-stream", br(unknown)}}, video, thumb},
		{"AboveUnknownLimit", false, []streamedPart{{"video/mp4", br(largeVideo)}, {"image/jpeg", br(largeThumb)}}, largeVideo, largeThumb},
		{"VideoAboveThumbLimit", false, []streamedPart{{"video/mp4", br(midVideo)}}, midVideo, nil},
		{"ThumbAtLimit", false, []streamedPart{{"video/mp4", br(video)}, {"image/jpeg", br(limitThumb)}}, video, limitThumb},
		{"OversizedVideo", false, []streamedPart{{"video/mp4", zeros(workspacesdk.MaxRecordingSize + 1)}}, nil, nil},
		{"OversizedThumbKeepsVideo", false, []streamedPart{{"video/mp4", br(video)}, {"image/jpeg", zeros(workspacesdk.MaxThumbnailSize + 1)}}, video, nil},
		{"EmptyVideo", false, []streamedPart{{"video/mp4", br(nil)}}, nil, nil},
		{"DupVideoKeepsFirst", false, []streamedPart{{"video/mp4", br(video)}, {"video/mp4", br(otherVideo)}}, video, nil},
		{"DupThumbKeepsFirst", false, []streamedPart{{"image/jpeg", br(thumb)}, {"image/jpeg", br(otherThumb)}}, nil, thumb},
		{"UnknownSkipped", false, []streamedPart{{"application/octet-stream", br(unknown)}, {"video/mp4", br(video)}}, video, nil},
		{"ReadsAtMostTwoParts", false, []streamedPart{{"application/octet-stream", br(unknown)}, {"application/octet-stream", br(unknown)}, {"video/mp4", br(video)}}, nil, nil},
		{"ReadErrDropsPartial", false, []streamedPart{{"video/mp4", br(video)}, {"image/jpeg", io.MultiReader(br(thumb), iotest.ErrReader(xerrors.New("lost")))}}, video, nil},
		{"CanceledContext", true, []streamedPart{{"video/mp4", br(video)}}, nil, nil},
	} {
		t.Run("Parts/"+tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
			defer cancel()
			if tc.canceled {
				cancel()
			}
			body, boundary := streamRecordingParts(t, tc.parts...)
			v, th := readRecordingParts(ctx, slogtest.Make(t, nil), body, boundary)
			require.Equal(t, tc.wantVideo, v)
			require.Equal(t, tc.wantThumbnail, th)
		})
	}

	for _, tc := range []struct {
		name, ct, wantBoundary string
		wantOK                 bool
		wantLogs               []string
	}{
		{"Empty", "", "", false, []string{"failed to parse content type from recording response"}},
		{"MissingBoundary", "multipart/mixed", "", false, []string{"missing boundary in recording response content type"}},
		{"Valid", "multipart/mixed; boundary=abc123", "abc123", true, nil},
	} {
		t.Run("Boundary/"+tc.name, func(t *testing.T) {
			t.Parallel()
			sink := testutil.NewFakeSink(t)
			b, ok := recordingBoundary(testutil.Context(t, testutil.WaitShort), sink.Logger(), tc.ct)
			require.Equal(t, tc.wantBoundary, b)
			require.Equal(t, tc.wantOK, ok)
			var logs []string
			for _, e := range sink.Entries() {
				logs = append(logs, e.Message)
			}
			require.Equal(t, tc.wantLogs, logs)
		})
	}
}
