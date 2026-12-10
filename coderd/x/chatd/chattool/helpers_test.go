package chattool_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

func newMockConn(t *testing.T) *agentconnmock.MockAgentConn {
	t.Helper()
	return agentconnmock.NewMockAgentConn(gomock.NewController(t))
}

func runTool(t *testing.T, tool fantasy.AgentTool, name, input string) fantasy.ToolResponse {
	t.Helper()
	return runToolCtx(context.Background(), t, tool, name, input)
}

func runToolCtx(ctx context.Context, t *testing.T, tool fantasy.AgentTool, name, input string) fantasy.ToolResponse {
	t.Helper()
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: name, Input: input})
	require.NoError(t, err)
	return resp
}

func decodeJSON[T any](t *testing.T, resp fantasy.ToolResponse) T {
	t.Helper()
	var out T
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &out))
	return out
}

func fakeStoreFile(t *testing.T) (chattool.StoreFileFunc, *[]byte) {
	t.Helper()
	var stored []byte
	return func(_ context.Context, name, detectName string, data []byte) (chattool.AttachmentMetadata, error) {
		assert.NotEmpty(t, name)
		assert.NotEmpty(t, detectName)
		stored = append([]byte(nil), data...)
		return chattool.AttachmentMetadata{
			FileID:    uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"),
			MediaType: "text/markdown",
			Name:      name,
		}, nil
	}, &stored
}

func seedModelConfig(t *testing.T, db database.Store) database.ChatModelConfig {
	t.Helper()
	dbgen.ChatProvider(t, db, database.ChatProvider{})
	return dbgen.ChatModelConfig(t, db, database.ChatModelConfig{IsDefault: true})
}

func testAccessControlStorePointer() *atomic.Pointer[dbauthz.AccessControlStore] {
	acs := &atomic.Pointer[dbauthz.AccessControlStore]{}
	var store dbauthz.AccessControlStore = dbauthz.AGPLTemplateAccessControlStore{}
	acs.Store(&store)
	return acs
}

func newAuthzDB(t *testing.T, db database.Store) database.Store {
	t.Helper()
	return dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, nil), testAccessControlStorePointer())
}

type jobInterceptStore struct {
	database.Store
	jobRead chan struct{}
}

func (s *jobInterceptStore) GetProvisionerJobByID(ctx context.Context, id uuid.UUID) (database.ProvisionerJob, error) {
	result, err := s.Store.GetProvisionerJobByID(ctx, id)
	select {
	case s.jobRead <- struct{}{}:
	default:
	}
	return result, err
}

type chatWorkspaceSeed struct {
	noWorkspace       bool
	deleted           bool
	dormant           bool
	starting          bool
	transition        database.WorkspaceTransition
	dailyCost         int32
	everyoneAllowance int
	withAgent         func([]*sdkproto.Agent) []*sdkproto.Agent
}

type chatWorkspaceEnv struct {
	user     database.User
	org      database.Organization
	modelCfg database.ChatModelConfig
	build    database.WorkspaceBuild
	agents   []database.WorkspaceAgent
	ws       database.WorkspaceTable
	chat     database.Chat
}

func newChatWorkspaceEnv(t *testing.T, db database.Store, seed chatWorkspaceSeed) chatWorkspaceEnv {
	t.Helper()
	user := dbgen.User(t, db, database.User{})
	var org database.Organization
	if seed.everyoneAllowance > 0 {
		org = dbfake.Organization(t, db).EveryoneAllowance(seed.everyoneAllowance).Members(user).Do().Org
	} else {
		org = dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	}
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{OrganizationID: org.ID, IsDefault: true})

	env := chatWorkspaceEnv{user: user, org: org, modelCfg: modelCfg}
	var wsID uuid.NullUUID
	if !seed.noWorkspace {
		wsTable := database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID, Deleted: seed.deleted}
		if seed.dormant {
			wsTable.DormantAt = sql.NullTime{Time: time.Now(), Valid: true}
		}
		tr := seed.transition
		if tr == "" {
			tr = database.WorkspaceTransitionStart
		}
		b := dbfake.WorkspaceBuild(t, db, wsTable).Seed(database.WorkspaceBuild{Transition: tr, DailyCost: seed.dailyCost})
		if seed.withAgent != nil {
			b = b.WithAgent(seed.withAgent)
		}
		if seed.starting {
			b = b.Starting()
		}
		res := b.Do()
		env.build, env.agents, env.ws = res.Build, res.Agents, res.Workspace
		wsID = uuid.NullUUID{UUID: env.ws.ID, Valid: true}
	}
	env.chat = dbgen.Chat(t, db, database.Chat{
		OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: wsID, LastModelConfigID: modelCfg.ID, Title: "chat-" + uuid.NewString(),
	})
	return env
}

func runAsyncToolWithJob(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	jobRead <-chan struct{},
	waitReads int,
	tool fantasy.AgentTool,
	name string,
	runCtx context.Context,
	jobIDFn func() uuid.UUID,
	jobErr, jobErrCode string,
	afterReads func(),
) fantasy.ToolResponse {
	t.Helper()
	type toolResult struct {
		resp fantasy.ToolResponse
		err  error
	}
	done := make(chan toolResult, 1)
	go func() {
		resp, err := tool.Run(runCtx, fantasy.ToolCall{ID: "call-1", Name: name, Input: "{}"})
		done <- toolResult{resp: resp, err: err}
	}()
	for range waitReads {
		testutil.TryReceive(ctx, t, jobRead)
	}
	if afterReads != nil {
		afterReads()
	}
	now := time.Now().UTC()
	params := database.UpdateProvisionerJobWithCompleteByIDParams{
		ID: jobIDFn(), UpdatedAt: now, CompletedAt: sql.NullTime{Time: now, Valid: true},
	}
	if jobErr != "" {
		params.Error = sql.NullString{String: jobErr, Valid: true}
	}
	if jobErrCode != "" {
		params.ErrorCode = sql.NullString{String: jobErrCode, Valid: true}
	}
	require.NoError(t, db.UpdateProvisionerJobWithCompleteByID(ctx, params))
	res := testutil.TryReceive(ctx, t, done)
	require.NoError(t, res.err)
	return res.resp
}
