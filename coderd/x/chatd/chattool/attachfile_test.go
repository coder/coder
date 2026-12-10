package chattool_test

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
)

type attachFileResponse struct {
	OK        bool   `json:"ok"`
	Path      string `json:"path"`
	FileID    string `json:"file_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Size      int    `json:"size"`
}

func TestAttachFile(t *testing.T) {
	t.Parallel()

	const maxBytes = int64(10<<20 + 1)
	winPath := `C:\Users\coder\build.log`
	winInput, err := json.Marshal(chattool.AttachFileArgs{Path: winPath})
	require.NoError(t, err)

	tests := []struct {
		name       string
		input      string
		readPath   string
		readBody   string
		readErr    error
		storeType  string
		storeErr   error
		forbidSave bool
		wantErr    string
		wantName   string
		wantPath   string
		wantType   string
	}{
		{name: "EmptyPath", input: `{"path":""}`, wantErr: "path is required"},
		{name: "RelativePathFromAgent", input: `{"path":"notes.txt"}`, readPath: "notes.txt", readErr: xerrors.New(`file path must be absolute: "notes.txt"`), wantErr: `file path must be absolute: "notes.txt"`},
		{name: "ValidTextFile", input: `{"path":"/home/coder/build.log"}`, readPath: "/home/coder/build.log", readBody: "build succeeded\n", storeType: "text/plain", wantName: "build.log", wantPath: "/home/coder/build.log", wantType: "text/plain"},
		{name: "WindowsAbsolutePath", input: string(winInput), readPath: winPath, readBody: "build succeeded\n", storeType: "text/plain", wantName: "build.log", wantPath: winPath, wantType: "text/plain"},
		{name: "CustomNamePreservesSubtype", input: `{"path":"/home/coder/report.json","name":"payload.txt"}`, readPath: "/home/coder/report.json", readBody: `{"ok":true}`, storeType: "application/json", wantName: "payload.txt", wantPath: "/home/coder/report.json", wantType: "application/json"},
		{name: "EmptyFileRejected", input: `{"path":"/home/coder/empty.txt"}`, readPath: "/home/coder/empty.txt", readBody: "", forbidSave: true, wantErr: "attachment is empty"},
		{name: "OversizedFileRejected", input: `{"path":"/home/coder/build.log"}`, readPath: "/home/coder/build.log", readBody: strings.Repeat("x", 10<<20+1), forbidSave: true, wantErr: "attachment exceeds 10 MiB size limit"},
		{name: "ReadFileError", input: `{"path":"/home/coder/build.log"}`, readPath: "/home/coder/build.log", readErr: xerrors.New("file not found"), wantErr: "file not found"},
		{name: "StoreFileError", input: `{"path":"/home/coder/build.log"}`, readPath: "/home/coder/build.log", readBody: "build succeeded\n", storeErr: xerrors.New("ETOOMANYFILES"), wantErr: "ETOOMANYFILES"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			conn := newMockConn(t)
			if tc.readPath != "" {
				var r io.ReadCloser
				if tc.readErr == nil {
					r = io.NopCloser(strings.NewReader(tc.readBody))
				}
				conn.EXPECT().ReadFile(gomock.Any(), tc.readPath, int64(0), maxBytes).Return(r, "text/plain", tc.readErr)
			}
			var gotName, gotDetect string
			var gotData []byte
			fileID := uuid.New()
			tool := chattool.AttachFile(chattool.AttachFileOptions{
				GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
				StoreFile: func(_ context.Context, name, detectName string, data []byte) (chattool.AttachmentMetadata, error) {
					if tc.forbidSave {
						t.Fatal("storeFile should not be called")
					}
					if tc.storeErr != nil {
						return chattool.AttachmentMetadata{}, tc.storeErr
					}
					gotName, gotDetect, gotData = name, detectName, append([]byte(nil), data...)
					return chattool.AttachmentMetadata{FileID: fileID, MediaType: tc.storeType, Name: name}, nil
				},
			})

			resp := runTool(t, tool, "attach_file", tc.input)
			if tc.wantErr != "" {
				assert.True(t, resp.IsError)
				assert.Contains(t, resp.Content, tc.wantErr)
				atts, err := chattool.AttachmentsFromMetadata(resp.Metadata)
				require.NoError(t, err)
				assert.Empty(t, atts)
				return
			}
			require.False(t, resp.IsError, resp.Content)
			assert.Equal(t, tc.wantName, gotName)
			assert.Equal(t, tc.readPath, gotDetect)
			assert.Equal(t, []byte(tc.readBody), gotData)

			decoded := decodeJSON[attachFileResponse](t, resp)
			assert.Equal(t, attachFileResponse{OK: true, Path: tc.wantPath, FileID: fileID.String(), Name: tc.wantName, MediaType: tc.wantType, Size: len(tc.readBody)}, decoded)

			atts, err := chattool.AttachmentsFromMetadata(resp.Metadata)
			require.NoError(t, err)
			require.Len(t, atts, 1)
			assert.Equal(t, chattool.AttachmentMetadata{FileID: fileID, MediaType: tc.wantType, Name: tc.wantName}, atts[0])
		})
	}
}

var _ *agentconnmock.MockAgentConn
