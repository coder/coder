package aitemplate_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const accessLostMessage = "You can no longer edit this template."

func requireAccessLost(t *testing.T, err error) {
	t.Helper()
	var apiErr *codersdk.Error
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, http.StatusForbidden, apiErr.StatusCode(), apiErr.Error())
	require.Equal(t, accessLostMessage, apiErr.Message)
}

// TestAccess runs its scenarios one after another on one server, because
// one of them scripts the model.
//
//nolint:paralleltest,tparallel // The subtests share the scripted fakes.
func TestAccess(t *testing.T) {
	t.Parallel()

	base := scenario.New(t)

	t.Run("DraftIsClosedToAUserWhoLostTheTemplateRole", func(t *testing.T) {
		s := base.For(t)
		user := s.TemplateAdmin()
		template := s.Template(user, templateFiles())
		chat := acceptCheckedChange(t, s, user, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		s.RemoveRoles(user)

		_, err := user.Client.TemplateDraft(ctx, chat.ID)
		requireAccessLost(t, err)
		_, err = user.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateAccepted)
		requireAccessLost(t, err)
		_, err = user.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: changes("NOTES.md", "notes\n"),
		})
		requireAccessLost(t, err)
		_, err = user.Client.StartTemplateDraftCheck(ctx, chat.ID)
		requireAccessLost(t, err)
		_, err = user.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		requireAccessLost(t, err)

		require.Len(t, visibleVersions(t, s.Owner, template.ID), 1, "the checked files were not published")
		requirePromptRefused(t, user, chat.ID, http.StatusForbidden, accessLostMessage)

		// The chat is still the user's own, so its history stays readable.
		_, err = user.Chats.GetChat(ctx, chat.ID)
		require.NoError(t, err)
	})

	t.Run("TemplateWritingChatCannotBeShared", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		admin := s.TemplateAdmin()
		other := s.User()
		template := s.Template(admin, templateFiles())
		ctx := testutil.Context(t, testutil.WaitLong)
		share := codersdk.UpdateChatACL{
			UserRoles: map[string]codersdk.ChatRole{other.ID.String(): codersdk.ChatRoleRead},
		}

		session := s.OpenSession(admin, template.ID)
		err := admin.Client.UpdateChatACL(ctx, session.ID, share)
		requireStatus(t, err, http.StatusBadRequest)
		require.ErrorContains(t, err, "A template writing chat cannot be shared.")
		_, err = other.Chats.GetChat(ctx, session.ID)
		requireStatus(t, err, http.StatusNotFound)

		s.Model.Next(scenario.Reply("Hello."))
		normal := s.StartChat(admin, "Hello")
		s.AwaitTurnEnded(normal.ID)
		require.NoError(t, admin.Client.UpdateChatACL(ctx, normal.ID, share))
		_, err = other.Chats.GetChat(ctx, normal.ID)
		require.NoError(t, err)
	})
}
