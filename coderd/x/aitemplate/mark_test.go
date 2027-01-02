package aitemplate_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func writtenWith(t *testing.T, u *scenario.User, templateID, versionID uuid.UUID) codersdk.TemplateVersionWriter {
	t.Helper()
	for _, version := range visibleVersions(t, u, templateID) {
		if version.ID == versionID {
			return version.WrittenWith
		}
	}
	require.FailNow(t, "version is not in the template's version list")
	return ""
}

// TestWrittenWith shares one server. Every import passes, so the subtests do
// not script the provisioner and can run at the same time. Each has its own
// template. The server runs with telemetry off, so the mark does not depend
// on it.
func TestWrittenWith(t *testing.T) {
	t.Parallel()

	base := scenario.New(t)
	admin := base.TemplateAdmin()

	t.Run("AcceptedProposalMarksTheVersion", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
		require.Equal(t, codersdk.TemplateVersionWriterCoderAgents, version.WrittenWith)
		require.Equal(t, codersdk.TemplateVersionWriterCoderAgents, writtenWith(t, admin, template.ID, version.ID))
		require.Empty(t, writtenWith(t, admin, template.ID, template.ActiveVersionID), "the version it was opened from stays unmarked")
	})

	t.Run("AcceptedProposalThenHandEditStillMarksTheVersion", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("NOTES.md", "written by hand\n"),
		})
		require.NoError(t, err)
		runPassingCheck(t, s, admin, chat.ID)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
		require.Equal(t, codersdk.TemplateVersionWriterCoderAgents, version.WrittenWith)
	})

	t.Run("NewVersionPublishMarksTheVersion", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			Mode: codersdk.TemplateDraftPublishNewVersion,
		})
		require.NoError(t, err)
		require.Equal(t, codersdk.TemplateVersionWriterCoderAgents, writtenWith(t, admin, template.ID, version.ID))
	})

	t.Run("OnlyHandEditsLeaveTheVersionUnmarked", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := s.OpenSession(admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: changes("README.md", readme),
		})
		require.NoError(t, err)
		_, err = admin.Client.RejectTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		_, err = admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("NOTES.md", "written by hand\n"),
		})
		require.NoError(t, err)
		runPassingCheck(t, s, admin, chat.ID)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
		require.Empty(t, version.WrittenWith)
		require.Empty(t, writtenWith(t, admin, template.ID, version.ID))
	})

	t.Run("ImportedVersionIsUnmarked", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		version := s.ImportVersion(admin, template.ID, withReadme())
		s.Await(s.VersionJobIs(version.ID, codersdk.ProvisionerJobSucceeded))
		require.Empty(t, writtenWith(t, admin, template.ID, version.ID))
	})
}

// The canaries are words that appear only in what the user typed, what the
// model answered, the file it wrote and the error of the failed check.
const (
	canaryPrompt = "zebra-prompt-canary"
	canaryReply  = "walrus-reply-canary"
	canaryFile   = "heron_file_canary"
	canaryError  = "otter-error-canary"
)

func TestTelemetry_ReportsASessionAsCountsOnly(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	s.Model.Next(scenario.Reply("First answer, " + canaryReply + "."))
	chat := s.StartSession(admin, template.ID, "First question, "+canaryPrompt+".")
	s.AwaitTurnEnded(chat.ID)
	s.Model.Next(scenario.Reply("Second answer, " + canaryReply + "."))
	s.Prompt(admin, chat.ID, "Second question, "+canaryPrompt+".")
	s.AwaitTurnEnded(chat.ID)

	_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
		Changes: changes("main.tf", mainTF+"# "+canaryFile+"\n"),
	})
	require.NoError(t, err)
	s.Provisioner.Next(
		scenario.ImportFails("Invalid block near "+canaryError),
		scenario.ImportPasses(),
	)
	failed, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, failed.ID, codersdk.TemplateDraftCheckFailed))
	runPassingCheck(t, s, admin, chat.ID)
	_, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
	require.NoError(t, err)
	published, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	require.NoError(t, err)

	report := s.TelemetryReport()

	require.Len(t, report.Snapshot.TemplateWritingSessions, 1)
	session := report.Snapshot.TemplateWritingSessions[0]
	require.Equal(t, chat.ID, session.ChatID)
	require.Equal(t, template.ID, session.TemplateID)
	require.EqualValues(t, 2, session.Prompts)
	require.EqualValues(t, 1, session.AcceptedProposals)
	require.EqualValues(t, 1, session.ChecksFailed)
	require.EqualValues(t, 1, session.ChecksPassed)
	// The fake provisioner fails an import the way Terraform does, with
	// text and no error code.
	require.Equal(t, []string{"unknown"}, session.CheckErrorKinds)
	require.NotNil(t, session.PublishedVersion)
	require.Equal(t, published.ID, *session.PublishedVersion)

	marks := map[uuid.UUID]string{}
	for _, version := range report.Snapshot.TemplateVersions {
		marks[version.ID] = version.WrittenWith
	}
	require.Equal(t, map[uuid.UUID]string{
		template.ActiveVersionID: "",
		published.ID:             string(codersdk.TemplateVersionWriterCoderAgents),
	}, marks, "the hidden version of the failed check is not reported")

	checkJobs := 0
	for _, job := range report.Snapshot.ProvisionerJobs {
		// A check's ID is the ID of its import job.
		if job.ID == failed.ID {
			checkJobs++
			require.Empty(t, job.Error, "the error text of a check is not reported")
		}
	}
	require.Equal(t, 1, checkJobs, "the failed check's job is still reported")

	raw := string(report.Raw)
	for _, canary := range []string{canaryPrompt, canaryReply, canaryFile, canaryError} {
		require.NotContains(t, raw, canary)
	}
}
