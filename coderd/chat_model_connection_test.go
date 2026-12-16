package coderd_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/serpent"
)

func TestTestChatModel(t *testing.T) {
	t.Parallel()

	const (
		centralKey = "sk-central-key"
		userKey    = "sk-user-own-key"
	)

	values := coderdtest.DeploymentValues(t)
	values.AI.BridgeConfig.AllowBYOK = serpent.Bool(true)
	client, _, api := coderdtest.NewWithAPI(t, newChatTestOptions(t, values))
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	owner := coderdtest.CreateFirstUser(t, client)
	memberClient, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	db := api.Database

	// A closed listener gives a base URL that refuses connections.
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	// An organization where the owner's AI budget is zero, so already exceeded.
	//nolint:gocritic // Test setup writes fixtures directly.
	sysCtx := dbauthz.AsSystemRestricted(testutil.Context(t, testutil.WaitLong))
	budgetOrg := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: budgetOrg.ID, UserID: owner.UserID})
	budgetGroup := dbgen.Group(t, db, database.Group{OrganizationID: budgetOrg.ID})
	dbgen.GroupMember(t, db, database.GroupMemberTable{UserID: owner.UserID, GroupID: budgetGroup.ID})
	_, err := db.UpsertGroupAIBudget(sysCtx, database.UpsertGroupAIBudgetParams{GroupID: budgetGroup.ID, SpendLimitMicros: 0})
	require.NoError(t, err)

	otherOrg := dbgen.Organization(t, db, database.Organization{})

	okResponse := func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("OK")...)
	}
	errorResponse := func(status int, code, message string) func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
		return func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			return chattest.OpenAIResponse{Error: &chattest.ErrorResponse{
				StatusCode: status,
				Type:       "invalid_request_error",
				Code:       code,
				Message:    message,
			}}
		}
	}

	tests := []struct {
		name string
		// upstream answers the test request. Nil means none may be sent.
		upstream       func(*chattest.OpenAIRequest) chattest.OpenAIResponse
		baseURL        string
		noCentralKey   bool
		duplicateKey   bool
		disabled       bool
		organizationID uuid.UUID
		wantStatus     codersdk.ChatModelTestStatus
		wantStatusCode int
		wantNoDetail   bool
	}{
		{
			name:       "OK",
			upstream:   okResponse,
			wantStatus: codersdk.ChatModelTestStatusOK,
		},
		{
			// AI Gateway answers 502 once every key in the provider's pool
			// fails authentication.
			name:           "CredentialsRejected",
			upstream:       errorResponse(http.StatusUnauthorized, "invalid_api_key", "Incorrect API key provided: sk-cent***-key."),
			wantStatus:     codersdk.ChatModelTestStatusCredentialsRejected,
			wantStatusCode: http.StatusBadGateway,
			wantNoDetail:   true,
		},
		{
			name:           "ModelAccessDenied",
			upstream:       errorResponse(http.StatusForbidden, "model_access_denied", "Project does not have access to the model."),
			wantStatus:     codersdk.ChatModelTestStatusModelAccessDenied,
			wantStatusCode: http.StatusForbidden,
			wantNoDetail:   true,
		},
		{
			name:           "ModelNotFound",
			upstream:       errorResponse(http.StatusNotFound, "model_not_found", "The model does not exist."),
			wantStatus:     codersdk.ChatModelTestStatusModelNotFound,
			wantStatusCode: http.StatusNotFound,
		},
		{
			name:           "ProviderError",
			upstream:       errorResponse(http.StatusBadRequest, "invalid_value", "Unsupported parameter."),
			wantStatus:     codersdk.ChatModelTestStatusProviderError,
			wantStatusCode: http.StatusBadRequest,
		},
		{
			name:           "Unreachable",
			baseURL:        closedURL,
			wantStatus:     codersdk.ChatModelTestStatusUnreachable,
			wantStatusCode: http.StatusBadGateway,
		},
		{
			name:           "BudgetExceeded",
			organizationID: budgetOrg.ID,
			wantStatus:     codersdk.ChatModelTestStatusBudgetExceeded,
			wantStatusCode: http.StatusTooManyRequests,
		},
		{
			name:         "NoCentralCredential",
			noCentralKey: true,
			wantStatus:   codersdk.ChatModelTestStatusNoCentralCredential,
		},
		{
			// The provider API rejects duplicate keys, so the fixture inserts
			// one directly. AI Gateway cannot build a key pool from them.
			name:         "ProviderBuildError",
			duplicateKey: true,
			wantStatus:   codersdk.ChatModelTestStatusProviderError,
			wantNoDetail: true,
		},
		{
			name:       "ProviderDisabled",
			disabled:   true,
			wantStatus: codersdk.ChatModelTestStatusProviderDisabled,
		},
		{
			name:           "NotOrganizationMember",
			organizationID: otherOrg.ID,
			wantStatus:     codersdk.ChatModelTestStatusNotOrganizationMember,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			var requests atomic.Int32
			baseURL := tt.baseURL
			if baseURL == "" {
				baseURL = chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					requests.Add(1)
					// Only the provider's key, with the output capped.
					assert.Equal(t, "Bearer "+centralKey, req.Header.Get("Authorization"))
					var body struct {
						MaxTokens int64 `json:"max_tokens"`
					}
					assert.NoError(t, json.Unmarshal(req.RawBody, &body))
					assert.Equal(t, int64(1024), body.MaxTokens)
					if tt.upstream == nil {
						t.Error("the test must not send a request")
						return okResponse(req)
					}
					return tt.upstream(req)
				})
			}
			createReq := codersdk.CreateAIProviderRequest{
				Type:    codersdk.AIProviderTypeOpenAICompat,
				Name:    "test-" + uuid.NewString(),
				BaseURL: baseURL,
				Enabled: !tt.disabled,
			}
			if !tt.noCentralKey {
				createReq.APIKeys = []string{centralKey}
			}
			provider, err := client.CreateAIProvider(ctx, createReq)
			require.NoError(t, err)
			if tt.duplicateKey {
				dbgen.AIProviderKey(t, db, database.AIProviderKey{ProviderID: provider.ID, APIKey: centralKey})
			}
			if !tt.disabled {
				// The caller's own key must never reach the provider.
				_, err = client.UpsertUserAIProviderKey(ctx, codersdk.Me, provider.ID, codersdk.CreateUserAIProviderKeyRequest{APIKey: userKey})
				require.NoError(t, err)
			}

			organizationID := tt.organizationID
			if organizationID == uuid.Nil {
				organizationID = owner.OrganizationID
			}
			result, err := client.TestChatModel(ctx, organizationID, codersdk.TestChatModelRequest{
				AIProviderID: provider.ID,
				Model:        coderdtest.TestChatModelOpenAICompat,
			})
			require.NoError(t, err)
			require.Equal(t, tt.wantStatus, result.Status, "result: %+v", result)
			require.Equal(t, tt.wantStatusCode, result.StatusCode)
			if tt.wantNoDetail {
				require.Empty(t, result.Detail)
			}
			if tt.upstream == nil {
				require.Zero(t, requests.Load())
			}
		})
	}

	t.Run("GatewayUnavailable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// No embedded AI Gateway is started on this server.
		client := coderdtest.New(t, newChatTestOptions(t, coderdtest.DeploymentValues(t)))
		owner := coderdtest.CreateFirstUser(t, client)
		provider, err := client.CreateAIProvider(ctx, codersdk.CreateAIProviderRequest{
			Type:    codersdk.AIProviderTypeOpenAICompat,
			Name:    "test-" + uuid.NewString(),
			BaseURL: closedURL,
			APIKeys: []string{centralKey},
			Enabled: true,
		})
		require.NoError(t, err)

		result, err := client.TestChatModel(ctx, owner.OrganizationID, codersdk.TestChatModelRequest{
			AIProviderID: provider.ID,
			Model:        coderdtest.TestChatModelOpenAICompat,
		})
		require.NoError(t, err)
		require.Equal(t, codersdk.ChatModelTestStatusGatewayUnavailable, result.Status, "result: %+v", result)
	})

	t.Run("RequiresModelPermission", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := memberClient.TestChatModel(ctx, owner.OrganizationID, codersdk.TestChatModelRequest{
			AIProviderID: uuid.New(),
			Model:        coderdtest.TestChatModelOpenAICompat,
		})
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusForbidden, sdkErr.StatusCode())
	})
}
