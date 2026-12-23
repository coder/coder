package aitemplate_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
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
