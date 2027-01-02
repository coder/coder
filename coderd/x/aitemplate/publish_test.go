package aitemplate_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const readme = "# Docker template\n"

func withReadme() map[string]string {
	return map[string]string{"main.tf": mainTF, "README.md": readme}
}

func changes(path, content string) []codersdk.TemplateDraftFileChange {
	return []codersdk.TemplateDraftFileChange{{Path: path, Content: ptr(content)}}
}

// acceptCheckedChange leaves a session whose accepted files add a README and
// have passed a check.
func acceptCheckedChange(t *testing.T, s *scenario.Scenario, u *scenario.User, templateID uuid.UUID) codersdk.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	chat := s.OpenSession(u, templateID)
	_, err := u.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
		Changes: changes("README.md", readme),
	})
	require.NoError(t, err)
	runPassingCheck(t, s, u, chat.ID)
	_, err = u.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
	require.NoError(t, err)
	return chat
}

func runPassingCheck(t *testing.T, s *scenario.Scenario, u *scenario.User, chatID uuid.UUID) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	check, err := u.Client.StartTemplateDraftCheck(ctx, chatID)
	require.NoError(t, err)
	s.Await(s.CheckIs(u, chatID, check.ID, codersdk.TemplateDraftCheckPassed))
}

func visibleVersions(t *testing.T, u *scenario.User, templateID uuid.UUID) []codersdk.TemplateVersion {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	versions, err := u.Client.TemplateVersionsByTemplate(ctx, codersdk.TemplateVersionsByTemplateRequest{
		TemplateID: templateID,
	})
	require.NoError(t, err)
	return versions
}

// importsOf returns the imports that ran for an existing template. The
// import of a template's first version is not among them, because that
// version is created before the template.
func importsOf(s *scenario.Scenario, templateID uuid.UUID) []scenario.ImportJob {
	var jobs []scenario.ImportJob
	for _, job := range s.Provisioner.Jobs() {
		if job.TemplateID == templateID.String() {
			jobs = append(jobs, job)
		}
	}
	return jobs
}

// TestPublish shares one server. Every import passes, so the subtests do not
// script the provisioner and can run at the same time. Each has its own
// template.
func TestPublish(t *testing.T) {
	t.Parallel()

	base := scenario.New(t)
	admin := base.TemplateAdmin()

	t.Run("CheckedFilesBecomeAVersionAndTheOldOneStaysActive", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, draft.FilesChecked)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			Name:    "with-readme",
			Message: "Add a README.",
		})
		require.NoError(t, err)
		require.Equal(t, "with-readme", version.Name)
		require.Equal(t, "Add a README.", version.Message)
		require.Equal(t, codersdk.ProvisionerJobSucceeded, version.Job.Status)

		versions := visibleVersions(t, admin, template.ID)
		require.Len(t, versions, 2)
		current, err := admin.Client.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, template.ActiveVersionID, current.ActiveVersionID, "the old version stays active")

		// The entry is written after the response is sent.
		s.Await(func(context.Context) error {
			for _, entry := range s.Auditor.AuditLogs() {
				if entry.ResourceType == database.ResourceTypeTemplateVersion && entry.ResourceID == version.ID {
					if entry.UserID != admin.ID || entry.Action != database.AuditActionCreate {
						return xerrors.Errorf("audit entry is %s by %s", entry.Action, entry.UserID)
					}
					return nil
				}
			}
			return xerrors.New("no audit entry for the published version")
		})

		jobs := importsOf(s, template.ID)
		require.Equal(t, 1, len(jobs), "only the check ran an import, publishing ran none")
		require.Equal(t, withReadme(), scenario.TarFiles(t, jobs[0].Archive))
		require.Equal(t, version.ID.String(), jobs[0].VersionID, "the published version is the checked one")

		draft, err = admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, &version.ID, draft.PublishedVersionID)

		_, err = admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: changes("README.md", "more"),
		})
		requireStatus(t, err, http.StatusConflict)
		_, err = admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("README.md", "more"),
		})
		requireStatus(t, err, http.StatusConflict)
		_, err = admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
		requireStatus(t, err, http.StatusConflict)
		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		requireStatus(t, err, http.StatusConflict)
	})

	t.Run("MakeActive", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			MakeActive: true,
		})
		require.NoError(t, err)
		require.NotEmpty(t, version.Name, "a name is generated when none is given")

		current, err := admin.Client.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, version.ID, current.ActiveVersionID)
	})

	t.Run("ChangedTemplateIsRefusedUntilTheCallerAcceptsIt", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, draft.TemplateChanged)

		// A colleague pushes a version and makes it active while the draft
		// is open.
		files := templateFiles()
		files["NOTES.md"] = "a colleague's change\n"
		pushed := s.ImportVersion(admin, template.ID, files)
		s.Await(s.VersionJobIs(pushed.ID, codersdk.ProvisionerJobSucceeded))
		require.NoError(t, admin.Client.UpdateActiveTemplateVersion(ctx, template.ID, codersdk.UpdateActiveTemplateVersion{
			ID: pushed.ID,
		}))

		draft, err = admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, draft.TemplateChanged)
		require.True(t, draft.FilesChecked, "the check still counts")

		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		requireStatus(t, err, http.StatusConflict)
		require.ErrorContains(t, err, "The template changed since this draft started.")
		require.Len(t, visibleVersions(t, admin, template.ID), 2, "nothing was published")

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			AcceptTemplateChange: true,
		})
		require.NoError(t, err)
		require.True(t, version.CreatedAt.After(pushed.CreatedAt),
			"the version is listed after the one that was pushed while its check waited")

		current, err := admin.Client.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, pushed.ID, current.ActiveVersionID)
	})

	t.Run("VersionThatWasNotMadeActiveDoesNotCountAsAChange", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		files := templateFiles()
		files["NOTES.md"] = "a colleague's change\n"
		pushed := s.ImportVersion(admin, template.ID, files)
		s.Await(s.VersionJobIs(pushed.ID, codersdk.ProvisionerJobSucceeded))

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, draft.TemplateChanged)
		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
	})

	t.Run("NewVersionModeRunsASecondImport", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			Mode:       codersdk.TemplateDraftPublishNewVersion,
			MakeActive: true,
		})
		requireStatus(t, err, http.StatusBadRequest)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			Mode: codersdk.TemplateDraftPublishNewVersion,
			Name: "with-readme",
		})
		require.NoError(t, err)
		s.Await(s.VersionJobIs(version.ID, codersdk.ProvisionerJobSucceeded))

		jobs := importsOf(s, template.ID)
		require.Equal(t, 2, len(jobs), "the check and the import of the published version")
		require.Equal(t, withReadme(), scenario.TarFiles(t, jobs[1].Archive))
		require.Equal(t, version.ID.String(), jobs[1].VersionID)
		require.Len(t, visibleVersions(t, admin, template.ID), 2, "the check's version stays hidden")
	})

	t.Run("HandEditNeedsANewCheck", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		draft, err := admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("README.md", "# Docker\n"),
		})
		require.NoError(t, err)
		require.False(t, draft.FilesChecked)
		require.True(t, draft.HandEdited)

		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		requireStatus(t, err, http.StatusConflict)
		require.Len(t, visibleVersions(t, admin, template.ID), 1)

		runPassingCheck(t, s, admin, chat.ID)
		draft, err = admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, draft.FilesChecked)

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
		jobs := importsOf(s, template.ID)
		last := jobs[len(jobs)-1]
		require.Equal(t, version.ID.String(), last.VersionID)
		require.Equal(t, "# Docker\n", scenario.TarFiles(t, last.Archive)["README.md"],
			"the published files are the hand-edited files that passed")
	})

	t.Run("FilesChangedBackAreStillChecked", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		draft, err := admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("README.md", "typo"),
		})
		require.NoError(t, err)
		require.False(t, draft.FilesChecked)
		draft, err = admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("README.md", readme),
		})
		require.NoError(t, err)
		require.True(t, draft.FilesChecked)

		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
	})

	t.Run("FilesThatWereNeverCheckedAreRefused", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := s.OpenSession(admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		requireStatus(t, err, http.StatusConflict)

		_, err = admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: changes("README.md", readme),
		})
		require.NoError(t, err)
		runPassingCheck(t, s, admin, chat.ID)
		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		requireStatus(t, err, http.StatusConflict)

		// The check ran on the proposal. Rejecting it leaves files that no
		// check has seen.
		_, err = admin.Client.RejectTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		requireStatus(t, err, http.StatusConflict)
		require.Len(t, visibleVersions(t, admin, template.ID), 1)
	})

	t.Run("RejectingALaterProposalKeepsTheCheckOfTheAcceptedFiles", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: changes("README.md", "# Another title\n"),
		})
		require.NoError(t, err)
		runPassingCheck(t, s, admin, chat.ID)
		draft, err := admin.Client.RejectTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, draft.FilesChecked, "the accepted files passed a check before the rejected proposal was checked")

		version, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
		require.NoError(t, err)
		var published scenario.ImportJob
		for _, job := range importsOf(s, template.ID) {
			if job.VersionID == version.ID.String() {
				published = job
			}
		}
		require.Equal(t, readme, scenario.TarFiles(t, published.Archive)["README.md"],
			"the published version is the check of the accepted files, not of the rejected proposal")

		draft, err = admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.NotNil(t, draft.LastCheck)
		require.Equal(t, version.Job.ID, draft.LastCheck.ID, "a published draft shows the check that was published")
	})

	t.Run("VersionNameInUseIsRefusedAndTheDraftStaysOpen", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)
		first := visibleVersions(t, admin, template.ID)[0]

		_, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			Name: first.Name,
		})
		requireStatus(t, err, http.StatusConflict)

		_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{
			Name: "another-name",
		})
		require.NoError(t, err)
	})

	t.Run("OnlyTheSessionOwnerReachesTheDraft", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		chat := acceptCheckedChange(t, s, admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		for name, other := range map[string]*scenario.User{
			"member":               s.User(),
			"other template admin": s.TemplateAdmin(),
		} {
			calls := map[string]func() error{
				"read draft": func() error {
					_, err := other.Client.TemplateDraft(ctx, chat.ID)
					return err
				},
				"read files": func() error {
					_, err := other.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateCurrent)
					return err
				},
				"propose": func() error {
					_, err := other.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
						Changes: changes("README.md", "x"),
					})
					return err
				},
				"hand edit": func() error {
					_, err := other.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
						Changes: changes("README.md", "x"),
					})
					return err
				},
				"accept": func() error {
					_, err := other.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
					return err
				},
				"reject": func() error {
					_, err := other.Client.RejectTemplateDraftProposal(ctx, chat.ID)
					return err
				},
				"check": func() error {
					_, err := other.Client.StartTemplateDraftCheck(ctx, chat.ID)
					return err
				},
				"publish": func() error {
					_, err := other.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
					return err
				},
			}
			for call, do := range calls {
				var apiErr *codersdk.Error
				require.ErrorAs(t, do(), &apiErr, "%s: %s", name, call)
				require.Equal(t, http.StatusNotFound, apiErr.StatusCode(), "%s: %s", name, call)
			}
		}
		require.Len(t, visibleVersions(t, admin, template.ID), 1)

		member := s.User()
		_, err := member.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
			OrganizationID: s.OrgID,
			TemplateID:     &template.ID,
		})
		requireStatus(t, err, http.StatusForbidden)
		_, err = member.Client.TemplateWritingReadiness(ctx, template.ID)
		requireStatus(t, err, http.StatusForbidden)
	})

	t.Run("ReadyForATemplateAdmin", func(t *testing.T) {
		t.Parallel()
		s := base.For(t)
		template := s.Template(admin, templateFiles())
		ctx := testutil.Context(t, testutil.WaitLong)

		readiness, err := admin.Client.TemplateWritingReadiness(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, codersdk.TemplateWritingReadiness{Ready: true}, readiness)
	})
}

func TestPublish_RefusedWhileTheNewestCheckFailedOrStillRuns(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	chat := s.OpenSession(admin, template.ID)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	_, err := admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
		Changes: changes("README.md", readme),
	})
	require.NoError(t, err)

	s.Provisioner.Next(scenario.ImportFails("Invalid block"))
	failed, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, failed.ID, codersdk.TemplateDraftCheckFailed))
	_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	requireStatus(t, err, http.StatusConflict)

	held := s.Provisioner.HoldNext()
	running, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	held.Taken()
	_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	requireStatus(t, err, http.StatusConflict)
	require.Len(t, visibleVersions(t, admin, template.ID), 1)

	held.Release()
	s.Await(s.CheckIs(admin, chat.ID, running.ID, codersdk.TemplateDraftCheckPassed))
	_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	require.NoError(t, err)
	require.Len(t, visibleVersions(t, admin, template.ID), 2)
}

func TestPublish_NeedsACheckFromTheSameSession(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	// Both sessions of one user hold the same files. Only the first one
	// checks them.
	checked := s.OpenSession(admin, template.ID)
	unchecked := s.OpenSession(admin, template.ID)
	for _, chat := range []codersdk.Chat{checked, unchecked} {
		_, err := admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
			Changes: changes("README.md", readme),
		})
		require.NoError(t, err)
	}
	runPassingCheck(t, s, admin, checked.ID)

	draft, err := admin.Client.TemplateDraft(ctx, unchecked.ID)
	require.NoError(t, err)
	require.False(t, draft.FilesChecked)
	require.Nil(t, draft.LastCheck)
	_, err = admin.Client.PublishTemplateDraft(ctx, unchecked.ID, codersdk.PublishTemplateDraftRequest{})
	requireStatus(t, err, http.StatusConflict)

	draft, err = admin.Client.TemplateDraft(ctx, checked.ID)
	require.NoError(t, err)
	require.True(t, draft.FilesChecked)

	runPassingCheck(t, s, admin, unchecked.ID)
	_, err = admin.Client.PublishTemplateDraft(ctx, unchecked.ID, codersdk.PublishTemplateDraftRequest{})
	require.NoError(t, err)
	_, err = admin.Client.PublishTemplateDraft(ctx, checked.ID, codersdk.PublishTemplateDraftRequest{})
	require.NoError(t, err)
	require.Len(t, visibleVersions(t, admin, template.ID), 3)
}

func TestDraft_DoesNotShowTheFailedCheckOfARejectedProposal(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	chat := s.OpenSession(admin, template.ID)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
		Changes: changes("README.md", readme),
	})
	require.NoError(t, err)
	s.Provisioner.Next(scenario.ImportFails("Invalid block"))
	failed, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, failed.ID, codersdk.TemplateDraftCheckFailed))

	draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
	require.NoError(t, err)
	require.NotNil(t, draft.ProposalCheck)
	require.Equal(t, codersdk.TemplateDraftCheckFailed, draft.ProposalCheck.Status)
	require.Nil(t, draft.LastCheck, "the failed check ran on the proposal, not on the accepted files")

	draft, err = admin.Client.RejectTemplateDraftProposal(ctx, chat.ID)
	require.NoError(t, err)
	require.Nil(t, draft.ProposalCheck)
	require.Nil(t, draft.LastCheck, "the files the check failed on are gone")
	require.False(t, draft.FilesChecked)
}

func TestPrompt_RefusedForAPublishedSession(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	chat := acceptCheckedChange(t, s, admin, template.ID)
	ctx := testutil.Context(t, testutil.WaitLong)
	_, err := admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	require.NoError(t, err)

	requirePromptRefused(t, admin, chat.ID, http.StatusConflict, "This draft was published and can no longer change.")
}

// requirePromptRefused sends a prompt and requires that the server refuses
// it and keeps no part of it.
func requirePromptRefused(t *testing.T, u *scenario.User, chatID uuid.UUID, status int, message string) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)

	before, err := u.Chats.GetChatMessages(ctx, chatID, nil)
	require.NoError(t, err)
	_, err = u.Chats.CreateChatMessage(ctx, chatID, codersdk.CreateChatMessageRequest{
		Content: []codersdk.ChatInputPart{{
			Type: codersdk.ChatInputPartTypeText,
			Text: "One more thing.",
		}},
	})
	requireStatus(t, err, status)
	var apiErr *codersdk.Error
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, message, apiErr.Message)

	after, err := u.Chats.GetChatMessages(ctx, chatID, nil)
	require.NoError(t, err)
	require.Len(t, after.Messages, len(before.Messages), "a refused prompt is not stored")
	require.Len(t, after.QueuedMessages, len(before.QueuedMessages), "a refused prompt is not queued")
}

func TestReadiness_NamesTheFirstMissingPiece(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	ctx := testutil.Context(t, testutil.WaitLong)
	chatsBefore, err := admin.Chats.ListChats(ctx, nil)
	require.NoError(t, err)

	s.RemoveChatModel()
	readiness, err := admin.Client.TemplateWritingReadiness(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.TemplateWritingReadiness{Reason: codersdk.TemplateWritingNoModel}, readiness)
	readiness, err = s.Owner.Client.TemplateWritingReadiness(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.TemplateWritingReadiness{Reason: codersdk.TemplateWritingNoModel, CanFix: true}, readiness,
		"the owner is told they can add a model")

	s.RemoveAIProviders()
	readiness, err = admin.Client.TemplateWritingReadiness(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.TemplateWritingReadiness{Reason: codersdk.TemplateWritingNoProvider}, readiness)
	readiness, err = s.Owner.Client.TemplateWritingReadiness(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.TemplateWritingReadiness{Reason: codersdk.TemplateWritingNoProvider, CanFix: true}, readiness)

	chatsAfter, err := admin.Chats.ListChats(ctx, nil)
	require.NoError(t, err)
	require.Len(t, chatsAfter, len(chatsBefore), "asking whether the feature is ready creates no chat")
}

func TestOffSwitch_StopsNewSessionsAndKeepsDrafts(t *testing.T) {
	t.Parallel()

	s := scenario.New(t, func(opts *coderdtest.Options) {
		opts.DeploymentValues.AI.Chat.TemplateWritingDisabled = true
	})
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	readiness, err := s.Owner.Client.TemplateWritingReadiness(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.TemplateWritingReadiness{Reason: codersdk.TemplateWritingDisabled}, readiness)

	_, err = admin.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: s.OrgID,
		TemplateID:     &template.ID,
	})
	requireStatus(t, err, http.StatusForbidden)

	chat := s.OpenSessionDirectly(admin, template.ID)
	requirePromptRefused(t, admin, chat.ID, http.StatusForbidden, "AI template writing is turned off on this deployment.")
	_, err = admin.Client.EditTemplateDraftFiles(ctx, chat.ID, codersdk.EditTemplateDraftFilesRequest{
		Changes: changes("README.md", readme),
	})
	require.NoError(t, err)
	runPassingCheck(t, s, admin, chat.ID)
	_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	require.NoError(t, err, "a draft can still be finished by hand")
	require.Len(t, visibleVersions(t, admin, template.ID), 2)
}

func TestFingerprint(t *testing.T) {
	t.Parallel()

	files := map[string]string{"main.tf": "a", "README.md": "b"}
	same := map[string]string{"README.md": "b", "main.tf": "a"}
	require.Equal(t, aitemplate.Fingerprint(files), aitemplate.Fingerprint(same))

	for name, other := range map[string]map[string]string{
		"content changed":         {"main.tf": "a", "README.md": "c"},
		"file renamed":            {"main.tf": "a", "readme.md": "b"},
		"file removed":            {"main.tf": "a"},
		"content moved to a path": {"main.tfa": "", "README.md": "b"},
	} {
		require.NotEqual(t, aitemplate.Fingerprint(files), aitemplate.Fingerprint(other), name)
	}
}
