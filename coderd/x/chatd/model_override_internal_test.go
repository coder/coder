package chatd

import (
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestResolveModelOverride(t *testing.T) {
	t.Parallel()

	flows := []struct {
		name string
		spec modelOverrideSpec
	}{
		{
			name: "Title",
			spec: modelOverrideSpec{
				context:             titleGenerationOverrideContext,
				failIfUnavailable:   true,
				failIfNoProviderKey: true,
			},
		},
		{
			name: "Compaction",
			spec: modelOverrideSpec{context: compactionOverrideContext},
		},
		{
			name: "Subagent",
			spec: modelOverrideSpec{context: string(codersdk.ChatModelOverrideContextGeneral)},
		},
		{
			name: "Advisor",
			spec: modelOverrideSpec{
				context:             advisorOverrideContext,
				failIfNoProviderKey: true,
			},
		},
	}

	always := func(modelOverrideSpec) bool { return true }
	ifFailIfUnavailable := func(spec modelOverrideSpec) bool { return spec.failIfUnavailable }
	tests := []struct {
		name        string
		overrideErr error
		configErr   error
		provider    *database.AIProviderSummary
		providerErr error
		allowBYOK   bool
		userKey     string
		wantErr     func(modelOverrideSpec) bool
		wantSet     bool
		wantModel   bool
	}{
		{
			name:        "NoRow",
			overrideErr: sql.ErrNoRows,
		},
		{
			name:        "QueryError",
			overrideErr: sql.ErrConnDone,
			wantErr:     always,
		},
		{
			name:      "MissingConfig",
			configErr: sql.ErrNoRows,
			wantErr:   ifFailIfUnavailable,
			wantSet:   true,
		},
		{
			name:      "NotAuthorizedConfig",
			configErr: dbauthz.NotAuthorizedError{},
			wantErr:   ifFailIfUnavailable,
			wantSet:   true,
		},
		{
			name:      "ConfigError",
			configErr: sql.ErrConnDone,
			wantErr:   always,
			wantSet:   true,
		},
		{
			name:     "DisabledProvider",
			provider: &database.AIProviderSummary{Type: database.AIProviderTypeOpenai},
			wantErr:  ifFailIfUnavailable,
			wantSet:  true,
		},
		{
			name:     "InvalidConfig",
			provider: &database.AIProviderSummary{Type: database.AIProviderType("invalid"), Enabled: true},
			wantErr:  ifFailIfUnavailable,
			wantSet:  true,
		},
		{
			name:        "ProviderError",
			providerErr: sql.ErrConnDone,
			wantErr:     always,
			wantSet:     true,
		},
		{
			name:     "MissingCredentials",
			provider: &database.AIProviderSummary{Name: "primary-openai", Type: database.AIProviderTypeOpenai, Enabled: true},
			wantErr:  func(spec modelOverrideSpec) bool { return spec.failIfNoProviderKey },
			wantSet:  true,
		},
		{
			name:      "Usable",
			provider:  &database.AIProviderSummary{Name: "primary-openai", Type: database.AIProviderTypeOpenai, Enabled: true, HasKey: true},
			wantSet:   true,
			wantModel: true,
		},
		{
			name:      "UserKey",
			allowBYOK: true,
			provider:  &database.AIProviderSummary{Name: "primary-openai", Type: database.AIProviderTypeOpenai, Enabled: true},
			userKey:   "sk-user",
			wantSet:   true,
			wantModel: true,
		},
	}

	for _, flow := range flows {
		for _, test := range tests {
			t.Run(flow.name+"/"+test.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitShort)
				db := dbmock.NewMockStore(gomock.NewController(t))
				chat, _ := titleOverrideTestChatAndMessages(t)
				providerID := uuid.New()
				config := titleOverrideModelConfig("gpt-4.1", true)
				config.OrganizationID = chat.OrganizationID
				config.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}
				spec := flow.spec
				spec.ownerID = chat.OwnerID
				spec.organizationID = chat.OrganizationID

				if test.overrideErr != nil {
					db.EXPECT().GetChatOrganizationModelOverride(gomock.Any(), modelOverrideParams(chat, spec.context)).Return(database.ChatOrganizationModelOverride{}, test.overrideErr)
				} else {
					db.EXPECT().GetChatOrganizationModelOverride(gomock.Any(), modelOverrideParams(chat, spec.context)).Return(orgModelOverride(chat, spec.context, config.ID, "high"), nil)
					if test.configErr != nil {
						db.EXPECT().GetChatModelConfigByID(gomock.Any(), config.ID).Return(database.ChatModelConfig{}, test.configErr)
					} else {
						db.EXPECT().GetChatModelConfigByID(gomock.Any(), config.ID).Return(config, nil)
						if test.providerErr != nil {
							db.EXPECT().GetAIProviderSummaryByID(gomock.Any(), providerID).Return(database.AIProviderSummary{}, test.providerErr)
						} else if test.provider != nil {
							provider := *test.provider
							provider.ID = providerID
							expectAIProvider(db, provider)
						}
						if test.userKey != "" {
							expectUserAIProviderKey(db, chat.OwnerID, providerID, test.userKey, nil)
						}
					}
				}

				server := titleOverrideTestServer(db, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}))
				server.allowBYOK = test.allowBYOK
				resolved, err := server.resolveModelOverride(ctx, spec)
				wantErr := test.wantErr != nil && test.wantErr(spec)
				if wantErr {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, test.wantSet && wantErr || test.wantModel, resolved.Set)
				require.Equal(t, test.wantSet && !wantErr && !test.wantModel, resolved.Unavailable)
				if test.wantModel {
					require.Equal(t, config.ID, resolved.Config.ID)
					require.Equal(t, ptr.Ref("high"), resolved.ReasoningEffort)
					require.Equal(t, "openai", resolved.ResolvedProvider)
					require.Equal(t, "gpt-4.1", resolved.ResolvedModel)
				}
			})
		}
	}
}

func modelOverrideParams(chat database.Chat, context string) database.GetChatOrganizationModelOverrideParams {
	return database.GetChatOrganizationModelOverrideParams{
		OrganizationID: chat.OrganizationID,
		Context:        context,
	}
}

func orgModelOverride(chat database.Chat, context string, modelConfigID uuid.UUID, effort string) database.ChatOrganizationModelOverride {
	return database.ChatOrganizationModelOverride{
		OrganizationID:  chat.OrganizationID,
		Context:         context,
		ModelConfigID:   modelConfigID,
		ReasoningEffort: sql.NullString{String: effort, Valid: effort != ""},
	}
}
