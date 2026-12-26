package aitemplate_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const mainTF = `terraform {}
`

func templateFiles() map[string]string {
	return map[string]string{"main.tf": mainTF}
}

func ptr(s string) *string { return &s }

func requireStatus(t *testing.T, err error, status int) {
	t.Helper()
	var apiErr *codersdk.Error
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, status, apiErr.StatusCode(), apiErr.Error())
}

// TestDrafts shares one server. Each subtest opens its own session, and none
// of them scripts the provisioner.
func TestDrafts(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())

	t.Run("OpensFromActiveVersion", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		chat := s.For(t).OpenSession(admin, template.ID)

		draft, err := admin.Client.TemplateDraft(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, template.ID, draft.TemplateID)
		require.Equal(t, template.ActiveVersionID, draft.BaseVersionID)
		require.False(t, draft.HasProposal)

		files, err := admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateCurrent)
		require.NoError(t, err)
		require.Equal(t, templateFiles(), files.Files)
	})

	t.Run("ProposalIsAcceptedOnlyWhenTheUserAccepts", func(t *testing.T) {
		t.Parallel()
		chat := s.For(t).OpenSession(admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		changedTF := mainTF + `variable "region" {}
	`
		draft, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: []codersdk.TemplateDraftFileChange{
				{Path: "main.tf", Content: ptr(changedTF)},
				{Path: "README.md", Content: ptr("# Example\n")},
			},
		})
		require.NoError(t, err)
		require.True(t, draft.HasProposal)

		diff, err := admin.Client.TemplateDraftDiff(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, []codersdk.TemplateDraftFileDiff{
			{Path: "README.md", Status: codersdk.TemplateDraftFileAdded, After: "# Example\n"},
			{Path: "main.tf", Status: codersdk.TemplateDraftFileModified, Before: mainTF, After: changedTF},
		}, diff.Files)

		accepted, err := admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateAccepted)
		require.NoError(t, err)
		require.Equal(t, templateFiles(), accepted.Files, "a waiting proposal does not change the accepted files")

		_, err = admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: []codersdk.TemplateDraftFileChange{{Path: "other.tf", Content: ptr("")}},
		})
		requireStatus(t, err, http.StatusConflict)

		draft, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, draft.HasProposal)

		accepted, err = admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateAccepted)
		require.NoError(t, err)
		require.Equal(t, map[string]string{"main.tf": changedTF, "README.md": "# Example\n"}, accepted.Files)

		_, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
		requireStatus(t, err, http.StatusConflict)
	})

	t.Run("RejectPutsTheDraftBack", func(t *testing.T) {
		t.Parallel()
		chat := s.For(t).OpenSession(admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: []codersdk.TemplateDraftFileChange{{Path: "main.tf", Content: nil}},
		})
		require.NoError(t, err)

		diff, err := admin.Client.TemplateDraftDiff(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, []codersdk.TemplateDraftFileDiff{
			{Path: "main.tf", Status: codersdk.TemplateDraftFileDeleted, Before: mainTF},
		}, diff.Files)

		draft, err := admin.Client.RejectTemplateDraftProposal(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, draft.HasProposal)

		current, err := admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateCurrent)
		require.NoError(t, err)
		require.Equal(t, templateFiles(), current.Files)

		_, err = admin.Client.TemplateDraftDiff(ctx, chat.ID)
		requireStatus(t, err, http.StatusConflict)
	})

	t.Run("ProposalThatChangesNothingIsRefused", func(t *testing.T) {
		t.Parallel()
		chat := s.For(t).OpenSession(admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: []codersdk.TemplateDraftFileChange{{Path: "main.tf", Content: ptr(mainTF)}},
		})
		requireStatus(t, err, http.StatusBadRequest)

		_, err = admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
			Changes: []codersdk.TemplateDraftFileChange{{Path: "../outside.tf", Content: ptr("")}},
		})
		requireStatus(t, err, http.StatusBadRequest)
	})

	t.Run("UnknownCheckIsNotFound", func(t *testing.T) {
		t.Parallel()
		chat := s.For(t).OpenSession(admin, template.ID)
		ctx := testutil.Context(t, testutil.WaitLong)

		// The job of the template's first version is a real import job, but it
		// is not a check.
		version, err := admin.Client.TemplateVersion(ctx, template.ActiveVersionID)
		require.NoError(t, err)
		_, err = admin.Client.TemplateDraftCheck(ctx, chat.ID, version.Job.ID)
		requireStatus(t, err, http.StatusNotFound)
	})

	t.Run("RefusedWithoutTemplateUpdatePermission", func(t *testing.T) {
		t.Parallel()
		member := s.For(t).User()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := member.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
			OrganizationID: s.OrgID,
			TemplateID:     &template.ID,
		})
		requireStatus(t, err, http.StatusForbidden)
	})

	t.Run("NormalChatHasNoDraft", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		chat, err := admin.Chats.CreateChat(ctx, codersdk.CreateChatRequest{OrganizationID: s.OrgID})
		require.NoError(t, err)
		_, err = admin.Client.TemplateDraft(ctx, chat.ID)
		requireStatus(t, err, http.StatusNotFound)
	})
}

func TestCheck_RunsOnTheProposalAndLeavesNoVisibleVersion(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	chat := s.OpenSession(admin, template.ID)
	// Two import jobs run inside this one context.
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	versionAuditsBefore := countVersionAudits(s)

	brokenTF := mainTF + `resource "docker_container" "dev" { imge = "x" }
`
	_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
		Changes: []codersdk.TemplateDraftFileChange{{Path: "main.tf", Content: ptr(brokenTF)}},
	})
	require.NoError(t, err)

	s.Provisioner.Next(
		scenario.ImportFails(`Unsupported argument "imge"`),
		scenario.ImportPasses(),
	)

	failed, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, failed.ID, codersdk.TemplateDraftCheckFailed))
	failed, err = admin.Client.TemplateDraftCheck(ctx, chat.ID, failed.ID)
	require.NoError(t, err)
	require.Contains(t, failed.Error, `Unsupported argument "imge"`)

	passed, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, passed.ID, codersdk.TemplateDraftCheckPassed))

	jobs := s.Provisioner.Jobs()
	require.Len(t, jobs, 3, "the template's first version and the two checks")
	require.Equal(t, template.ID.String(), jobs[1].TemplateID)
	require.Equal(t, map[string]string{"main.tf": brokenTF}, scenario.TarFiles(t, jobs[1].Archive),
		"the check runs on the proposal, not on the accepted files")

	versions, err := admin.Client.TemplateVersionsByTemplate(ctx, codersdk.TemplateVersionsByTemplateRequest{
		TemplateID: template.ID,
	})
	require.NoError(t, err)
	require.Len(t, versions, 1, "check versions are not listed")
	require.Equal(t, template.ActiveVersionID, versions[0].ID)

	for _, check := range []codersdk.TemplateDraftCheck{failed, passed} {
		body, err := json.Marshal(check)
		require.NoError(t, err)
		for _, job := range jobs[1:] {
			require.NotContains(t, string(body), job.VersionID, "a check result does not name the hidden version")
		}
	}

	require.Equal(t, versionAuditsBefore, countVersionAudits(s), "a check writes no audit entry for a version")

	current, err := admin.Client.Template(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, template.ActiveVersionID, current.ActiveVersionID)
}

// TestCheck_HiddenVersionIsClosed shows what a hidden check version can and
// cannot be used for. It is a real template version with a passed import,
// so without these rules it could be fetched by any reader of the template,
// made the active version, or built into a workspace.
func TestCheck_HiddenVersionIsClosed(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	otherAdmin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	chat := s.OpenSession(admin, template.ID)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	_, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
		Changes: []codersdk.TemplateDraftFileChange{{Path: "README.md", Content: ptr("# Example\n")}},
	})
	require.NoError(t, err)
	check, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, check.ID, codersdk.TemplateDraftCheckPassed))

	jobs := s.Provisioner.Jobs()
	require.Len(t, jobs, 2, "the template's first version and the check")
	hiddenID, err := uuid.Parse(jobs[1].VersionID)
	require.NoError(t, err)
	hiddenName := aitemplate.CheckVersionNamePrefix + hiddenID.String()

	t.Run("OnlyTheSessionOwnerFetchesIt", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		version, err := admin.Client.TemplateVersion(ctx, hiddenID)
		require.NoError(t, err)
		require.Equal(t, hiddenName, version.Name)
		_, err = admin.Client.TemplateVersionByName(ctx, template.ID, hiddenName)
		require.NoError(t, err)

		// Another template admin can read every normal version of the
		// template, and still cannot fetch the hidden one.
		_, err = otherAdmin.Client.TemplateVersion(ctx, template.ActiveVersionID)
		require.NoError(t, err)
		_, err = otherAdmin.Client.TemplateVersion(ctx, hiddenID)
		requireStatus(t, err, http.StatusNotFound)
		_, err = otherAdmin.Client.TemplateVersionRichParameters(ctx, hiddenID)
		requireStatus(t, err, http.StatusNotFound)
		_, err = otherAdmin.Client.TemplateVersionByName(ctx, template.ID, hiddenName)
		requireStatus(t, err, http.StatusNotFound)
		_, err = otherAdmin.Client.TemplateVersionByOrganizationAndName(ctx, s.OrgID, template.Name, hiddenName)
		requireStatus(t, err, http.StatusNotFound)
	})

	t.Run("NobodyMakesItActive", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		err := admin.Client.UpdateActiveTemplateVersion(ctx, template.ID, codersdk.UpdateActiveTemplateVersion{ID: hiddenID})
		requireStatus(t, err, http.StatusBadRequest)

		current, err := admin.Client.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, template.ActiveVersionID, current.ActiveVersionID)
	})

	t.Run("NobodyBuildsAWorkspaceFromIt", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := admin.Client.CreateUserWorkspace(ctx, codersdk.Me, codersdk.CreateWorkspaceRequest{
			TemplateVersionID: hiddenID,
			Name:              "from-hidden",
		})
		requireStatus(t, err, http.StatusBadRequest)
		_, err = admin.Client.CreateUserWorkspace(ctx, codersdk.Me, codersdk.CreateWorkspaceRequest{
			TemplateID:        template.ID,
			TemplateVersionID: hiddenID,
			Name:              "from-hidden-2",
		})
		requireStatus(t, err, http.StatusBadRequest)
	})

	t.Run("ItIsNotThePreviousVersionOfTheNextOne", func(t *testing.T) {
		t.Parallel()
		s := s.For(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		// The next real version is imported after the check, so the hidden
		// version is the newest older row of the template.
		next := s.ImportVersion(admin, template.ID, map[string]string{"main.tf": mainTF + "# next\n"})
		s.Await(s.VersionJobIs(next.ID, codersdk.ProvisionerJobSucceeded))

		previous, err := admin.Client.PreviousTemplateVersion(ctx, s.OrgID, template.Name, next.Name)
		require.NoError(t, err)
		require.Equal(t, template.ActiveVersionID, previous.ID, "the previous version is the last real version, not the check")
	})
}

func TestCheck_FailedProposalCannotBeAccepted(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	chat := s.OpenSession(admin, template.ID)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	brokenTF := mainTF + `resource "docker_container" "dev" { colour = "blue" }
`
	draft, err := admin.Client.ProposeTemplateDraft(ctx, chat.ID, codersdk.ProposeTemplateDraftRequest{
		Changes: []codersdk.TemplateDraftFileChange{{Path: "main.tf", Content: ptr(brokenTF)}},
	})
	require.NoError(t, err)
	require.Nil(t, draft.ProposalCheck, "a proposal that was not checked has no check")

	s.Provisioner.Next(scenario.ImportFailsWithLogs(
		"terraform plan: exit status 1",
		"Error: Unsupported argument",
		`on main.tf line 2: An argument named "colour" is not expected here.`,
	))
	check, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, check.ID, codersdk.TemplateDraftCheckFailed))

	check, err = admin.Client.TemplateDraftCheck(ctx, chat.ID, check.ID)
	require.NoError(t, err)
	require.Contains(t, check.Error, "terraform plan: exit status 1")
	require.Equal(t, []string{
		"Error: Unsupported argument",
		`on main.tf line 2: An argument named "colour" is not expected here.`,
	}, check.ErrorLogs, "the check reports what Terraform said is wrong")

	draft, err = admin.Client.TemplateDraft(ctx, chat.ID)
	require.NoError(t, err)
	require.NotNil(t, draft.ProposalCheck)
	require.Equal(t, check.ID, draft.ProposalCheck.ID)
	require.Equal(t, codersdk.TemplateDraftCheckFailed, draft.ProposalCheck.Status)

	_, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
	requireStatus(t, err, http.StatusConflict)
	accepted, err := admin.Client.TemplateDraftFiles(ctx, chat.ID, codersdk.TemplateDraftFileStateAccepted)
	require.NoError(t, err)
	require.Equal(t, templateFiles(), accepted.Files, "the broken files did not become the accepted files")

	// A new check of the same files that passes makes the proposal
	// acceptable again. The newest check decides.
	passed, err := admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	require.NoError(t, err)
	s.Await(s.CheckIs(admin, chat.ID, passed.ID, codersdk.TemplateDraftCheckPassed))
	draft, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
	require.NoError(t, err)
	require.False(t, draft.HasProposal)
	require.Nil(t, draft.ProposalCheck)
}

func TestSession_RefusedWhenExperimentIsOff(t *testing.T) {
	t.Parallel()

	s := scenario.New(t, func(opts *coderdtest.Options) {
		opts.DeploymentValues.Experiments = nil
	})
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	ctx := testutil.Context(t, testutil.WaitLong)

	_, err := admin.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: s.OrgID,
		TemplateID:     &template.ID,
	})
	requireStatus(t, err, http.StatusBadRequest)

	chat, err := admin.Chats.CreateChat(ctx, codersdk.CreateChatRequest{OrganizationID: s.OrgID})
	require.NoError(t, err)
	_, err = admin.Client.TemplateDraft(ctx, chat.ID)
	requireStatus(t, err, http.StatusForbidden)
	_, err = admin.Client.StartTemplateDraftCheck(ctx, chat.ID)
	requireStatus(t, err, http.StatusForbidden)

	// A session that was opened while the experiment was on still has its
	// draft after a restart without it. The draft row is written directly,
	// because this server cannot open a session.
	version, err := admin.Client.TemplateVersion(ctx, template.ActiveVersionID)
	require.NoError(t, err)
	_, err = s.API.Database.InsertTemplateDraft(dbauthz.As(ctx, coderdtest.AuthzUserSubject(admin.User)), database.InsertTemplateDraftParams{
		ChatID:         chat.ID,
		TemplateID:     template.ID,
		BaseVersionID:  version.ID,
		AcceptedFileID: version.Job.FileID,
		CreatedAt:      dbtime.Now(),
	})
	require.NoError(t, err)

	_, err = admin.Chats.CreateChatMessage(ctx, chat.ID, codersdk.CreateChatMessageRequest{
		Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "What parameters does this template have?"}},
	})
	requireStatus(t, err, http.StatusForbidden)
	require.Empty(t, s.Model.Requests(), "the model is not called for a refused prompt")
}

func countVersionAudits(s *scenario.Scenario) int {
	count := 0
	for _, entry := range s.Auditor.AuditLogs() {
		if entry.ResourceType == database.ResourceTypeTemplateVersion {
			count++
		}
	}
	return count
}
