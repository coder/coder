package coderd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/dynamicparameters"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/coderd/files"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	provisionerdproto "github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestResolveChatGitAccessToken(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)

	for _, lookup := range []struct {
		name   string
		origin string
	}{
		{name: "MatchingOrigin", origin: "https://git.example.com/owner/repo.git"},
		{name: "Fallback", origin: ""},
	} {
		t.Run(lookup.name, func(t *testing.T) {
			t.Parallel()

			// OAuthToken().Valid() treats tokens within 10 seconds of expiry as expired.
			// A token with no expiry counts as valid if its access token is non-empty.
			for _, tc := range []struct {
				name             string
				expiresIn        time.Duration
				wantTokenRefresh bool
			}{
				{name: "Unexpired", expiresIn: time.Hour},
				{name: "NoExpiry"},
				{name: "Expired", expiresIn: -time.Hour, wantTokenRefresh: true},
				{name: "NearExpiry", expiresIn: 5 * time.Second, wantTokenRefresh: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()

					ctx := testutil.Context(t, testutil.WaitLong)
					fixture := newChatGitAuthFixture(ctx, t, db, tc.expiresIn)

					token, err := fixture.api.resolveChatGitAccessToken(ctx, fixture.link.UserID, lookup.origin)
					require.NoError(t, err)
					require.NotNil(t, token)

					if !tc.wantTokenRefresh {
						assert.Equal(t, fixture.link.OAuthAccessToken, *token)
						assert.Zero(t, fixture.tokenRefreshRequests.Load())
						assert.Zero(t, fixture.providerValidationRequests.Load())
						return
					}

					assert.Equal(t, "refreshed-access-token", *token)
					assert.EqualValues(t, 1, fixture.tokenRefreshRequests.Load())

					stored, err := db.GetExternalAuthLink(ctx, database.GetExternalAuthLinkParams{
						ProviderID: fixture.link.ProviderID,
						UserID:     fixture.link.UserID,
					})
					require.NoError(t, err)
					assert.Equal(t, "refreshed-access-token", stored.OAuthAccessToken)
					assert.Equal(t, "refreshed-refresh-token", stored.OAuthRefreshToken)
				})
			}

			t.Run("ExpiredTokenRefreshFails", func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				fixture := newChatGitAuthFixture(ctx, t, db, -time.Hour)
				fixture.rejectTokenRefresh.Store(true)

				token, err := fixture.api.resolveChatGitAccessToken(ctx, fixture.link.UserID, lookup.origin)
				require.NoError(t, err)
				require.NotNil(t, token)
				assert.Equal(t, fixture.link.OAuthAccessToken, *token)
				assert.EqualValues(t, 1, fixture.tokenRefreshRequests.Load())
				assert.Zero(t, fixture.providerValidationRequests.Load())

				stored, err := db.GetExternalAuthLink(ctx, database.GetExternalAuthLinkParams{
					ProviderID: fixture.link.ProviderID,
					UserID:     fixture.link.UserID,
				})
				require.NoError(t, err)
				assert.Equal(t, fixture.link.OAuthAccessToken, stored.OAuthAccessToken)
				assert.True(t, fixture.link.OAuthExpiry.Equal(stored.OAuthExpiry))
			})
		})
	}
}

func TestResolveChatGitAccessTokenForConfigRefreshesAsCaller(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)

	for _, tc := range []struct {
		name        string
		scope       rbac.ScopeName
		wantRefresh bool
	}{
		{name: "FullAccess", scope: rbac.ScopeAll, wantRefresh: true},
		// The link can be read but not updated, so the stored token is
		// returned unchanged.
		{name: "ReadOnlyScope", scope: rbac.ScopeUserReadPersonal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			fixture := newChatGitAuthFixture(ctx, t, db, -time.Hour)
			fixture.api.Database = dbauthzTestStore(t, db)
			callerCtx := dbauthz.As(ctx, rbac.Subject{
				ID:    fixture.link.UserID.String(),
				Roles: rbac.RoleIdentifiers{rbac.RoleMember()},
				Scope: tc.scope,
			}.WithCachedASTValue())

			token, err := fixture.api.resolveChatGitAccessTokenForConfig(callerCtx, fixture.api.ExternalAuthConfigs[0], fixture.link.UserID)
			require.NoError(t, err)

			stored, err := db.GetExternalAuthLink(ctx, database.GetExternalAuthLinkParams{
				ProviderID: fixture.link.ProviderID,
				UserID:     fixture.link.UserID,
			})
			require.NoError(t, err)
			if tc.wantRefresh {
				assert.Equal(t, "refreshed-access-token", token)
				assert.Equal(t, "refreshed-access-token", stored.OAuthAccessToken)
				return
			}
			assert.Equal(t, fixture.link.OAuthAccessToken, token)
			assert.Equal(t, fixture.link.OAuthAccessToken, stored.OAuthAccessToken)
		})
	}
}

type chatGitAuthFixture struct {
	api                        *API
	link                       database.ExternalAuthLink
	rejectTokenRefresh         atomic.Bool
	tokenRefreshRequests       atomic.Int64
	providerValidationRequests atomic.Int64
}

func newChatGitAuthFixture(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	expiresIn time.Duration,
) *chatGitAuthFixture {
	t.Helper()

	fixture := new(chatGitAuthFixture)
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			fixture.tokenRefreshRequests.Add(1)
			assert.Equal(t, http.MethodPost, r.Method)
			assert.NoError(t, r.ParseForm())
			assert.Equal(t, "refresh_token", r.Form.Get("grant_type"))
			assert.Equal(t, "stored-refresh-token", r.Form.Get("refresh_token"))
			if fixture.rejectTokenRefresh.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}

			_, _ = io.WriteString(w, `{
				"access_token": "refreshed-access-token",
				"refresh_token": "refreshed-refresh-token",
				"token_type": "Bearer",
				"expires_in": 3600
			}`)
		case "/validate":
			fixture.providerValidationRequests.Add(1)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected provider request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)

	oauthConfig := &oauth2.Config{
		ClientID: "test-client",
		Endpoint: oauth2.Endpoint{
			AuthURL:   idp.URL + "/auth",
			TokenURL:  idp.URL + "/token",
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}

	factory := promoauth.NewFactory(prometheus.NewRegistry())
	config := &externalauth.Config{
		ID:                       "git-test",
		Type:                     "github",
		InstrumentedOAuth2Config: factory.New("git-test", oauthConfig),
		Regex:                    regexp.MustCompile(`^https://git\.example\.com/`),
		ValidateURL:              idp.URL + "/validate",
		RefreshGroup:             new(singleflight.Group),
	}

	user := dbgen.User(t, db, database.User{})
	now := dbtime.Now()
	var expiry time.Time
	if expiresIn != 0 {
		expiry = now.Add(expiresIn)
	}
	link, err := db.InsertExternalAuthLink(ctx, database.InsertExternalAuthLinkParams{
		ProviderID:        config.ID,
		UserID:            user.ID,
		CreatedAt:         now,
		UpdatedAt:         now,
		OAuthAccessToken:  "stored-access-token",
		OAuthRefreshToken: "stored-refresh-token",
		OAuthExpiry:       expiry,
	})
	require.NoError(t, err)

	fixture.link = link
	fixture.api = &API{Options: &Options{
		Database:            db,
		ExternalAuthConfigs: []*externalauth.Config{config},
		Logger:              testutil.Logger(t),
	}}
	return fixture
}

func TestAuditedChatOperationalSettingWriteNoOpTransactionFailure(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	db := dbmock.NewMockStore(gomock.NewController(t))
	txErr := xerrors.New("commit transaction")

	db.EXPECT().AcquireLock(
		gomock.Any(),
		database.GenLockID(string(chatOperationalSettingChatRetentionDays)),
	).Return(nil)
	db.EXPECT().GetChatSiteConfigValue(
		gomock.Any(),
		string(chatOperationalSettingChatRetentionDays),
	).Return(database.GetChatSiteConfigValueRow{}, nil)
	db.EXPECT().InTx(gomock.Any(), nil).DoAndReturn(
		func(fn func(database.Store) error, _ *database.TxOptions) error {
			require.NoError(t, fn(db))
			return txErr
		},
	)

	auditCanceled := false
	api := &API{Options: &Options{Database: db}}
	err := api.auditedChatOperationalSettingWrite(
		ctx,
		&audit.Request[database.ChatOperationalSettings]{},
		func(commit bool) {
			require.False(t, commit)
			auditCanceled = true
		},
		chatOperationalSettingChatRetentionDays,
		"30",
		func(database.Store) error {
			return xerrors.New("write unexpectedly called")
		},
	)

	require.ErrorIs(t, err, txErr)
	require.False(t, auditCanceled)
}

// ExtractChatParam authorizes the read, then GetAIBridgeChatCost authorizes it
// again. A denial on the second check means the ACL changed in between (a
// read-authz race). Assert it surfaces as 404, not 500.
func TestGetChatCostSurfacesReadAuthzRace(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	dbm := dbmock.NewMockStore(ctrl)
	chat := database.Chat{
		ID:             uuid.New(),
		OrganizationID: uuid.New(),
		OwnerID:        uuid.New(),
	}

	dbm.EXPECT().GetChatByID(gomock.Any(), chat.ID).Return(chat, nil)
	dbm.EXPECT().GetAIBridgeChatCost(gomock.Any(), chat.ID).Return(
		database.GetAIBridgeChatCostRow{},
		dbauthz.NotAuthorizedError{Err: sql.ErrNoRows},
	)

	api := &API{Options: &Options{Database: dbm}}
	rtr := chi.NewRouter()
	rtr.With(httpmw.ExtractChatParam(dbm)).Get("/chats/{chat}/cost", api.getChatCost)

	req := httptest.NewRequest(http.MethodGet, "/chats/"+chat.ID.String()+"/cost", nil)
	rec := httptest.NewRecorder()
	rtr.ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()

	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// AI Gateway attributes a subagent's requests to the chat that spawned it, so
// a subagent request must be answered with its root chat's tree cost.
func TestGetChatCostQueriesRootChat(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	dbm := dbmock.NewMockStore(ctrl)
	rootID := uuid.New()
	child := database.Chat{
		ID:             uuid.New(),
		OrganizationID: uuid.New(),
		OwnerID:        uuid.New(),
		ParentChatID:   uuid.NullUUID{UUID: rootID, Valid: true},
		RootChatID:     uuid.NullUUID{UUID: rootID, Valid: true},
	}

	dbm.EXPECT().GetChatByID(gomock.Any(), child.ID).Return(child, nil)
	dbm.EXPECT().GetAIBridgeChatCost(gomock.Any(), rootID).Return(
		database.GetAIBridgeChatCostRow{
			TotalCostMicros:      250,
			RequestCount:         2,
			UnpricedRequestCount: 1,
		},
		nil,
	)

	api := &API{Options: &Options{Database: dbm}}
	rtr := chi.NewRouter()
	rtr.With(httpmw.ExtractChatParam(dbm)).Get("/chats/{chat}/cost", api.getChatCost)

	req := httptest.NewRequest(http.MethodGet, "/chats/"+child.ID.String()+"/cost", nil)
	rec := httptest.NewRecorder()
	rtr.ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	var cost codersdk.ChatCost
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&cost))
	require.Equal(t, child.ID, cost.ChatID)
	require.Equal(t, int64(250), cost.TotalCostMicros)
	require.Equal(t, int64(2), cost.RequestCount)
	require.Equal(t, int64(1), cost.UnpricedRequestCount)
}

func TestGetChatCostFallsBackToParentChat(t *testing.T) {
	t.Parallel()

	dbm := dbmock.NewMockStore(gomock.NewController(t))
	parentID := uuid.New()
	// chats.parent_chat_id and chats.root_chat_id are both ON DELETE SET NULL,
	// so deleting a root leaves descendants with only a parent.
	child := database.Chat{
		ID:           uuid.New(),
		OwnerID:      uuid.New(),
		ParentChatID: uuid.NullUUID{UUID: parentID, Valid: true},
	}

	dbm.EXPECT().GetChatByID(gomock.Any(), child.ID).Return(child, nil)
	dbm.EXPECT().GetAIBridgeChatCost(gomock.Any(), parentID).Return(
		database.GetAIBridgeChatCostRow{TotalCostMicros: 125, RequestCount: 1},
		nil,
	)

	api := &API{Options: &Options{Database: dbm}}
	rtr := chi.NewRouter()
	rtr.With(httpmw.ExtractChatParam(dbm)).Get("/chats/{chat}/cost", api.getChatCost)

	req := httptest.NewRequest(http.MethodGet, "/chats/"+child.ID.String()+"/cost", nil)
	rec := httptest.NewRecorder()
	rtr.ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	var cost codersdk.ChatCost
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&cost))
	require.Equal(t, int64(125), cost.TotalCostMicros)
}

func TestEnrichChatAgentIDs(t *testing.T) {
	t.Parallel()
	newAPI := func(t *testing.T) (*API, *dbmock.MockStore) {
		t.Helper()
		mDB := dbmock.NewMockStore(gomock.NewController(t))
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug)
		return &API{Options: &Options{Database: mDB, Logger: logger}}, mDB
	}
	workspaceID, otherWorkspaceID := uuid.New(), uuid.New()
	rootAgentID, otherAgentID := uuid.New(), uuid.New()
	latestBuildID, otherLatestBuildID := uuid.New(), uuid.New()
	latestBuildIDs := map[uuid.UUID]uuid.UUID{workspaceID: latestBuildID, otherWorkspaceID: otherLatestBuildID}
	row := func(workspaceID, id uuid.UUID, parentID uuid.NullUUID, name string) database.GetWorkspaceAgentsInLatestBuildByWorkspaceIDsRow {
		return database.GetWorkspaceAgentsInLatestBuildByWorkspaceIDsRow{
			WorkspaceID: workspaceID,
			BuildID:     latestBuildIDs[workspaceID],
			WorkspaceAgent: database.WorkspaceAgent{
				ID:       id,
				ParentID: parentID,
				Name:     name,
			},
		}
	}
	t.Run("batch selection and shared workspace", func(t *testing.T) {
		t.Parallel()
		api, mDB := newAPI(t)
		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceIDs(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, ids []uuid.UUID) ([]database.GetWorkspaceAgentsInLatestBuildByWorkspaceIDsRow, error) {
			require.ElementsMatch(t, []uuid.UUID{workspaceID, otherWorkspaceID}, ids)
			return []database.GetWorkspaceAgentsInLatestBuildByWorkspaceIDsRow{
				row(workspaceID, uuid.New(), uuid.NullUUID{UUID: rootAgentID, Valid: true}, "sub"), row(workspaceID, rootAgentID, uuid.NullUUID{}, "root"), row(otherWorkspaceID, otherAgentID, uuid.NullUUID{}, "root"),
			}, nil
		}).Times(1)
		chats := []codersdk.Chat{{WorkspaceID: &workspaceID, Children: []codersdk.Chat{{WorkspaceID: &workspaceID}}}, {WorkspaceID: &otherWorkspaceID}}
		api.enrichChatsWithMissingAgentIDs(testutil.Context(t, testutil.WaitShort), chats)
		require.Equal(t, rootAgentID, *chats[0].AgentID)
		require.Equal(t, rootAgentID, *chats[0].Children[0].AgentID)
		require.Equal(t, otherAgentID, *chats[1].AgentID)
		require.Equal(t, latestBuildID, *chats[0].BuildID)
		require.Equal(t, latestBuildID, *chats[0].Children[0].BuildID)
		require.Equal(t, otherLatestBuildID, *chats[1].BuildID)
	})
	t.Run("query error", func(t *testing.T) {
		t.Parallel()
		api, mDB := newAPI(t)
		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceIDs(gomock.Any(), gomock.Any()).Return(nil, xerrors.New("boom"))
		chats := []codersdk.Chat{{WorkspaceID: &workspaceID}, {WorkspaceID: &otherWorkspaceID}}
		api.enrichChatsWithMissingAgentIDs(testutil.Context(t, testutil.WaitShort), chats)
		require.Nil(t, chats[0].AgentID)
		require.Nil(t, chats[1].AgentID)
	})
	t.Run("selection error keeps persisted values", func(t *testing.T) {
		t.Parallel()
		api, mDB := newAPI(t)
		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceIDs(gomock.Any(), []uuid.UUID{workspaceID}).Return([]database.GetWorkspaceAgentsInLatestBuildByWorkspaceIDsRow{row(workspaceID, uuid.New(), uuid.NullUUID{UUID: rootAgentID, Valid: true}, "sub")}, nil)
		bound := otherAgentID
		boundBuildID := uuid.New()
		chats := []codersdk.Chat{{}, {WorkspaceID: &workspaceID}, {WorkspaceID: &workspaceID, AgentID: &bound, BuildID: &boundBuildID}}
		api.repairChatAgentIDs(testutil.Context(t, testutil.WaitShort), chats)
		require.Nil(t, chats[1].AgentID)
		require.Nil(t, chats[1].BuildID)
		require.Equal(t, bound, *chats[2].AgentID)
		require.Equal(t, boundBuildID, *chats[2].BuildID)
	})
	t.Run("repairs stale and keeps valid bindings", func(t *testing.T) {
		t.Parallel()
		api, mDB := newAPI(t)
		secondRootAgentID := uuid.New()
		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceIDs(gomock.Any(), []uuid.UUID{workspaceID}).Return([]database.GetWorkspaceAgentsInLatestBuildByWorkspaceIDsRow{
			row(workspaceID, rootAgentID, uuid.NullUUID{}, "a"),
			row(workspaceID, secondRootAgentID, uuid.NullUUID{}, "b"),
		}, nil)
		stale, valid := uuid.New(), secondRootAgentID
		staleBuildID, validBuildID := uuid.New(), uuid.New()
		chats := []codersdk.Chat{
			{WorkspaceID: &workspaceID, AgentID: &stale, BuildID: &staleBuildID},
			{WorkspaceID: &workspaceID, AgentID: &valid, BuildID: &validBuildID},
		}
		api.repairChatAgentIDs(testutil.Context(t, testutil.WaitShort), chats)
		require.Equal(t, rootAgentID, *chats[0].AgentID)
		require.Equal(t, secondRootAgentID, *chats[1].AgentID)
		require.Equal(t, latestBuildID, *chats[0].BuildID)
		require.Equal(t, validBuildID, *chats[1].BuildID)
	})
	t.Run("list mode skips bound chats entirely", func(t *testing.T) {
		t.Parallel()
		api, mDB := newAPI(t)
		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceIDs(gomock.Any(), []uuid.UUID{workspaceID}).Return([]database.GetWorkspaceAgentsInLatestBuildByWorkspaceIDsRow{
			row(workspaceID, rootAgentID, uuid.NullUUID{}, "root"),
		}, nil).Times(1)
		stale := uuid.New()
		chats := []codersdk.Chat{
			{WorkspaceID: &workspaceID},
			{WorkspaceID: &otherWorkspaceID, AgentID: &stale},
		}
		api.enrichChatsWithMissingAgentIDs(testutil.Context(t, testutil.WaitShort), chats)
		require.Equal(t, rootAgentID, *chats[0].AgentID)
		require.Equal(t, stale, *chats[1].AgentID)
	})
	t.Run("no bound workspaces skips the query", func(t *testing.T) {
		t.Parallel()
		api, _ := newAPI(t)
		chats := []codersdk.Chat{{AgentID: &rootAgentID}, {}}
		api.repairChatAgentIDs(testutil.Context(t, testutil.WaitShort), chats)
		require.Equal(t, rootAgentID, *chats[0].AgentID)
		require.Nil(t, chats[1].AgentID)
	})
}

func TestValidateChatModelProviderOptions_AnthropicThinkingDisplay(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		display string
		wantErr string
	}{
		{name: "Summarized", display: "summarized"},
		{name: "Omitted", display: " omitted "},
		{name: "Empty", display: " "},
		{
			name:    "Invalid",
			display: "summrized",
			wantErr: "provider_options.anthropic.thinking_display must be one of summarized, omitted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			display := tt.display
			err := validateChatModelProviderOptions(&codersdk.ChatModelProviderOptions{
				Anthropic: &codersdk.ChatModelAnthropicProviderOptions{
					ThinkingDisplay: &display,
				},
			})
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateChatModelProviderOptions_GoogleThinkingLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		level   *string
		budget  *int64
		wantErr string
	}{
		{name: "Minimal", level: ptr.Ref("minimal")},
		{name: "High", level: ptr.Ref(" HIGH ")},
		{name: "Empty", level: ptr.Ref(" ")},
		{name: "NilLevelWithBudget", budget: ptr.Ref(int64(2048))},
		{name: "EmptyLevelWithBudget", level: ptr.Ref(""), budget: ptr.Ref(int64(2048))},
		{
			name:    "Invalid",
			level:   ptr.Ref("ultra"),
			wantErr: "provider_options.google.thinking_config.thinking_level must be one of minimal, low, medium, high",
		},
		{
			name:    "LevelWithBudget",
			level:   ptr.Ref("high"),
			budget:  ptr.Ref(int64(2048)),
			wantErr: "provider_options.google.thinking_config.thinking_level cannot be combined with thinking_budget",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := validateChatModelProviderOptions(&codersdk.ChatModelProviderOptions{
				Google: &codersdk.ChatModelGoogleProviderOptions{
					ThinkingConfig: &codersdk.ChatModelGoogleThinkingConfig{
						ThinkingLevel:  tt.level,
						ThinkingBudget: tt.budget,
					},
				},
			})
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateChatModelConfigProviderModel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		model      string
		provider   database.AIProvider
		wantErr    bool
		wantDetail string
	}{
		{
			name:  "OpenRouterNameWithOpenAITypeAndSlashModel",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name: "openrouter",
				Type: database.AIProviderTypeOpenai,
			},
			wantErr:    true,
			wantDetail: "Change the AI provider type to openrouter or openai-compat.",
		},
		{
			name:  "OpenRouterNameWithWhitespaceAndCase",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name: " OpenRouter ",
				Type: database.AIProviderTypeOpenai,
			},
			wantErr:    true,
			wantDetail: "Change the AI provider type to openrouter or openai-compat.",
		},
		{
			name:  "OpenRouterHostWithOpenAITypeAndSlashModel",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name:    "private-relay",
				Type:    database.AIProviderTypeOpenai,
				BaseUrl: "https://openrouter.ai/api/v1",
			},
			wantErr:    true,
			wantDetail: "Change the AI provider type to openrouter or openai-compat.",
		},
		{
			name:  "OpenRouterHostWithPort",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name:    "private-relay",
				Type:    database.AIProviderTypeOpenai,
				BaseUrl: "https://openrouter.ai:443/api/v1",
			},
			wantErr:    true,
			wantDetail: "Change the AI provider type to openrouter or openai-compat.",
		},
		{
			name:  "OpenRouterSubdomainWithOpenAIType",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name:    "private-relay",
				Type:    database.AIProviderTypeOpenai,
				BaseUrl: "https://api.openrouter.ai/v1",
			},
			wantErr:    true,
			wantDetail: "Change the AI provider type to openrouter or openai-compat.",
		},
		{
			name:  "OpenRouterTypeAllowsSlashModel",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name: "openrouter",
				Type: database.AIProviderTypeOpenrouter,
			},
		},
		{
			name:  "OpenAICompatTypeAllowsSlashModel",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name: "openrouter",
				Type: database.AIProviderTypeOpenaiCompat,
			},
		},
		{
			name:  "PrivateOpenAIProxyAllowsSlashModel",
			model: "anthropic/claude-opus-4.6",
			provider: database.AIProvider{
				Name:    "private-relay",
				Type:    database.AIProviderTypeOpenai,
				BaseUrl: "https://llm-relay.internal/v1",
			},
		},
		{
			name:  "OpenRouterNameWithPlainModelAllowed",
			model: "gpt-4.1",
			provider: database.AIProvider{
				Name: "openrouter",
				Type: database.AIProviderTypeOpenai,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := validateChatModelConfigProviderModel(tt.provider, tt.model, nil)
			if tt.wantErr {
				require.NotNil(t, got)
				require.Contains(t, got.Response.Detail, tt.wantDetail)
				return
			}
			require.Nil(t, got)
		})
	}
}

func TestWriteChatFileErrorUnavailable(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	rec := httptest.NewRecorder()
	api := &API{}
	handled := api.writeChatFileError(ctx, rec, xerrors.Errorf("link files: %w", chatstate.ErrChatFileUnavailable))
	require.True(t, handled)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	var response codersdk.Response
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&response))
	require.Equal(t, "Chat attachment unavailable.", response.Message)
	require.Equal(t, "An attachment is no longer available. Upload it again and retry.", response.Detail)
}

func TestChatRenderTemplateParameters(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	api := &API{
		Options:   &Options{Database: dbauthzTestStore(t, db)},
		FileCache: files.New(prometheus.NewRegistry(), rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())),
	}
	ctx := testutil.Context(t, testutil.WaitShort)
	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         owner.ID,
	})
	// The parameter is declared only in the template files, and the terraform
	// values row names a provisioner new enough for the dynamic renderer, so
	// the render has to read the files through the file cache.
	templateFiles := dbgen.File(t, db, database.File{
		CreatedBy: owner.ID,
		Data: testutil.CreateTar(t, map[string]string{
			"main.tf": `data "coder_parameter" "region" {
  name = "region"
}`,
		}),
	})
	ready := dbfake.TemplateVersion(t, db).Seed(database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      owner.ID,
	}).FileID(templateFiles.ID).Do()
	err := db.InsertTemplateVersionTerraformValuesByJobID(ctx, database.InsertTemplateVersionTerraformValuesByJobIDParams{
		JobID:               ready.TemplateVersion.JobID,
		CachedPlan:          []byte("{}"),
		UpdatedAt:           dbtime.Now(),
		ProvisionerdVersion: provisionerdproto.CurrentVersion.String(),
	})
	require.NoError(t, err)
	pendingJob := dbgen.ProvisionerJob(t, db, ps, database.ProvisionerJob{
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
		OrganizationID: org.ID,
		InitiatorID:    owner.ID,
	})
	pending := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: ready.Template.ID, Valid: true},
		OrganizationID: org.ID,
		CreatedBy:      owner.ID,
		JobID:          pendingJob.ID,
	})

	params, _, err := api.chatRenderTemplateParameters(ctx, owner.ID, ready.TemplateVersion.ID)
	require.NoError(t, err)
	require.Len(t, params, 1)
	require.Equal(t, "region", params[0].Name)
	require.Zero(t, api.FileCache.Count(), "the render must release the template files")

	_, _, err = api.chatRenderTemplateParameters(ctx, owner.ID, pending.ID)
	require.ErrorIs(t, err, dynamicparameters.ErrTemplateVersionNotReady)
}

// Every ChatModelCallConfig field must classify a config as non-zero when set,
// or unmarshalChatModelCallConfig hides it from API responses while the stored
// value stays active. Fails when a new field is added without a sample here.
func TestIsZeroChatModelCallConfigCoversEveryField(t *testing.T) {
	t.Parallel()

	sampled := codersdk.ChatModelCallConfig{
		MaxOutputTokens:  new(int64(4096)),
		Temperature:      new(0.7),
		TopP:             new(0.9),
		TopK:             new(int64(40)),
		PresencePenalty:  new(0.1),
		FrequencyPenalty: new(0.2),
		ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{
			Default: new("medium"),
		},
		OpenAIConfig: &codersdk.ChatModelOpenAIConfig{
			UseResponsesAPI: new(true),
		},
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			OpenAI: &codersdk.ChatModelOpenAIProviderOptions{},
		},
	}

	require.True(t, isZeroChatModelCallConfig(nil))
	require.True(t, isZeroChatModelCallConfig(&codersdk.ChatModelCallConfig{}))

	sampledValue := reflect.ValueOf(sampled)
	for i := 0; i < sampledValue.NumField(); i++ {
		field := sampledValue.Type().Field(i)
		require.Falsef(t, sampledValue.Field(i).IsZero(),
			"field %s needs a non-zero sample value", field.Name)

		config := &codersdk.ChatModelCallConfig{}
		reflect.ValueOf(config).Elem().Field(i).Set(sampledValue.Field(i))
		require.Falsef(t, isZeroChatModelCallConfig(config),
			"isZeroChatModelCallConfig ignores field %s", field.Name)
	}
}

func TestMaybeWriteManualTitleTimeoutErr(t *testing.T) {
	t.Parallel()

	// canceledCtx returns a context whose Err reports context.Canceled,
	// mirroring a request whose caller disconnected.
	canceledCtx := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}

	tests := []struct {
		name        string
		ctx         context.Context
		err         error
		wantWrote   bool
		wantStatus  int
		wantMessage string
	}{
		{
			// A genuine title timeout is tagged with the chatd sentinel
			// and wrapped several layers deep, so the handler must match
			// with errors.Is.
			name: "TitleTimeoutSentinelMapsTo504",
			ctx:  context.Background(),
			err: xerrors.Errorf(
				"generate manual title: %w",
				errors.Join(chatd.ErrManualTitleTimedOut, context.DeadlineExceeded),
			),
			wantWrote:   true,
			wantStatus:  http.StatusGatewayTimeout,
			wantMessage: "Title generation timed out. Try again or rename manually.",
		},
		{
			// A provider failure can wrap an unrelated transport deadline
			// while the title deadline never expired. Without the chatd
			// sentinel this must keep the 500 path instead of a
			// misleading 504.
			name:      "BareDeadlineWithoutSentinelFallsThrough",
			ctx:       context.Background(),
			err:       xerrors.Errorf("provider call failed: %w", context.DeadlineExceeded),
			wantWrote: false,
		},
		{
			// The caller disconnected, so ctx.Err() confirms the cancel
			// and the handler reports a client-closed request.
			name:        "CanceledWithCanceledCtxMapsTo499",
			ctx:         canceledCtx(),
			err:         xerrors.Errorf("generate manual title: %w", context.Canceled),
			wantWrote:   true,
			wantStatus:  statusClientClosedRequest,
			wantMessage: "Title generation was canceled.",
		},
		{
			// A provider error can wrap context.Canceled (e.g. an
			// upstream 401) while the request context is still active.
			// Without a live cancel this must fall through to the 500
			// path instead of a misleading 499.
			name:      "CanceledWithLiveCtxFallsThrough",
			ctx:       context.Background(),
			err:       xerrors.Errorf("provider auth failed: %w", context.Canceled),
			wantWrote: false,
		},
		{
			// Unrelated errors must fall through so the handler keeps
			// its existing 500 surface for genuine failures.
			name:      "UnrelatedErrorFallsThrough",
			ctx:       context.Background(),
			err:       xerrors.New("something else"),
			wantWrote: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rw := httptest.NewRecorder()
			wrote := maybeWriteManualTitleTimeoutErr(tt.ctx, rw, tt.err)
			require.Equal(t, tt.wantWrote, wrote)
			if !tt.wantWrote {
				require.Equal(t, http.StatusOK, rw.Code, "must not write a response when err is unrelated")
				return
			}
			require.Equal(t, tt.wantStatus, rw.Code)

			var resp codersdk.Response
			require.NoError(t, json.NewDecoder(rw.Body).Decode(&resp))
			require.Equal(t, tt.wantMessage, resp.Message)
			require.Empty(t, resp.Detail, "translated copy must not leak the raw error detail")
		})
	}
}

func TestIsZeroChatModelCallConfigReasoningModel(t *testing.T) {
	t.Parallel()
	for _, value := range []bool{true, false} {
		config := &codersdk.ChatModelCallConfig{OpenAIConfig: &codersdk.ChatModelOpenAIConfig{ReasoningModel: new(value)}}
		require.False(t, isZeroChatModelCallConfig(config))
	}
	require.True(t, isZeroChatModelCallConfig(&codersdk.ChatModelCallConfig{OpenAIConfig: &codersdk.ChatModelOpenAIConfig{}}))
}

func TestWriteWorkspaceAgentUploadError(t *testing.T) {
	t.Parallel()

	t.Run("AgentStatus", func(t *testing.T) {
		t.Parallel()

		res := &http.Response{
			StatusCode: http.StatusConflict,
			Header: http.Header{
				"Content-Type": []string{"application/json"},
			},
			Body: io.NopCloser(strings.NewReader(`{"message":"too many existing files"}`)),
		}
		err := codersdk.ReadBodyAsError(res)
		rw := httptest.NewRecorder()

		writeWorkspaceAgentUploadError(context.Background(), rw, err)

		require.Equal(t, http.StatusConflict, rw.Code)
		require.Contains(t, rw.Body.String(), "too many existing files")
	})

	t.Run("AgentUnauthorized", func(t *testing.T) {
		t.Parallel()

		rw := httptest.NewRecorder()

		writeWorkspaceAgentUploadError(context.Background(), rw, codersdk.NewError(http.StatusUnauthorized, codersdk.Response{Message: "agent says unauthorized"}))

		require.Equal(t, http.StatusBadGateway, rw.Code)
		require.Contains(t, rw.Body.String(), "Failed to upload file to workspace agent")
	})

	t.Run("OutdatedAgent", func(t *testing.T) {
		t.Parallel()

		res := &http.Response{
			StatusCode: http.StatusNotFound,
			Header: http.Header{
				"Content-Type": []string{"text/plain"},
			},
			Body: io.NopCloser(strings.NewReader("404 page not found")),
		}
		err := codersdk.ReadBodyAsError(res)
		rw := httptest.NewRecorder()

		writeWorkspaceAgentUploadError(context.Background(), rw, err)

		require.Equal(t, http.StatusConflict, rw.Code)
		require.Contains(t, rw.Body.String(), "Restart the workspace")
	})

	t.Run("TransportError", func(t *testing.T) {
		t.Parallel()

		rw := httptest.NewRecorder()

		writeWorkspaceAgentUploadError(context.Background(), rw, xerrors.New("dial failed"))

		require.Equal(t, http.StatusBadGateway, rw.Code)
		require.Contains(t, rw.Body.String(), "Failed to upload file to workspace agent")
		require.NotContains(t, rw.Body.String(), "dial failed")
	})
}

func TestWriteChatDiffLocalFileReadError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		err     error
		status  int
		message string
	}{
		{
			name: "OutdatedAgent",
			err: codersdk.NewError(http.StatusBadRequest, codersdk.Response{
				Message:     "Query parameters have invalid values.",
				Validations: []codersdk.ValidationError{{Field: "root", Detail: "Query param \"root\" is not a valid query param"}},
			}),
			status:  http.StatusConflict,
			message: "Restart the workspace",
		},
		{
			name:    "FileNotFound",
			err:     codersdk.NewError(http.StatusNotFound, codersdk.Response{Message: "openat main.go: no such file or directory"}),
			status:  http.StatusNotFound,
			message: "File no longer exists in the workspace.",
		},
		{
			name:    "AgentInternalError",
			err:     codersdk.NewError(http.StatusInternalServerError, codersdk.Response{Message: "read failed"}),
			status:  http.StatusInternalServerError,
			message: "read failed",
		},
		{
			name:    "AgentUnauthorized",
			err:     codersdk.NewError(http.StatusUnauthorized, codersdk.Response{Message: "agent says unauthorized"}),
			status:  http.StatusBadGateway,
			message: "Failed to read workspace file.",
		},
		{
			name:    "TransportError",
			err:     xerrors.New("dial failed"),
			status:  http.StatusBadGateway,
			message: "Failed to read workspace file.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rw := httptest.NewRecorder()

			writeChatDiffLocalFileReadError(context.Background(), rw, tc.err)

			require.Equal(t, tc.status, rw.Code)
			require.Contains(t, rw.Body.String(), tc.message)
			require.NotContains(t, rw.Body.String(), "dial failed")
		})
	}
}

func TestChatWorkspaceUploadAgent(t *testing.T) {
	t.Parallel()

	alpha := database.WorkspaceAgent{ID: uuid.New(), Name: "alpha", DisplayOrder: 0}
	beta := database.WorkspaceAgent{ID: uuid.New(), Name: "beta", DisplayOrder: 1}
	agents := []database.WorkspaceAgent{beta, alpha}

	tests := []struct {
		name    string
		agentID uuid.NullUUID
		want    uuid.UUID
	}{
		{name: "Unbound", want: alpha.ID},
		{name: "BoundAgentPreferred", agentID: uuid.NullUUID{UUID: beta.ID, Valid: true}, want: beta.ID},
		{name: "StaleBindingFallsBack", agentID: uuid.NullUUID{UUID: uuid.New(), Valid: true}, want: alpha.ID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := chatWorkspaceUploadAgent(database.Chat{AgentID: tt.agentID}, agents)
			require.NoError(t, err)
			require.Equal(t, tt.want, got.ID)
		})
	}
}

func TestWorkspaceUsageReader(t *testing.T) {
	t.Parallel()

	clock := quartz.NewMock(t)
	var reports int
	reader := &workspaceUsageReader{
		r:      iotest.OneByteReader(strings.NewReader("abcd")),
		clock:  clock,
		report: func() { reports++ },
	}
	reader.reportNow()
	require.Equal(t, 1, reports)

	buf := make([]byte, 1)
	read := func() {
		t.Helper()
		_, err := reader.Read(buf)
		require.NoError(t, err)
	}

	read()
	clock.Advance(chatWorkspaceUploadUsageInterval - time.Second)
	read()
	require.Equal(t, 1, reports, "reported before the interval elapsed")

	clock.Advance(time.Second)
	read()
	require.Equal(t, 2, reports, "did not report once the interval elapsed")

	read()
	require.Equal(t, 2, reports)
	require.EqualValues(t, 4, reader.bytesRead.Load())

	clock.Advance(chatWorkspaceUploadUsageInterval)
	n, err := reader.Read(buf)
	require.Zero(t, n)
	require.ErrorIs(t, err, io.EOF)
	require.Equal(t, 2, reports, "empty reads must not count as usage")
}

func TestNormalizeWorkspaceFileReference(t *testing.T) {
	t.Parallel()

	chatID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	otherChatID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	tests := []struct {
		name     string
		chatID   uuid.UUID
		path     string
		fileName string
		want     string
	}{
		{
			name:     "LinuxPath",
			chatID:   chatID,
			path:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
			fileName: "data.csv",
			want:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
		},
		{
			name:     "WindowsPath",
			chatID:   chatID,
			path:     `C:\Users\coder\.coder\chats\00000000-0000-0000-0000-000000000001\files\data.csv`,
			fileName: "data.csv",
			want:     `C:\Users\coder\.coder\chats\00000000-0000-0000-0000-000000000001\files\data.csv`,
		},
		{
			name:     "NilChatID",
			chatID:   uuid.Nil,
			path:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
			fileName: "data.csv",
		},
		{
			name:     "Traversal",
			chatID:   chatID,
			path:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/../data.csv",
			fileName: "data.csv",
		},
		{
			name:     "MismatchedChatID",
			chatID:   otherChatID,
			path:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
			fileName: "data.csv",
		},
		{
			name:     "NULInPath",
			chatID:   chatID,
			path:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data\x00.csv",
			fileName: "data\x00.csv",
		},
		{
			name:     "NameWithSeparator",
			chatID:   chatID,
			path:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
			fileName: "nested/data.csv",
		},
		{
			name:     "UncleanPrefixIsCleaned",
			chatID:   chatID,
			path:     " /home/coder/./tmp/../.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv ",
			fileName: "data.csv",
			want:     "/home/coder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
		},
		{
			name:     "WindowsUncleanPrefixIsCleaned",
			chatID:   chatID,
			path:     `C:\Users\coder\tmp\..\.coder\chats\00000000-0000-0000-0000-000000000001\files\data.csv`,
			fileName: "data.csv",
			want:     `C:\Users\coder\.coder\chats\00000000-0000-0000-0000-000000000001\files\data.csv`,
		},
		{
			name:     "NewlineInPrefix",
			chatID:   chatID,
			path:     "/home/co\nder/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
			fileName: "data.csv",
		},
		{
			name:     "PathTooLong",
			chatID:   chatID,
			path:     "/" + strings.Repeat("a", 4096) + "/.coder/chats/00000000-0000-0000-0000-000000000001/files/data.csv",
			fileName: "data.csv",
		},
		{
			name:     "ArbitraryAbsolutePath",
			chatID:   chatID,
			path:     "/etc/passwd",
			fileName: "passwd",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := normalizeWorkspaceFileReference(tt.chatID, tt.path, tt.fileName)
			require.Equal(t, tt.want != "", ok)
			require.Equal(t, tt.want, got)
		})
	}
}
