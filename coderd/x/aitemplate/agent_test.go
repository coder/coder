package aitemplate_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

var templateTools = []string{
	chattool.ReadTemplateFilesToolName,
	chattool.EditTemplateFilesToolName,
	chattool.CheckTemplateToolName,
}

func editCall(t *testing.T, path, oldText, newText string) scenario.ModelStep {
	t.Helper()
	args, err := json.Marshal(map[string]any{
		"edits":   []map[string]any{{"path": path, "old_text": oldText, "new_text": newText}},
		"summary": "Change " + path + ".",
	})
	require.NoError(t, err)
	return scenario.CallTool(chattool.EditTemplateFilesToolName, string(args))
}

func checkResults(t *testing.T, s *scenario.Scenario, u *scenario.User, chat codersdk.Chat) []chattool.TemplateCheckResult {
	t.Helper()
	var results []chattool.TemplateCheckResult
	for _, part := range s.ToolResults(u, chat.ID, chattool.CheckTemplateToolName) {
		require.False(t, part.IsError, "check tool returned an error: %s", part.Result)
		var result chattool.TemplateCheckResult
		require.NoError(t, json.Unmarshal(part.Result, &result))
		results = append(results, result)
	}
	return results
}

// TestAgent runs its scenarios one after another on one server. Each one
// scripts the model and the provisioner, so they cannot run in parallel on
// it, and a server for each is slow under the race detector.
//
//nolint:paralleltest,tparallel // The subtests share the scripted fakes.
func TestAgent(t *testing.T) {
	t.Parallel()

	base := scenario.New(t)
	admin := base.TemplateAdmin()

	t.Run("SessionHasOnlyTemplateToolsAndGuidance", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		s.Provisioner.Reset()

		s.Model.Next(scenario.Reply("This template has one file."))
		chat := s.StartSession(admin, template.ID, "What is in this template?")
		s.AwaitTurnEnded(chat.ID)
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		requests := s.Model.Requests()
		require.Len(t, requests, 1)
		require.ElementsMatch(t, templateTools, requests[0].Tools)
		require.Contains(t, string(requests[0].Body), "You are editing one Coder template for the user.")

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, draft.HasProposal, "a reply with no edit leaves no proposal")
		require.Empty(t, s.Provisioner.Jobs(), "a reply with no edit starts no check")
	})

	t.Run("NormalChatKeepsItsTools", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		s.Model.Next(scenario.Reply("Hello."))
		chat := s.StartChat(admin, "Hello")
		s.AwaitTurnEnded(chat.ID)

		requests := s.Model.Requests()
		require.Len(t, requests, 1)
		require.Contains(t, requests[0].Tools, "list_templates")
		for _, tool := range templateTools {
			require.NotContains(t, requests[0].Tools, tool)
		}
		require.NotContains(t, string(requests[0].Body), "You are editing one Coder template for the user.")
	})

	t.Run("FailedCheckIsFixedAndTheProposalWaits", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		s.Provisioner.Reset()

		broken := `resource "docker_container" "dev" { imge = "x" }
	`
		fixed := `resource "docker_container" "dev" { image = "x" }
	`
		s.Provisioner.Next(
			scenario.ImportFails(`Unsupported argument "imge"`),
			scenario.ImportPasses(),
		)
		s.Model.Next(
			scenario.CallTool(chattool.ReadTemplateFilesToolName, `{}`),
			editCall(t, "main.tf", "", mainTF+broken),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			editCall(t, "main.tf", `imge = "x"`, `image = "x"`),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			scenario.Reply("I added a container to main.tf."),
		)
		chat := s.StartSession(admin, template.ID, "Add a docker container")
		s.AwaitTurnEnded(chat.ID)
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		s.Assert(s.ChatLastReplyIs(admin, chat.ID, "I added a container to main.tf."))

		requests := s.Model.Requests()
		require.Len(t, requests, 6)
		require.Contains(t, requests[1].LastMessage(), "terraform {}", "the model receives the file content")
		require.Contains(t, requests[3].LastMessage(), `Unsupported argument \"imge\"`, "the model receives the check error")

		checks := checkResults(t, s, admin, chat)
		require.Len(t, checks, 2)
		require.Equal(t, codersdk.TemplateDraftCheckFailed, checks[0].Status)
		require.Equal(t, 1, checks[0].FailedChecks)
		require.False(t, checks[0].Stopped)
		require.Equal(t, codersdk.TemplateDraftCheckPassed, checks[1].Status)

		jobs := s.Provisioner.Jobs()
		require.Len(t, jobs, 2, "one job for each check")
		require.Equal(t, map[string]string{"main.tf": mainTF + fixed}, scenario.TarFiles(t, jobs[1].Archive))

		diff, err := admin.Client.TemplateDraftDiff(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, []codersdk.TemplateDraftFileDiff{
			{Path: "main.tf", Status: codersdk.TemplateDraftFileModified, Before: mainTF, After: mainTF + fixed},
		}, diff.Files)

		accepted, err := admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateAccepted)
		require.NoError(t, err)
		require.Equal(t, templateFiles(), accepted.Files, "the agent's edit waits for the user")

		current, err := admin.Client.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, template.ActiveVersionID, current.ActiveVersionID, "the template itself is not changed")
	})

	t.Run("TurnStopsAfterThreeFailedChecks", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		s.Provisioner.Reset()

		s.Provisioner.Next(
			scenario.ImportFails("first error"),
			scenario.ImportFails("second error"),
			scenario.ImportFails("third error"),
		)
		// The script ends at the third check. If the chat asked the model for
		// another step, the scripted model would fail the test.
		s.Model.Next(
			editCall(t, "main.tf", "", mainTF+"broken\n"),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
		)
		chat := s.StartSession(admin, template.ID, "Break the template")
		s.AwaitTurnEnded(chat.ID)
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		checks := checkResults(t, s, admin, chat)
		require.Len(t, checks, 3)
		require.Equal(t, []int{1, 2, 3}, []int{checks[0].FailedChecks, checks[1].FailedChecks, checks[2].FailedChecks})
		require.False(t, checks[1].Stopped)
		require.True(t, checks[2].Stopped)
		require.Contains(t, checks[2].Error, "third error")

		require.Len(t, s.Model.Requests(), 4, "the model is not asked again after the third failure")
		require.Len(t, s.Provisioner.Jobs(), 3, "one job for each check")

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, draft.HasProposal, "the draft is put back")
		files, err := admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateCurrent)
		require.NoError(t, err)
		require.Equal(t, templateFiles(), files.Files)

		got, err := admin.Chats.GetChat(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, codersdk.ChatStatusWaiting, got.Status, "the turn ends cleanly, not with an error")
	})

	t.Run("FailedCheckGivesTheModelTerraformsErrorLines", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		s.Provisioner.Reset()

		// Terraform fails this way: the job's error names no file and no
		// argument, and the log says what is wrong.
		s.Provisioner.Next(
			scenario.ImportFailsWithLogs(
				"terraform plan: exit status 1",
				"Error: Unsupported argument",
				`on main.tf line 2: An argument named "color" is not expected here.`,
			),
			scenario.ImportPasses(),
		)
		s.Model.Next(
			editCall(t, "main.tf", "", mainTF+"color = \"blue\"\n"),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			editCall(t, "main.tf", "color = \"blue\"\n", ""),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			scenario.Reply("I removed the argument that Terraform refused."),
		)
		chat := s.StartSession(admin, template.ID, "Make it blue")
		s.AwaitTurnEnded(chat.ID)

		requests := s.Model.Requests()
		require.Len(t, requests, 5)
		require.Contains(t, requests[2].LastMessage(), `An argument named \"color\" is not expected here.`,
			"the model receives what Terraform said is wrong, not only that it failed")

		checks := checkResults(t, s, admin, chat)
		require.Len(t, checks, 2)
		require.Equal(t, []string{
			"Error: Unsupported argument",
			`on main.tf line 2: An argument named "color" is not expected here.`,
		}, checks[0].ErrorLogs)
		require.Empty(t, checks[1].ErrorLogs)
	})

	t.Run("ModelIsToldWhatTheUserDecided", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		s.Provisioner.Reset()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		lastRequest := func() string {
			requests := s.Model.Requests()
			require.NotEmpty(t, requests)
			return string(requests[len(requests)-1].Body)
		}
		lastPrompt := func() string {
			requests := s.Model.Requests()
			require.NotEmpty(t, requests)
			return newestUserMessage(t, requests[len(requests)-1])
		}
		const rejected = "The user rejected your last proposal."
		const accepted = "The user accepted your last proposal."

		s.Model.Next(
			editCall(t, "main.tf", "", mainTF+"# first\n"),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			scenario.Reply("I added a comment."),
		)
		chat := s.StartSession(admin, template.ID, "Add a comment")
		s.AwaitTurnEnded(chat.ID)
		require.NotContains(t, lastRequest(), rejected, "nothing is decided while the proposal waits")
		require.NotContains(t, lastRequest(), accepted)

		_, err := admin.Client.RejectTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		s.Model.Next(scenario.Reply("The draft has no comment."))
		s.Prompt(admin, chat.ID, "What does the draft hold now?")
		s.AwaitTurnEnded(chat.ID)
		require.Contains(t, lastPrompt(), rejected, "the note comes with the new prompt, after the model's own last message")
		require.NotContains(t, lastRequest(), accepted)

		s.Model.Next(
			editCall(t, "main.tf", "", mainTF+"# second\n"),
			scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
			scenario.Reply("I added another comment."),
		)
		s.Prompt(admin, chat.ID, "Add a different comment")
		s.AwaitTurnEnded(chat.ID)
		require.NotContains(t, lastRequest(), rejected, "the new proposal waits, so the old decision is no longer the news")

		_, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		s.Model.Next(
			scenario.CallTool(chattool.ReadTemplateFilesToolName, `{}`),
			scenario.Reply("The draft has the second comment."),
		)
		s.Prompt(admin, chat.ID, "And now?")
		s.AwaitTurnEnded(chat.ID)
		require.Contains(t, lastPrompt(), accepted)
		reads := s.ToolResults(admin, chat.ID, chattool.ReadTemplateFilesToolName)
		require.NotEmpty(t, reads)
		require.Contains(t, string(reads[len(reads)-1].Result), "none waits",
			"reading the files also tells the model that no proposal waits")
		require.NotContains(t, lastRequest(), rejected)

		_, err = admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: []codersdk.TemplateDraftFileChange{{Path: "main.tf", Content: ptr(mainTF + "# by hand\n")}},
		})
		require.NoError(t, err)
		s.Model.Next(scenario.Reply("You changed the comment."))
		s.Prompt(admin, chat.ID, "And after my edit?")
		s.AwaitTurnEnded(chat.ID)
		require.NotContains(t, lastRequest(), rejected,
			"a hand edit after an accept is not a rejection of the proposal")
		require.NotContains(t, lastRequest(), accepted)
	})

	t.Run("ToolOutsideTheListIsRefused", func(t *testing.T) {
		s := base.For(t)
		s.Model.Reset()
		s.Provisioner.Reset()
		template := s.Template(admin, templateFiles())
		s.Provisioner.Reset()

		s.Model.Next(
			scenario.CallTool("list_templates", `{}`),
			scenario.Reply("I cannot list templates here."),
		)
		chat := s.StartSession(admin, template.ID, "List all templates")
		s.AwaitTurnEnded(chat.ID)

		results := s.ToolResults(admin, chat.ID, "list_templates")
		require.Len(t, results, 1)
		require.True(t, results[0].IsError, "a tool outside the list does not run: %s", results[0].Result)
		s.Assert(s.ChatLastReplyIs(admin, chat.ID, "I cannot list templates here."))
	})
}

func TestGuidance_HasNoFileHeader(t *testing.T) {
	t.Parallel()

	guidance := aitemplate.Guidance()
	require.NotContains(t, guidance, "---")
	require.Contains(t, guidance, "# Template writing")
	for _, tool := range templateTools {
		require.Contains(t, guidance, tool)
	}
}
