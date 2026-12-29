package aitemplate_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const handEditNote = "The user has changed the template files by hand"

func editWithSummary(t *testing.T, path, content, summary string) scenario.ModelStep {
	t.Helper()
	args := map[string]any{
		"edits": []map[string]any{{"path": path, "new_text": content}},
	}
	if summary != "" {
		args["summary"] = summary
	}
	encoded, err := json.Marshal(args)
	require.NoError(t, err)
	return scenario.CallTool(chattool.EditTemplateFilesToolName, string(encoded))
}

// newestUserMessage returns the text of the newest user message in a
// request. A note about the draft belongs there, after the model's own last
// message, so the model can tell that it is news.
func newestUserMessage(t *testing.T, request scenario.ModelRequest) string {
	t.Helper()
	for i := len(request.Messages) - 1; i >= 0; i-- {
		if request.Messages[i].Role == "user" {
			return request.Messages[i].Content
		}
	}
	require.Fail(t, "the request has no user message")
	return ""
}

func requireNoRequestContains(t *testing.T, s *scenario.Scenario, text string) {
	t.Helper()
	for i, request := range s.Model.Requests() {
		require.NotContains(t, string(request.Body), text, "request %d to the provider", i+1)
	}
}

// TestSession runs its scenarios one after another on one server, because
// each one scripts the model.
//
//nolint:paralleltest,tparallel // The subtests share the scripted fakes.
func TestSession(t *testing.T) {
	t.Parallel()

	base := scenario.New(t)
	admin := base.TemplateAdmin()

	t.Run("VersionMessageComesFromTheAcceptedSummaries", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())

		s.Model.Next(
			editWithSummary(t, "README.md", readme, ""),
			editWithSummary(t, "README.md", readme, "Add a README."),
			scenario.Reply("I added a README."),
		)
		chat := s.StartSession(admin, template.ID, "Add a README")
		s.AwaitTurnEnded(chat.ID)
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		edits := s.ToolResults(admin, chat.ID, chattool.EditTemplateFilesToolName)
		require.Len(t, edits, 2)
		require.True(t, edits[0].IsError, "an edit with no summary is refused")
		require.Contains(t, string(edits[0].Result), "summary")
		require.False(t, edits[1].IsError)

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.Empty(t, draft.SuggestedVersionMessage, "a summary counts only once the user accepts")
		_, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)

		_, err = admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: changes("main.tf", mainTF+"# pinned\n"),
			Summary: "Pin the provider.",
		})
		require.NoError(t, err)
		_, err = admin.Client.RejectTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)

		_, err = admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: changes("main.tf", mainTF+"# disk\n"),
			Summary: "Add a disk size parameter.",
		})
		require.NoError(t, err)
		draft, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, "- Add a README.\n- Add a disk size parameter.", draft.SuggestedVersionMessage)
		require.Len(t, s.Model.Requests(), 3, "the message is built without asking the model")
	})

	t.Run("VersionMessageNamesEveryEditOfOneProposal", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		s.Model.Next(
			editWithSummary(t, "README.md", readme, "Add a README."),
			scenario.Reply("I added a README."),
		)
		chat := s.StartSession(admin, template.ID, "Add a README")
		s.AwaitTurnEnded(chat.ID)

		s.Model.Next(
			editWithSummary(t, "main.tf", mainTF+"# pinned\n", "Pin the provider."),
			editWithSummary(t, "main.tf", mainTF+"# pinned again\n", "Pin the provider."),
			scenario.Reply("I pinned the provider."),
		)
		s.Prompt(admin, chat.ID, "Also pin the provider")
		s.AwaitTurnEnded(chat.ID)

		draft, err := admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, "- Add a README.\n- Pin the provider.", draft.SuggestedVersionMessage,
			"the second edit landed on the waiting proposal, and its summary is kept beside the first")
	})

	t.Run("ModelIsToldOnceThatTheUserEditedByHand", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())

		s.Model.Next(scenario.Reply("One file."))
		chat := s.StartSession(admin, template.ID, "What is in this template?")
		s.AwaitTurnEnded(chat.ID)
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		_, err := admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("README.md", readme),
		})
		require.NoError(t, err)

		s.Model.Next(
			scenario.CallTool(chattool.ReadTemplateFilesToolName, `{}`),
			scenario.Reply("I see your README."),
		)
		s.Prompt(admin, chat.ID, "now add a second region")
		s.AwaitTurnEnded(chat.ID)

		requests := s.Model.Requests()
		require.Len(t, requests, 3)
		require.NotContains(t, string(requests[0].Body), handEditNote)
		require.Contains(t, newestUserMessage(t, requests[1]), handEditNote,
			"the first request after the hand edit carries the note with the new prompt")
		require.Contains(t, requests[2].LastMessage(), "# Docker template", "the model reads the hand-edited file")
		require.NotContains(t, string(requests[2].Body), handEditNote, "the note is gone once the model has read the files")

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, draft.HandEdited)
	})

	t.Run("ToolsReachOnlyTheSessionTemplate", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		other := s.Template(admin, map[string]string{"main.tf": "# network-block-of-the-other-template\n"})

		readOther, err := json.Marshal(map[string]any{
			"template_id": other.ID,
			"template":    other.Name,
			"chat_id":     "00000000-0000-0000-0000-000000000000",
		})
		require.NoError(t, err)
		s.Model.Next(
			scenario.CallTool(chattool.ReadTemplateFilesToolName, string(readOther)),
			scenario.Reply("I can only read this template."),
		)
		chat := s.StartSession(admin, template.ID, "copy the network block from the other template")
		s.AwaitTurnEnded(chat.ID)

		reads := s.ToolResults(admin, chat.ID, chattool.ReadTemplateFilesToolName)
		require.Len(t, reads, 1)
		var result struct {
			Files map[string]string `json:"files"`
		}
		require.NoError(t, json.Unmarshal(reads[0].Result, &result))
		require.Equal(t, templateFiles(), result.Files, "the tool has no input that names a template")
		requireNoRequestContains(t, s, "network-block-of-the-other-template")
	})

	t.Run("StoredVariableValuesNeverReachTheProvider", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		files := map[string]string{"main.tf": mainTF + "variable \"registry_password\" {}\n"}
		template := s.Template(admin, files)
		s.StoreVariableValue(template.ActiveVersionID, "registry_password", "s3cret-registry-value")

		s.Model.Next(
			scenario.CallTool(chattool.ReadTemplateFilesToolName, `{}`),
			editWithSummary(t, "README.md", readme, "Add a README."),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			scenario.Reply("Done."),
		)
		chat := s.StartSession(admin, template.ID, "add a second registry")
		s.AwaitTurnEnded(chat.ID)

		requests := s.Model.Requests()
		require.Len(t, requests, 4)
		require.True(t, strings.Contains(requests[1].LastMessage(), "registry_password"),
			"the model sees the variable's declaration in the files")
		requireNoRequestContains(t, s, "s3cret-registry-value")
	})
}

func TestOffSwitch_RefusesAPromptBeforeTheProviderIsCalled(t *testing.T) {
	t.Parallel()

	s := scenario.New(t, func(opts *coderdtest.Options) {
		opts.DeploymentValues.AI.Chat.TemplateWritingDisabled = true
	})
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	chat := s.OpenSessionDirectly(admin, template.ID)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	_, err := admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
		Changes: changes("README.md", readme),
	})
	require.NoError(t, err)

	requirePromptRefused(t, admin, chat.ID, http.StatusForbidden, "AI template writing is turned off on this deployment.")

	require.Empty(t, s.Model.Requests(), "the provider is not called")
	draftFiles, err := admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateAccepted)
	require.NoError(t, err)
	require.Equal(t, withReadme(), draftFiles.Files, "the draft is kept")
}

func TestVersionMessage(t *testing.T) {
	t.Parallel()

	require.Empty(t, aitemplate.VersionMessage(nil))
	require.Equal(t, "Add a README.", aitemplate.VersionMessage([]string{"Add a README."}))
	require.Equal(t, "- One.\n- Two.", aitemplate.VersionMessage([]string{"One.", "Two."}))
}
