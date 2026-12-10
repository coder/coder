package chattool_test

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/previewhost"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

func TestOpenPreview(t *testing.T) {
	t.Parallel()

	workspaceID := uuid.MustParse("6d1f1a4e-8c55-4a43-9df3-2b0f4c1e7a10")
	chatOwnerID := uuid.New()
	agent := database.WorkspaceAgent{Name: "main", DisplayApps: []database.DisplayApp{database.DisplayAppPortForwardingHelper}}
	const longWS = "coder-agents-workspace-long-name"
	badReqErr := codersdk.NewTestError(http.StatusBadRequest, "POST", "http://[fd7a::1]:4/api/v0/previews")
	badReqErr.Message, badReqErr.Detail = "Could not open preview.", "stat /home/coder/missing: no such file or directory"

	for _, tt := range []struct {
		name, input, wsName, path, agentPath, wildcard, wantJSON, wantErr string
		agent                                                             *database.WorkspaceAgent
		otherOwner, agentFile                                             bool
		openErr, wsErr                                                    error
		want                                                              chattool.OpenPreviewResult
	}{
		{name: "Port", input: `{"title":"  Signup form  ","port":3000,"url_path":" /?folder=/home/coder "}`, want: chattool.OpenPreviewResult{Title: "Signup form", Port: 3000, PreviewSlug: "preview--3000", URLPath: "/?folder=/home/coder"}, wantJSON: `{"title":"Signup form","workspace_id":"6d1f1a4e-8c55-4a43-9df3-2b0f4c1e7a10","agent_name":"main","port":3000,"preview_slug":"preview--3000","url_path":"/?folder=/home/coder"}`},
		{name: "RootURLPath", input: `{"title":"Editor","port":9,"url_path":"/"}`, want: chattool.OpenPreviewResult{Title: "Editor", Port: 9, PreviewSlug: "preview--9"}},
		{name: "Path", input: `{"title":"Docs site","path":" /home/coder/output/ ","url_path":"/guide/"}`, path: "/home/coder/output/", agentPath: "/home/coder/output", want: chattool.OpenPreviewResult{Title: "Docs site", PreviewSlug: "preview--0123abcd", Path: "/home/coder/output", URLPath: "/guide/"}, wantJSON: `{"title":"Docs site","workspace_id":"6d1f1a4e-8c55-4a43-9df3-2b0f4c1e7a10","agent_name":"main","preview_slug":"preview--0123abcd","path":"/home/coder/output","url_path":"/guide/"}`},
		{name: "FileWithQuery", input: `{"title":"Report","path":"/home/coder/report.html","url_path":"/?page=2"}`, path: "/home/coder/report.html", agentPath: "/home/coder/report.html", agentFile: true, want: chattool.OpenPreviewResult{Title: "Report", PreviewSlug: "preview--0123abcd", Path: "/home/coder/report.html", URLPath: "/?page=2"}},
		{name: "FileWithPath", input: `{"title":"Report","path":"/home/coder/report.html","url_path":"/other.html"}`, path: "/home/coder/report.html", agentPath: "/home/coder/report.html", agentFile: true, wantErr: "A file preview serves only that file, so url_path can only set a query"},
		{name: "FileBadURLPath", input: `{"title":"Docs site","path":"/home/coder/output","url_path":"/a%2"}`, wantErr: "url_path must use valid percent-encoding"},
		{name: "AgentError", input: `{"title":"Docs site","path":"/home/coder/missing"}`, path: "/home/coder/missing", openErr: badReqErr, wantErr: "Could not open preview.: stat /home/coder/missing: no such file or directory"},
		{name: "OutdatedAgent", input: `{"title":"Docs site","path":"/home/coder/output"}`, path: "/home/coder/output", openErr: workspacesdk.ErrPreviewsUnsupported, wantErr: "the workspace agent is outdated"},
		{name: "WorkspaceUnavailable", input: `{"title":"Docs site","path":"/home/coder/output"}`, wsErr: xerrors.New("workspace is stopped"), wantErr: "workspace is stopped"},
		{name: "BlankTitle", input: `{"title":" \t ","port":3000}`, wantErr: "title is required"},
		{name: "LongTitle", input: `{"title":"` + strings.Repeat("é", 81) + `","port":3000}`, wantErr: "at most 80 characters"},
		{name: "DisguisedTitle", input: `{"title":"Docs\u202esite","port":3000}`, wantErr: "must not contain control, format"},
		{name: "TitleWithNewline", input: `{"title":"Docs\nsite","port":3000}`, wantErr: "must not contain control, format"},
		{name: "TitleWithLineSeparator", input: `{"title":"Docs\u2028site","port":3000}`, wantErr: "must not contain control, format"},
		{name: "TitleWithParagraphSeparator", input: `{"title":"Docs\u2029site","port":3000}`, wantErr: "must not contain control, format"},
		{name: "TwoTargets", input: `{"title":"App","port":3000,"path":"/home/coder/output"}`, wantErr: "exactly one"},
		{name: "NoTarget", input: `{"title":"App"}`, wantErr: "exactly one"},
		{name: "ReservedPort", input: `{"title":"App","port":8}`, wantErr: "between 9 and 65535"},
		{name: "PortOverRange", input: `{"title":"App","port":65536}`, wantErr: "between 9 and 65535"},
		{name: "HighestPort", input: `{"title":"App","port":65535}`, want: chattool.OpenPreviewResult{Title: "App", Port: 65535, PreviewSlug: "preview--65535"}},
		{name: "PortForwardingDisabled", input: `{"title":"App","port":65000}`, agent: &database.WorkspaceAgent{Name: agent.Name}, wsName: longWS, wantErr: "hides the port forwarding app"},
		{name: "OtherOwnerPort", input: `{"title":"App","port":3000}`, otherOwner: true, wantErr: "Previews open only for the workspace owner, and this chat's workspace belongs to another user."},
		{name: "OtherOwnerFile", input: `{"title":"Docs site","path":"/home/coder/output"}`, otherOwner: true, wantErr: "Previews open only for the workspace owner, and this chat's workspace belongs to another user."},
		{name: "LongPortLabel", input: `{"title":"App","port":65000}`, wsName: longWS, wantErr: "over the DNS limit of 63"},
		{name: "PortLabelAtLimit", input: `{"title":"App","port":6500}`, wsName: longWS, want: chattool.OpenPreviewResult{Title: "App", Port: 6500, PreviewSlug: "preview--6500"}},
		{name: "LongFileLabel", input: `{"title":"Docs site","path":"/home/coder/output"}`, wsName: longWS[3:], wantErr: "over the DNS limit of 63"},
		{name: "SuffixPatternLabel", input: `{"title":"App","port":6500}`, wsName: longWS, wildcard: "*--apps.example.com", wantErr: "over the DNS limit of 63"},
		{name: "FileLabelAtLimit", input: `{"title":"Docs site","path":"/home/coder/output"}`, wsName: longWS[4:], path: "/home/coder/output", agentPath: "/home/coder/output", want: chattool.OpenPreviewResult{Title: "Docs site", PreviewSlug: "preview--0123abcd", Path: "/home/coder/output"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			conn := newMockConn(t)
			if tt.path != "" {
				conn.EXPECT().OpenPreview(gomock.Any(), workspacesdk.OpenPreviewRequest{Path: tt.path}).
					Return(workspacesdk.OpenPreviewResponse{ID: "0123abcd", Path: tt.agentPath, File: tt.agentFile}, tt.openErr)
			}
			ws := chattool.PreviewWorkspace{Conn: conn, WorkspaceID: workspaceID, WorkspaceName: cmp.Or(tt.wsName, "dev"), OwnerID: chatOwnerID, OwnerUsername: "testuser", Agent: agent}
			if tt.agent != nil {
				ws.Agent = *tt.agent
			}
			if tt.otherOwner {
				ws.OwnerID = uuid.New()
			}
			tool := chattool.OpenPreview(chattool.OpenPreviewOptions{
				PreviewHosts:        newPreviewHosts(t, cmp.Or(tt.wildcard, "*.apps.example.com")),
				ChatOwnerID:         chatOwnerID,
				GetPreviewWorkspace: func(context.Context) (chattool.PreviewWorkspace, error) { return ws, tt.wsErr },
			})
			resp := runTool(t, tool, "open_preview", tt.input)
			if tt.wantErr != "" {
				require.True(t, resp.IsError)
				require.Contains(t, resp.Content, tt.wantErr)
				require.NotContains(t, resp.Content, "http://")
				return
			}
			require.False(t, resp.IsError, resp.Content)
			want := tt.want
			want.WorkspaceID, want.AgentName = workspaceID, agent.Name
			require.Equal(t, want, decodeJSON[chattool.OpenPreviewResult](t, resp))
			if tt.wantJSON != "" {
				require.JSONEq(t, tt.wantJSON, resp.Content)
			}
		})
	}
}

func TestOpenPreviewURLPathAndUnavailable(t *testing.T) {
	t.Parallel()

	tool := chattool.OpenPreview(chattool.OpenPreviewOptions{
		PreviewHosts: newPreviewHosts(t, "*.apps.example.com"),
		GetPreviewWorkspace: func(context.Context) (chattool.PreviewWorkspace, error) {
			return chattool.PreviewWorkspace{
				WorkspaceID: uuid.New(), WorkspaceName: "dev", OwnerUsername: "testuser",
				Agent: database.WorkspaceAgent{Name: "main", DisplayApps: []database.DisplayApp{database.DisplayAppPortForwardingHelper}},
			}, nil
		},
	})
	const shape = "url_path must start with a single /"
	for urlPath, wantErr := range map[string]string{
		"/docs/index.html": "", "/?folder=/home/coder/coder": "", "/" + strings.Repeat("a", 2047): "",
		"/" + strings.Repeat("a", 2048): shape, "docs": shape, "//evil.example": shape, "/\\evil.example": shape,
		"/a#b": shape, "/a\u0007b": shape, "/%zz": "url_path must use valid percent-encoding",
		"/?coder_preview_sign_in=x":                           "coder_preview_sign_in",
		"/?page=2&coder_application_connect_api_key_35e783=x": "coder_application_connect_api_key_35e783",
	} {
		in, err := json.Marshal(chattool.OpenPreviewArgs{Title: "App", Port: new(3000), URLPath: urlPath})
		require.NoError(t, err)
		resp := runTool(t, tool, "open_preview", string(in))
		if wantErr == "" {
			require.False(t, resp.IsError, urlPath)
		} else {
			require.True(t, resp.IsError, urlPath)
			require.Contains(t, resp.Content, wantErr, urlPath)
		}
	}

	for reason, want := range map[error]string{
		xerrors.New("the deployment has no wildcard app hostname"): "previews need a wildcard app hostname on the primary deployment; tell the user an administrator can set one",
		previewhost.ErrHostPrefixCookieOff:                         "previews require --host-prefix-cookie; tell the user an administrator can enable it",
	} {
		uTool := chattool.OpenPreview(chattool.OpenPreviewOptions{
			PreviewsUnavailable: reason,
			GetPreviewWorkspace: func(context.Context) (chattool.PreviewWorkspace, error) {
				return chattool.PreviewWorkspace{}, xerrors.New("must not look up the workspace")
			},
		})
		resp := runTool(t, uTool, "open_preview", `{"title":"App","port":3000}`)
		require.True(t, resp.IsError, reason)
		require.Equal(t, want, resp.Content)
	}
}

func newPreviewHosts(t *testing.T, wildcard string) *previewhost.Hosts {
	t.Helper()
	u, err := url.Parse("https://dev.coder.com")
	require.NoError(t, err)
	hosts, err := previewhost.Strict(wildcard, u, u)
	require.NoError(t, err)
	return hosts
}
