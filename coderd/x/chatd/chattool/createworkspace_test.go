package chattool_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestCreateWorkspace_DormantDeletedWorkspace(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)
	env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{noWorkspace: true})

	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: env.org.ID, CreatedBy: env.user.ID})
	tmpl := dbgen.Template(t, db, database.Template{OrganizationID: env.org.ID, CreatedBy: env.user.ID, ActiveVersionID: version.ID, AgentsAllowed: true})
	require.NoError(t, db.UpdateTemplateVersionByID(ctx, database.UpdateTemplateVersionByIDParams{
		ID: version.ID, TemplateID: uuid.NullUUID{UUID: tmpl.ID, Valid: true}, UpdatedAt: version.UpdatedAt, Name: version.Name, Message: version.Message,
	}))
	ws := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID: env.user.ID, OrganizationID: env.org.ID, TemplateID: tmpl.ID, Deleted: true, DormantAt: sql.NullTime{Time: time.Now(), Valid: true},
	}).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionDelete}).Do().Workspace
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID: env.org.ID, OwnerID: env.user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, LastModelConfigID: env.modelCfg.ID, Title: "dormant-deleted",
	})

	var createCalled atomic.Bool
	tool := chattool.CreateWorkspace(newAuthzDB(t, db), env.org.ID, chat.ID, chattool.CreateWorkspaceOptions{
		OwnerID: env.user.ID,
		CreateFn: func(_ context.Context, _, _ uuid.UUID, req codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
			createCalled.Store(true)
			require.Equal(t, tmpl.ID, req.TemplateID)
			return codersdk.Workspace{}, database.Chat{}, xerrors.New("creation stopped by test")
		},
		WorkspaceMu: &sync.Mutex{},
		Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
	})

	resp, err := tool.Run(dbauthz.AsChatd(ctx), fantasy.ToolCall{ID: "call-1", Name: "create_workspace", Input: fmt.Sprintf(`{"template_id": %q}`, tmpl.ID)})
	require.NoError(t, err)
	require.True(t, createCalled.Load(), resp.Content)
	require.Contains(t, resp.Content, "creation stopped by test")
	require.NotContains(t, resp.Content, "forbidden")
}
