package aitemplate_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const accessLostChatError = "You can no longer edit this template"

// TestSessionEnd runs its scenarios one after another on one server,
// because each one scripts the model.
//
//nolint:paralleltest,tparallel // The subtests share the scripted fakes.
func TestSessionEnd(t *testing.T) {
	t.Parallel()

	base := scenario.New(t)

	t.Run("PromptAfterAccessIsLostDoesNotReachTheProvider", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		user := s.TemplateAdmin()
		template := s.Template(user, templateFiles())
		s.Model.Next(scenario.Reply("This template has one file."))
		chat := s.StartSession(user, template.ID, "What is in this template?")
		s.AwaitTurnEnded(chat.ID)

		s.RemoveRoles(user)
		requirePromptRefused(t, user, chat.ID, http.StatusForbidden, accessLostMessage)

		require.Len(t, s.Model.Requests(), 1, "the second prompt is not sent to the provider")
	})

	t.Run("RunningTurnStopsAtTheNextStepWhenAccessIsLost", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		user := s.TemplateAdmin()
		template := s.Template(user, templateFiles())
		s.Provisioner.Reset()

		held := s.Provisioner.HoldNext()
		s.Model.Next(
			editCall(t, "main.tf", "", mainTF+"# a comment\n"),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
		)
		chat := s.StartSession(user, template.ID, "Add a comment")
		testutil.TryReceive(testutil.Context(t, testutil.WaitSuperLong), t, held.Taken())
		s.RemoveRoles(user)
		held.Release()

		s.Await(s.ChatFailedWith(user, chat.ID, accessLostChatError))
		failed, err := user.Chats.GetChat(testutil.Context(t, testutil.WaitLong), chat.ID)
		require.NoError(t, err)
		require.NotNil(t, failed.LastError)
		require.Equal(t, codersdk.ChatErrorKindTemplateAccessLost, failed.LastError.Kind)
		require.Equal(t, accessLostMessage, failed.LastError.Message)
		require.Empty(t, failed.LastError.Detail, "no internal wording is stored")
		require.False(t, failed.LastError.Retryable)
		// The owner's permissions are read once for each step, so the check
		// that was already running finishes. Its result is stored in the
		// chat and is not sent to the provider.
		require.Len(t, s.Model.Requests(), 2, "the provider is not called after the check")
		require.Len(t, s.ToolResults(user, chat.ID, chattool.CheckTemplateToolName), 1)

		ctx := testutil.Context(t, testutil.WaitLong)
		_, err = user.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		requireAccessLost(t, err)
		require.Len(t, visibleVersions(t, s.Owner, template.ID), 1)
	})

	t.Run("ProviderFailureKeepsTheProposal", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		admin := s.TemplateAdmin()
		template := s.Template(admin, templateFiles())
		s.Provisioner.Reset()
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		s.Model.Next(
			editCall(t, "README.md", "", readme),
			scenario.ProviderFails(http.StatusUnauthorized, "Incorrect API key provided."),
		)
		chat := s.StartSession(admin, template.ID, "Add a README")
		s.Await(s.ChatFailedWith(admin, chat.ID, ""))

		failed, err := admin.Chats.GetChat(ctx, chat.ID)
		require.NoError(t, err)
		require.NotNil(t, failed.LastError)
		require.Equal(t, codersdk.ChatErrorKindAuth, failed.LastError.Kind)
		require.False(t, failed.LastError.Retryable)
		require.NotContains(t, failed.LastError.Message+failed.LastError.Detail, "Incorrect API key provided.",
			"the provider's own text is not shown")

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, draft.HasProposal, "the edit made before the failure still waits")
		require.False(t, draft.FilesChecked)
		require.Empty(t, s.Provisioner.Jobs(), "no check ran")

		// The user can carry on by hand: check the proposal, accept it and
		// publish.
		runPassingCheck(t, s, admin, chat.ID)
		_, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
		require.Equal(t, codersdk.TemplateVersionWriterCoderAgents, version.WrittenWith)
	})
}
