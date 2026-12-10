package chatd

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/testutil"
)

type storeChatAttachmentMock struct {
	db          *dbmock.MockStore
	tx          *dbmock.MockStore
	server      *Server
	chat        database.Chat
	workspaceID uuid.UUID
	orgID       uuid.UUID
	fileID      uuid.UUID
}

func newStoreChatAttachmentMock(t *testing.T) storeChatAttachmentMock {
	t.Helper()
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	workspaceID := uuid.New()
	return storeChatAttachmentMock{
		db:     db,
		tx:     dbmock.NewMockStore(ctrl),
		server: newStoreChatAttachmentTestServer(db),
		chat: database.Chat{
			ID:          uuid.New(),
			OwnerID:     uuid.New(),
			WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
		},
		workspaceID: workspaceID,
		orgID:       uuid.New(),
		fileID:      uuid.New(),
	}
}

func TestStoreChatAttachment_Success(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		displayName  string
		detectName   string
		data         []byte
		wantMimetype string
	}{
		{
			name:         "PlainText",
			displayName:  "build.log",
			detectName:   "build.log",
			data:         []byte("build output"),
			wantMimetype: "text/plain",
		},
		{
			name:         "UsesDetectNameForClassification",
			displayName:  "payload.txt",
			detectName:   "report.json",
			data:         []byte(`{"ok":true}`),
			wantMimetype: "application/json",
		},
		{
			name:         "AllowsUnsupportedPromptInputType",
			displayName:  "evil.svg",
			detectName:   "evil.svg",
			data:         []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect/></svg>`),
			wantMimetype: "image/svg+xml",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newStoreChatAttachmentMock(t)

			expectStoreChatAttachmentInTx(t, m.db, m.tx)
			m.tx.EXPECT().GetWorkspaceByID(gomock.Any(), m.workspaceID).Return(database.Workspace{
				ID:             m.workspaceID,
				OrganizationID: m.orgID,
			}, nil)
			m.tx.EXPECT().InsertChatFile(gomock.Any(), gomock.AssignableToTypeOf(database.InsertChatFileParams{})).DoAndReturn(
				func(_ context.Context, arg database.InsertChatFileParams) (database.InsertChatFileRow, error) {
					require.Equal(t, m.chat.OwnerID, arg.OwnerID)
					require.Equal(t, m.orgID, arg.OrganizationID)
					require.Equal(t, tc.displayName, arg.Name)
					require.Equal(t, tc.wantMimetype, arg.Mimetype)
					require.Equal(t, tc.data, arg.Data)
					return database.InsertChatFileRow{ID: m.fileID}, nil
				},
			)
			m.tx.EXPECT().LinkChatFiles(gomock.Any(), database.LinkChatFilesParams{
				ChatID:       m.chat.ID,
				MaxFileLinks: storeChatAttachmentTestCap,
				FileIds:      []uuid.UUID{m.fileID},
			}).Return(int32(0), nil)

			attachment, err := m.server.storeChatAttachment(context.Background(), m.chat, tc.displayName, tc.detectName, tc.data)
			require.NoError(t, err)
			require.Equal(t, chattool.AttachmentMetadata{
				FileID:    m.fileID,
				MediaType: tc.wantMimetype,
				Name:      tc.displayName,
			}, attachment)
		})
	}
}

func TestStoreChatAttachment_Errors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		noWorkspace bool
		setup       func(t *testing.T, m storeChatAttachmentMock)
		wantErr     string
		wantIs      error
	}{
		{
			name:        "NoWorkspace",
			noWorkspace: true,
			wantErr:     "this tool requires a workspace",
		},
		{
			name: "WorkspaceLookupError",
			setup: func(t *testing.T, m storeChatAttachmentMock) {
				expectStoreChatAttachmentInTx(t, m.db, m.tx)
				m.tx.EXPECT().GetWorkspaceByID(gomock.Any(), m.workspaceID).Return(database.Workspace{}, context.DeadlineExceeded)
			},
			wantErr: "resolve workspace",
			wantIs:  context.DeadlineExceeded,
		},
		{
			name: "InsertError",
			setup: func(t *testing.T, m storeChatAttachmentMock) {
				expectStoreChatAttachmentInTx(t, m.db, m.tx)
				m.tx.EXPECT().GetWorkspaceByID(gomock.Any(), m.workspaceID).Return(database.Workspace{ID: m.workspaceID, OrganizationID: m.orgID}, nil)
				m.tx.EXPECT().InsertChatFile(gomock.Any(), gomock.Any()).Return(database.InsertChatFileRow{}, context.DeadlineExceeded)
			},
			wantErr: "insert chat file",
			wantIs:  context.DeadlineExceeded,
		},
		{
			name: "LinkError",
			setup: func(t *testing.T, m storeChatAttachmentMock) {
				expectStoreChatAttachmentInTx(t, m.db, m.tx)
				m.tx.EXPECT().GetWorkspaceByID(gomock.Any(), m.workspaceID).Return(database.Workspace{ID: m.workspaceID, OrganizationID: m.orgID}, nil)
				m.tx.EXPECT().InsertChatFile(gomock.Any(), gomock.Any()).Return(database.InsertChatFileRow{ID: m.fileID}, nil)
				m.tx.EXPECT().LinkChatFiles(gomock.Any(), database.LinkChatFilesParams{
					ChatID:       m.chat.ID,
					MaxFileLinks: storeChatAttachmentTestCap,
					FileIds:      []uuid.UUID{m.fileID},
				}).Return(int32(0), context.DeadlineExceeded)
			},
			wantErr: "link chat file",
			wantIs:  context.DeadlineExceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newStoreChatAttachmentMock(t)
			chat := m.chat
			if tc.noWorkspace {
				chat = database.Chat{}
			}
			if tc.setup != nil {
				tc.setup(t, m)
			}

			attachment, err := m.server.storeChatAttachment(context.Background(), chat, "build.log", "build.log", []byte("build output"))
			require.ErrorContains(t, err, tc.wantErr)
			if tc.wantIs != nil {
				require.ErrorIs(t, err, tc.wantIs)
			}
			require.Equal(t, chattool.AttachmentMetadata{}, attachment)
		})
	}
}

func TestStoreChatAttachment_SerializesCapCheck(t *testing.T) {
	t.Parallel()

	ctx := chatdTestContext(t)
	db, _, rawDB := dbtestutil.NewDBWithSQLDB(t)
	user, _, model := seedInternalChatDeps(t, db)
	workspace, _, _ := seedWorkspaceBinding(t, db, user.ID)
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    workspace.OrganizationID,
		OwnerID:           user.ID,
		WorkspaceID:       uuid.NullUUID{UUID: workspace.ID, Valid: true},
		LastModelConfigID: model.ID,
	})

	for i := range storeChatAttachmentTestCap - 1 {
		insertLinkedChatFile(
			ctx,
			t,
			db,
			chat.ID,
			user.ID,
			workspace.OrganizationID,
			fmt.Sprintf("existing-%02d.txt", i),
			"text/plain",
			[]byte("existing"),
		)
	}

	lockKey := int64(uuid.New().ID())
	_, err := rawDB.ExecContext(ctx, fmt.Sprintf(`
CREATE FUNCTION test_block_chat_file_link() RETURNS trigger AS $$
BEGIN
	PERFORM pg_advisory_xact_lock(%d);
	RETURN NEW;
END;
$$ LANGUAGE plpgsql;
CREATE TRIGGER test_block_chat_file_link
BEFORE INSERT ON chat_file_links
FOR EACH ROW EXECUTE FUNCTION test_block_chat_file_link();
`, lockKey))
	require.NoError(t, err)

	barrierConn, err := rawDB.Conn(ctx)
	require.NoError(t, err)
	barrierReleased := false
	t.Cleanup(func() {
		if !barrierReleased {
			_, _ = barrierConn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", lockKey)
		}
		_ = barrierConn.Close()
	})
	_, err = barrierConn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", lockKey)
	require.NoError(t, err)

	server := newStoreChatAttachmentTestServer(db)
	attachmentResults := make(chan error, 2)
	for i := range 2 {
		go func() {
			_, err := server.storeChatAttachment(
				ctx,
				chat,
				fmt.Sprintf("concurrent-%d.txt", i),
				"attachment.txt",
				[]byte("attachment"),
			)
			attachmentResults <- err
		}()
	}

	var linkWaits, chatLockWaits int
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		err := rawDB.QueryRowContext(ctx, `
SELECT
	COUNT(*) FILTER (
		WHERE query LIKE '%-- name: LinkChatFilesAfterLock%'
		AND wait_event = 'advisory'
	),
	COUNT(*) FILTER (
		WHERE query LIKE '%-- name: LockChatByID%'
		AND wait_event_type = 'Lock'
	)
FROM pg_stat_activity
WHERE datname = current_database()
	AND pid <> pg_backend_pid()
`).Scan(&linkWaits, &chatLockWaits)
		return err == nil && linkWaits >= 1 && linkWaits+chatLockWaits == 2
	}, testutil.IntervalFast, "wait for both attachment transactions")
	require.NoError(t, ctx.Err(), "waiting for attachment transactions")

	_, err = barrierConn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", lockKey)
	barrierReleased = true
	require.NoError(t, err)

	for range 2 {
		select {
		case err := <-attachmentResults:
			require.NoError(t, err)
		case <-ctx.Done():
			require.Failf(t, "attachment store did not finish", "context ended: %v", ctx.Err())
		}
	}

	// The second attachment sees the first one under the chat lock and
	// evicts the oldest file instead of exceeding the cap.
	files, err := db.GetChatFileMetadataByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, files, storeChatAttachmentTestCap)
	require.NotEqual(t, "existing-00.txt", files[0].Name)

	var fileCount int
	require.NoError(t, rawDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM chat_files").Scan(&fileCount))
	require.Equal(t, storeChatAttachmentTestCap, fileCount)
}

// storeChatAttachmentTestCap differs from the codersdk default so the tests
// fail if storeChatAttachment ignores the server's configured limit.
const storeChatAttachmentTestCap = 3

func newStoreChatAttachmentTestServer(db database.Store) *Server {
	return &Server{db: db, chatLimits: Limits{MaxAttachmentsPerChat: storeChatAttachmentTestCap}.withDefaults()}
}

func expectStoreChatAttachmentInTx(t *testing.T, db, tx *dbmock.MockStore) {
	t.Helper()

	db.EXPECT().InTx(gomock.Any(), gomock.AssignableToTypeOf(&database.TxOptions{})).DoAndReturn(
		func(fn func(database.Store) error, opts *database.TxOptions) error {
			require.NotNil(t, opts)
			require.Equal(t, "store_chat_attachment", opts.TxIdentifier)
			return fn(tx)
		},
	)
}
