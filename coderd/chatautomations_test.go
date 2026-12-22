package coderd_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd/chatautomation"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

//nolint:tparallel,paralleltest // Subtests share one deployment and auditor, and delete rows in order.
func TestChatAutomations(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	values := coderdtest.DeploymentValues(t)
	values.Experiments = []string{string(codersdk.ExperimentChatAutomations)}
	auditor := audit.NewMock()
	ownerClient := coderdtest.New(t, &coderdtest.Options{
		DeploymentValues: values, Database: db, Pubsub: ps, Auditor: auditor, ChatWorkerDisabled: true,
	})
	first := coderdtest.CreateFirstUser(t, ownerClient)
	org := first.OrganizationID
	memberClient, member := coderdtest.CreateAnotherUser(t, ownerClient, org)
	_, other := coderdtest.CreateAnotherUser(t, ownerClient, org)
	adminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, org, rbac.ScopedRoleOrgAdmin(org))
	// dbgen copies SitePermissions into every permission set.
	reader := dbgen.CustomRole(t, db, database.CustomRole{
		OrganizationID:  uuid.NullUUID{UUID: org, Valid: true},
		SitePermissions: []database.CustomRolePermission{{ResourceType: rbac.ResourceChatAutomation.Type, Action: policy.ActionRead}},
	})
	readerClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, org, rbac.RoleIdentifier{Name: reader.Name, OrganizationID: org})
	asMember := codersdk.NewExperimentalClient(memberClient)
	asAdmin := codersdk.NewExperimentalClient(adminClient)
	asReader := codersdk.NewExperimentalClient(readerClient)

	provider := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		OrganizationID: org, AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true}, IsDefault: true,
	})
	target := dbgen.Chat(t, db, database.Chat{OrganizationID: org, OwnerID: member.ID, LastModelConfigID: model.ID, Title: "Target"})
	// A daily schedule in a zone with daylight saving time.
	mine := dbgen.ChatAutomation(t, db, database.ChatAutomation{
		OrganizationID: org, OwnerID: member.ID, Enabled: true, Prompt: "Review 100% of changes",
		TargetChatID:     uuid.NullUUID{UUID: target.ID, Valid: true},
		ScheduleCron:     sql.NullString{String: "30 9 * * *", Valid: true},
		ScheduleTimeZone: sql.NullString{String: "America/New_York", Valid: true},
	})
	theirs := dbgen.ChatAutomation(t, db, database.ChatAutomation{OrganizationID: org, OwnerID: other.ID})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	// The member can read its row there, so only the path's organization
	// hides it.
	dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: otherOrg.ID, UserID: member.ID})
	elsewhere := dbgen.ChatAutomation(t, db, database.ChatAutomation{OrganizationID: otherOrg.ID, OwnerID: member.ID})
	ctx := testutil.Context(t, testutil.WaitLong)
	_, err := sqlDB.ExecContext(ctx, `UPDATE chat_automations SET last_run_at = now(), last_run_outcome = 'skipped',
		last_run_reason = 'chat_busy', last_run_chat_id = $1 WHERE id = $2`, target.ID, mine.ID)
	require.NoError(t, err)

	listIDs := func(t *testing.T, client *codersdk.ExperimentalClient, owner string) []uuid.UUID {
		t.Helper()
		list, err := client.ChatAutomations(ctx, org, owner)
		require.NoError(t, err)
		out := []uuid.UUID{}
		for _, a := range list {
			out = append(out, a.ID)
		}
		return out
	}
	status := func(t *testing.T, err error) int {
		t.Helper()
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		return sdkErr.StatusCode()
	}

	t.Run("List", func(t *testing.T) {
		// RBAC limits a member to its own rows, and the path limits every
		// caller to one organization.
		require.Equal(t, []uuid.UUID{mine.ID}, listIDs(t, asMember, ""))
		require.ElementsMatch(t, []uuid.UUID{mine.ID, theirs.ID}, listIDs(t, asAdmin, ""))
		for owner, want := range map[string][]uuid.UUID{
			codersdk.Me:        {},
			member.ID.String(): {mine.ID},
			other.Username:     {theirs.ID},
			uuid.Nil.String():  {},
		} {
			require.Equal(t, want, listIDs(t, asAdmin, owner), "owner %q", owner)
		}
	})

	t.Run("ListFiltered", func(t *testing.T) {
		for _, tc := range []struct {
			filter codersdk.ChatAutomationsFilter
			want   uuid.UUID
		}{
			{codersdk.ChatAutomationsFilter{Enabled: new(false)}, theirs.ID},
			{codersdk.ChatAutomationsFilter{Owner: other.Username, Enabled: new(true)}, uuid.Nil},
			{codersdk.ChatAutomationsFilter{Search: "100% OF", Enabled: new(true)}, mine.ID},
			{codersdk.ChatAutomationsFilter{Search: mine.Name}, mine.ID},
			{codersdk.ChatAutomationsFilter{Search: mine.ScheduleCron.String}, uuid.Nil},
			{codersdk.ChatAutomationsFilter{Search: "09:30 AM America/New_York"}, uuid.Nil},
			{codersdk.ChatAutomationsFilter{Search: other.Username}, theirs.ID},
		} {
			got, err := asAdmin.ChatAutomationsWithFilter(ctx, org, tc.filter)
			require.NoError(t, err)
			if tc.want == uuid.Nil {
				require.Empty(t, got)
				continue
			}
			require.Len(t, got, 1, "filter %+v", tc.filter)
			require.Equal(t, tc.want, got[0].ID)
		}
		got, err := asMember.ChatAutomationsWithFilter(ctx, org, codersdk.ChatAutomationsFilter{Search: theirs.Name})
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("EventSettings", func(t *testing.T) {
		config := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: otherOrg.ID})
		event, err := db.InsertChatAutomation(ctx, database.InsertChatAutomationParams{
			OrganizationID: otherOrg.ID, OwnerID: member.ID, Name: "Review changes", Prompt: "Check the build.",
			Kind: database.ChatAutomationKindMcpEvent, TargetMode: database.ChatAutomationTargetModeExistingChat,
		})
		require.NoError(t, err)
		_, err = db.InsertChatAutomationMCPSubscription(ctx, database.InsertChatAutomationMCPSubscriptionParams{
			AutomationID: event.ID, MCPServerConfigID: config.ID, EventName: "pull_request.opened", Arguments: json.RawMessage(`{}`),
			Delivery: database.ChatAutomationEventDeliveryPoll, State: database.ChatAutomationSubscriptionStateActive,
			NextPollAt: sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true},
		})
		require.NoError(t, err)
		got, err := asMember.ChatAutomationsWithFilter(ctx, otherOrg.ID, codersdk.ChatAutomationsFilter{Search: "pull_request.opened"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, event.ID, got[0].ID)

		edited, err := asMember.UpdateChatAutomation(ctx, otherOrg.ID, event.ID, codersdk.UpdateChatAutomationRequest{
			Prompt: new("Summarize the build."),
		})
		require.NoError(t, err)
		require.Equal(t, "Summarize the build.", edited.Prompt)
		require.Equal(t, got[0].Event, edited.Event)
		require.Nil(t, edited.ScheduleNextRunAt)
		for _, req := range []codersdk.UpdateChatAutomationRequest{
			{ScheduleCron: new("0 8 * * *")},
			{TargetMode: new(codersdk.ChatAutomationTargetModeNewChat), NewChatModelConfigID: &model.ID},
		} {
			_, err := asMember.UpdateChatAutomation(ctx, otherOrg.ID, event.ID, req)
			require.Equal(t, http.StatusBadRequest, status(t, err))
		}
	})

	t.Run("Get", func(t *testing.T) {
		got, err := asMember.ChatAutomation(ctx, org, mine.ID)
		require.NoError(t, err)
		require.Equal(t, member.Username, got.Owner.Username)
		require.Equal(t, &codersdk.ChatAutomationChat{ID: target.ID, Title: "Target"}, got.TargetChat)
		require.NotNil(t, got.LastRun)
		require.Equal(t, codersdk.ChatAutomationRunOutcomeSkipped, got.LastRun.Outcome)
		require.Equal(t, "chat_busy", got.LastRun.Reason)
		zone, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		require.Len(t, got.NextRunTimes, 5)
		for i, next := range got.NextRunTimes {
			local := next.In(zone)
			require.Equal(t, "09:30", local.Format("15:04"), "run %d", i)
			if i > 0 {
				prev := got.NextRunTimes[i-1].In(zone)
				require.Equal(t, prev.AddDate(0, 0, 1).Format(time.DateOnly), local.Format(time.DateOnly), "run %d", i)
			}
		}

		_, err = asMember.ChatAutomation(ctx, org, theirs.ID)
		require.Equal(t, http.StatusNotFound, status(t, err))
		_, err = asMember.ChatAutomation(ctx, org, elsewhere.ID)
		require.Equal(t, http.StatusNotFound, status(t, err))
	})

	t.Run("SettingsRequireOwner", func(t *testing.T) {
		// An administrator can pause this automation but must not run
		// a different prompt as its owner, even in a combined update.
		_, err := asAdmin.UpdateChatAutomation(ctx, org, mine.ID, codersdk.UpdateChatAutomationRequest{
			Enabled: new(false), Prompt: new("Changed by an administrator"),
		})
		require.Equal(t, http.StatusForbidden, status(t, err))
		got, err := asMember.ChatAutomation(ctx, org, mine.ID)
		require.NoError(t, err)
		require.True(t, got.Enabled)
		require.Equal(t, mine.Prompt, got.Prompt)
	})

	t.Run("RunNow", func(t *testing.T) {
		// An administrator manages the automation but cannot send its prompt
		// as the owner.
		_, err := asAdmin.RunChatAutomation(ctx, org, mine.ID)
		require.Equal(t, http.StatusForbidden, status(t, err))
		result, err := asMember.RunChatAutomation(ctx, org, mine.ID)
		require.NoError(t, err)
		require.Equal(t, codersdk.ChatAutomationRunResult{Outcome: codersdk.ChatAutomationRunOutcomeAccepted, ChatID: &target.ID}, result)
	})

	t.Run("Disable", func(t *testing.T) {
		// A reader is refused whether or not the request changes the state.
		for _, enabled := range []bool{true, false} {
			_, err := asReader.UpdateChatAutomation(ctx, org, mine.ID, codersdk.UpdateChatAutomationRequest{Enabled: new(enabled)})
			require.Equal(t, http.StatusForbidden, status(t, err), "enabled %v", enabled)
		}
		got, err := asAdmin.UpdateChatAutomation(ctx, org, mine.ID, codersdk.UpdateChatAutomationRequest{Enabled: new(false)})
		require.NoError(t, err)
		require.False(t, got.Enabled)
		require.Nil(t, got.ScheduleNextRunAt)
		// Turning it on again schedules the next occurrence, not a missed one.
		got, err = asMember.UpdateChatAutomation(ctx, org, mine.ID, codersdk.UpdateChatAutomationRequest{Enabled: new(true)})
		require.NoError(t, err)
		require.NotNil(t, got.ScheduleNextRunAt)
		require.WithinDuration(t, got.NextRunTimes[0], *got.ScheduleNextRunAt, 0)
	})

	t.Run("Delete", func(t *testing.T) {
		require.Equal(t, http.StatusNotFound, status(t, asMember.DeleteChatAutomation(ctx, org, theirs.ID)))
		require.Equal(t, http.StatusNotFound, status(t, asMember.DeleteChatAutomation(ctx, org, elsewhere.ID)))
		auditor.ResetLogs()
		require.NoError(t, asMember.DeleteChatAutomation(ctx, org, mine.ID))
		_, err := asMember.ChatAutomation(ctx, org, mine.ID)
		require.Equal(t, http.StatusNotFound, status(t, err))
		logs := auditor.AuditLogs()
		require.Len(t, logs, 1)
		require.Equal(t, database.AuditActionDelete, logs[0].Action)
		require.Equal(t, database.ResourceTypeChatAutomation, logs[0].ResourceType)
		require.Equal(t, mine.ID, logs[0].ResourceID)
		require.Equal(t, []uuid.UUID{theirs.ID}, listIDs(t, asAdmin, ""))
		_, err = db.GetChatAutomationByID(ctx, elsewhere.ID)
		require.NoError(t, err)
	})

	t.Run("ExperimentOff", func(t *testing.T) {
		kept := dbgen.ChatAutomation(t, db, database.ChatAutomation{OrganizationID: org, OwnerID: member.ID})
		_, err := codersdk.NewExperimentalClient(ownerClient).PutExperimentRule(ctx, codersdk.ExperimentChatAutomations, codersdk.PutExperimentRuleRequest{
			Mode:      codersdk.ExperimentRuleModeCondition,
			Condition: fmt.Sprintf("user.username != %q", member.Username),
		})
		require.NoError(t, err)
		_, err = asMember.ChatAutomationsForChat(ctx, target.ID)
		require.Equal(t, http.StatusNotFound, status(t, err))
		_, err = asMember.ChatAutomations(ctx, org, "")
		require.Equal(t, http.StatusNotFound, status(t, err))
		_, err = asMember.ChatAutomation(ctx, org, kept.ID)
		require.Equal(t, http.StatusNotFound, status(t, err))
		require.Equal(t, http.StatusNotFound, status(t, asMember.DeleteChatAutomation(ctx, org, kept.ID)))
		require.ElementsMatch(t, []uuid.UUID{kept.ID, theirs.ID}, listIDs(t, asAdmin, ""))
	})
}

func TestChatAutomationsForChat(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	values := coderdtest.DeploymentValues(t)
	values.Experiments = []string{string(codersdk.ExperimentChatAutomations)}
	ownerClient := coderdtest.New(t, &coderdtest.Options{
		DeploymentValues: values, Database: db, Pubsub: ps, ChatWorkerDisabled: true,
	})
	org := coderdtest.CreateFirstUser(t, ownerClient).OrganizationID
	memberClient, member := coderdtest.CreateAnotherUser(t, ownerClient, org)
	readerClient, reader := coderdtest.CreateAnotherUser(t, ownerClient, org)
	asMember := codersdk.NewExperimentalClient(memberClient)
	asReader := codersdk.NewExperimentalClient(readerClient)
	ctx := testutil.Context(t, testutil.WaitLong)
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{OrganizationID: org})
	creator := dbgen.ChatAutomation(t, db, database.ChatAutomation{
		OrganizationID: org, OwnerID: member.ID, TargetMode: database.ChatAutomationTargetModeNewChat,
		NewChatModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true},
	})
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID: org, OwnerID: member.ID, LastModelConfigID: model.ID,
		AutomationID: uuid.NullUUID{UUID: creator.ID, Valid: true},
	})
	target := dbgen.ChatAutomation(t, db, database.ChatAutomation{
		OrganizationID: org, OwnerID: member.ID, Enabled: true,
		TargetChatID: uuid.NullUUID{UUID: chat.ID, Valid: true},
	})
	// A chat creating an automation is not the same as an automation
	// creating the chat. The former alone does not associate it here.
	dbgen.ChatAutomation(t, db, database.ChatAutomation{
		OrganizationID: org, OwnerID: member.ID,
		CreatedByChatID: uuid.NullUUID{UUID: chat.ID, Valid: true},
	})
	// The database allows cross-organization references. Even a site owner
	// must only get automations from the chat's organization.
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	dbgen.ChatAutomation(t, db, database.ChatAutomation{
		OrganizationID: otherOrg.ID, OwnerID: member.ID,
		TargetChatID: uuid.NullUUID{UUID: chat.ID, Valid: true},
	})
	for _, client := range []*codersdk.ExperimentalClient{asMember, codersdk.NewExperimentalClient(ownerClient)} {
		got, err := client.ChatAutomationsForChat(ctx, chat.ID)
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.ElementsMatch(t, []uuid.UUID{creator.ID, target.ID}, []uuid.UUID{got[0].ID, got[1].ID})
		for _, automation := range got {
			require.Equal(t, automation.ID == target.ID, automation.Enabled)
		}
	}

	// Reading an automation does not grant access to its private target chat.
	readerAutomation := dbgen.ChatAutomation(t, db, database.ChatAutomation{
		OrganizationID: org, OwnerID: reader.ID,
		TargetChatID: uuid.NullUUID{UUID: chat.ID, Valid: true},
	})
	_, err := asReader.ChatAutomationsForChat(ctx, chat.ID)
	var sdkErr *codersdk.Error
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, http.StatusNotFound, sdkErr.StatusCode())

	// Sharing the chat must not share the owner's automation settings.
	require.NoError(t, memberClient.UpdateChatACL(ctx, chat.ID, codersdk.UpdateChatACL{
		UserRoles: map[string]codersdk.ChatRole{reader.ID.String(): codersdk.ChatRoleRead},
	}))
	got, err := asReader.ChatAutomationsForChat(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, readerAutomation.ID, got[0].ID)

	// Matching both associations must not duplicate an automation.
	_, err = asMember.UpdateChatAutomation(ctx, org, creator.ID, codersdk.UpdateChatAutomationRequest{
		TargetMode: new(codersdk.ChatAutomationTargetModeExistingChat), TargetChatID: &chat.ID,
	})
	require.NoError(t, err)
	got, err = asMember.ChatAutomationsForChat(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.ElementsMatch(t, []uuid.UUID{creator.ID, target.ID}, []uuid.UUID{got[0].ID, got[1].ID})

	empty := dbgen.Chat(t, db, database.Chat{OrganizationID: org, OwnerID: member.ID, LastModelConfigID: model.ID})
	got, err = asMember.ChatAutomationsForChat(ctx, empty.ID)
	require.NoError(t, err)
	require.Equal(t, []codersdk.ChatAutomation{}, got)
}

func TestCreateChatAutomation(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	values := coderdtest.DeploymentValues(t)
	values.Experiments = []string{string(codersdk.ExperimentChatAutomations)}
	auditor := audit.NewMock()
	ownerClient := coderdtest.New(t, &coderdtest.Options{
		DeploymentValues: values, Database: db, Pubsub: ps, Auditor: auditor, ChatWorkerDisabled: true,
	})
	org := coderdtest.CreateFirstUser(t, ownerClient).OrganizationID
	memberClient, member := coderdtest.CreateAnotherUser(t, ownerClient, org)
	cappedClient, capped := coderdtest.CreateAnotherUser(t, ownerClient, org)
	_, other := coderdtest.CreateAnotherUser(t, ownerClient, org)
	adminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, org, rbac.ScopedRoleOrgAdmin(org))
	asMember := codersdk.NewExperimentalClient(memberClient)

	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{OrganizationID: org})
	chat := func(orgID, ownerID uuid.UUID, parent uuid.NullUUID) uuid.UUID {
		return dbgen.Chat(t, db, database.Chat{OrganizationID: orgID, OwnerID: ownerID, LastModelConfigID: model.ID, ParentChatID: parent}).ID
	}
	own := chat(org, member.ID, uuid.NullUUID{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: otherOrg.ID, UserID: member.ID})
	ownElsewhere := chat(otherOrg.ID, member.ID, uuid.NullUUID{})
	subAgent := chat(org, member.ID, uuid.NullUUID{UUID: own, Valid: true})
	theirs := chat(org, other.ID, uuid.NullUUID{})
	cappedChat := chat(org, capped.ID, uuid.NullUUID{})
	project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org, OwnerID: member.ID})
	otherProject := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: otherOrg.ID, OwnerID: member.ID})
	request := func(target uuid.UUID, spec string) codersdk.CreateChatAutomationRequest {
		return codersdk.CreateChatAutomationRequest{
			Name: "heartbeat", TargetMode: codersdk.ChatAutomationTargetModeExistingChat, TargetChatID: &target,
			ScheduleCron: spec, ScheduleTimeZone: "Europe/Berlin", Prompt: "Check the build.",
		}
	}
	newChat := func(projectID uuid.UUID) codersdk.CreateChatAutomationRequest {
		return codersdk.CreateChatAutomationRequest{
			Name: "report", TargetMode: codersdk.ChatAutomationTargetModeNewChat, NewChatModelConfigID: &model.ID, ProjectID: &projectID,
			ScheduleCron: "0 9 * * 1-5", ScheduleTimeZone: "UTC", Prompt: "Write the report.",
		}
	}
	status := func(t *testing.T, err error) *codersdk.Error {
		t.Helper()
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		return sdkErr
	}

	t.Run("Created", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		got, err := asMember.CreateChatAutomation(ctx, org, request(own, "*/5 * * * *"))
		require.NoError(t, err)
		require.True(t, got.Enabled)
		require.Equal(t, member.ID, got.OwnerID)
		require.Len(t, got.NextRunTimes, 5)
		require.WithinDuration(t, got.NextRunTimes[0], *got.ScheduleNextRunAt, 0)
		for i := 1; i < len(got.NextRunTimes); i++ {
			require.Equal(t, 5*time.Minute, got.NextRunTimes[i].Sub(got.NextRunTimes[i-1]))
		}
		created := 0
		for _, l := range auditor.AuditLogs() {
			if l.ResourceID == got.ID && l.Action == database.AuditActionCreate {
				created++
			}
		}
		require.Equal(t, 1, created)

		got, err = asMember.CreateChatAutomation(ctx, org, newChat(project.ID))
		require.NoError(t, err)
		require.Equal(t, &model.ID, got.NewChatModelConfigID)
		require.Equal(t, &project.ID, got.ProjectID)
	})

	t.Run("EditSchedule", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		created, err := asMember.CreateChatAutomation(ctx, org, request(own, "*/5 * * * *"))
		require.NoError(t, err)
		edited, err := asMember.UpdateChatAutomation(ctx, org, created.ID, codersdk.UpdateChatAutomationRequest{
			Name: new("  Weekly report  "), Prompt: new("  Keep spacing.\n"),
			ScheduleCron: new("30 8 * * 1"), ScheduleTimeZone: new("America/New_York"),
			TargetMode: new(codersdk.ChatAutomationTargetModeNewChat), NewChatModelConfigID: &model.ID, ProjectID: &project.ID,
		})
		require.NoError(t, err)
		require.Equal(t, "Weekly report", edited.Name)
		require.Equal(t, "  Keep spacing.\n", edited.Prompt)
		require.Equal(t, new("30 8 * * 1"), edited.ScheduleCron)
		require.Equal(t, new("America/New_York"), edited.ScheduleTimeZone)
		require.True(t, edited.Enabled)
		require.NotEmpty(t, edited.NextRunTimes)
		require.NotNil(t, edited.ScheduleNextRunAt)
		require.WithinDuration(t, edited.NextRunTimes[0], *edited.ScheduleNextRunAt, 0)
		require.Nil(t, edited.TargetChatID)
		require.Equal(t, &model.ID, edited.NewChatModelConfigID)
		require.Equal(t, &project.ID, edited.ProjectID)

		cleared, err := asMember.UpdateChatAutomation(ctx, org, created.ID, codersdk.UpdateChatAutomationRequest{
			TargetMode: new(codersdk.ChatAutomationTargetModeNewChat), NewChatModelConfigID: &model.ID,
		})
		require.NoError(t, err)
		require.Nil(t, cleared.ProjectID)
		require.Equal(t, edited.ScheduleNextRunAt, cleared.ScheduleNextRunAt)
		_, err = asMember.UpdateChatAutomation(ctx, org, created.ID, codersdk.UpdateChatAutomationRequest{
			Enabled: new(false), TargetMode: new(codersdk.ChatAutomationTargetModeExistingChat), TargetChatID: &own,
		})
		require.NoError(t, err)
		got, err := asMember.ChatAutomation(ctx, org, created.ID)
		require.NoError(t, err)
		require.Equal(t, edited.Prompt, got.Prompt)
		require.False(t, got.Enabled)
		require.Nil(t, got.ScheduleNextRunAt)
		require.Nil(t, got.NewChatModelConfigID)
		require.Equal(t, &own, got.TargetChatID)
	})

	t.Run("RejectInvalidEdit", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		created, err := asMember.CreateChatAutomation(ctx, org, request(own, "*/5 * * * *"))
		require.NoError(t, err)
		for _, req := range []codersdk.UpdateChatAutomationRequest{
			{},
			{Name: new("  ")},
			{Prompt: new(" "), Enabled: new(false)},
			{ScheduleCron: new("* * * * *")},
			{ScheduleTimeZone: new("invalid")},
			{ProjectID: &project.ID},
			{TargetMode: new(codersdk.ChatAutomationTargetModeExistingChat), TargetChatID: &ownElsewhere},
			{TargetMode: new(codersdk.ChatAutomationTargetModeNewChat), NewChatModelConfigID: &model.ID, ProjectID: &otherProject.ID},
		} {
			_, err := asMember.UpdateChatAutomation(ctx, org, created.ID, req)
			require.Equal(t, http.StatusBadRequest, status(t, err).StatusCode())
		}
		_, err = asMember.UpdateChatAutomation(ctx, org, created.ID, codersdk.UpdateChatAutomationRequest{
			TargetMode: new(codersdk.ChatAutomationTargetModeExistingChat), TargetChatID: &theirs,
		})
		require.Equal(t, http.StatusForbidden, status(t, err).StatusCode())
		got, err := asMember.ChatAutomation(ctx, org, created.ID)
		require.NoError(t, err)
		require.Equal(t, created.UpdatedAt, got.UpdatedAt)
		require.True(t, got.Enabled)
	})

	t.Run("Rejected", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			client *codersdk.Client
			req    codersdk.CreateChatAutomationRequest
			status int
			field  string
		}{
			{"EveryMinute", memberClient, request(own, "* * * * *"), http.StatusBadRequest, "schedule_cron"},
			{"ChatInOtherOrganization", memberClient, request(ownElsewhere, "0 9 * * *"), http.StatusBadRequest, "target_chat_id"},
			{"SubAgentChat", memberClient, request(subAgent, "0 9 * * *"), http.StatusBadRequest, "target_chat_id"},
			{"ProjectInOtherOrganization", memberClient, newChat(otherProject.ID), http.StatusBadRequest, "project_id"},
			// An org admin can read the member's project, but only an ACL
			// grant shares it with the admin's chats.
			{"AdminUsesMembersProject", adminClient, newChat(project.ID), http.StatusBadRequest, "project_id"},
			{"OtherMembersChat", memberClient, request(theirs, "0 9 * * *"), http.StatusForbidden, ""},
			// An org admin can update the chat, but a run would send into it
			// as the admin.
			{"AdminTargetsMembersChat", adminClient, request(own, "0 9 * * *"), http.StatusForbidden, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				_, err := codersdk.NewExperimentalClient(tc.client).CreateChatAutomation(ctx, org, tc.req)
				sdkErr := status(t, err)
				require.Equal(t, tc.status, sdkErr.StatusCode())
				if tc.field != "" {
					require.Len(t, sdkErr.Validations, 1)
					require.Equal(t, tc.field, sdkErr.Validations[0].Field)
				}
			})
		}
	})

	t.Run("Limit", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		// The limit counts every organization of the owner.
		dbgen.ChatAutomation(t, db, database.ChatAutomation{OrganizationID: otherOrg.ID, OwnerID: capped.ID})
		for range chatautomation.MaxAutomationsPerOwner - 2 {
			dbgen.ChatAutomation(t, db, database.ChatAutomation{OrganizationID: org, OwnerID: capped.ID})
		}
		asCapped := codersdk.NewExperimentalClient(cappedClient)
		_, err := asCapped.CreateChatAutomation(ctx, org, request(cappedChat, "0 9 * * *"))
		require.NoError(t, err)
		_, err = asCapped.CreateChatAutomation(ctx, org, request(cappedChat, "0 9 * * *"))
		require.Equal(t, http.StatusBadRequest, status(t, err).StatusCode())
	})
}
