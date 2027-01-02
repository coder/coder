package aitemplate_test

import (
	"net/http"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const metricPrefix = "coderd_template_writing_"

func TestMetrics_CountOneSessionFromReadinessToPublish(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles())
	s.Provisioner.Reset()
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	counter := func(name string, labels prometheus.Labels) int {
		return s.Counter(metricPrefix+name, labels)
	}

	require.Zero(t, counter("sessions_opened_total", prometheus.Labels{}), "the metrics start empty")

	_, err := admin.Client.TemplateWritingReadiness(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, 1, counter("readiness_answers_total", prometheus.Labels{"reason": "ready"}))

	// The first prompt fails three checks, which stops it.
	broken := mainTF + "resource \"docker_container\" \"dev\" { imge = \"x\" }\n"
	s.Provisioner.Next(
		scenario.ImportFails("Unsupported argument"),
		scenario.ImportFails("Unsupported argument"),
		scenario.ImportFails("Unsupported argument"),
	)
	s.Model.Next(
		editWithSummary(t, "main.tf", broken, "Add a container."),
		scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
		scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
		scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
	)
	chat := s.StartSession(admin, template.ID, "Add a docker container")
	s.AwaitTurnEnded(chat.ID)

	require.Equal(t, 1, counter("sessions_opened_total", prometheus.Labels{}))
	require.Equal(t, 3, counter("checks_started_total", prometheus.Labels{"source": "agent"}))
	require.Equal(t, 3, s.HistogramCount(metricPrefix+"check_duration_seconds", prometheus.Labels{"result": "failed"}))
	require.Equal(t, 1, counter("prompts_stopped_total", prometheus.Labels{}))

	// The second prompt makes an edit that changes nothing, which the draft
	// refuses, then a real one that passes its check.
	s.Model.Next(
		editWithSummary(t, "main.tf", mainTF, "Change nothing."),
		editWithSummary(t, "README.md", readme, "Add a README."),
		scenario.CallTool(chattool.CheckTemplateToolName, `{}`),
		scenario.Reply("I added a README."),
	)
	s.Prompt(admin, chat.ID, "Add a README instead")
	s.AwaitTurnEnded(chat.ID)

	require.Equal(t, 1, counter("tool_refusals_total", prometheus.Labels{
		"tool": chattool.EditTemplateFilesToolName, "reason": "other",
	}))
	require.Equal(t, 4, counter("checks_started_total", prometheus.Labels{"source": "agent"}))
	require.Equal(t, 1, s.HistogramCount(metricPrefix+"check_duration_seconds", prometheus.Labels{"result": "passed"}))

	_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	requireStatus(t, err, http.StatusConflict)
	require.Equal(t, 1, counter("publish_refusals_total", prometheus.Labels{"reason": "proposal_waiting"}))

	_, err = admin.Client.AcceptTemplateDraftProposal(ctx, chat.ID)
	require.NoError(t, err)
	runPassingCheck(t, s, admin, chat.ID)
	require.Equal(t, 1, counter("checks_started_total", prometheus.Labels{"source": "user"}))

	_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	require.NoError(t, err)
	require.Equal(t, 1, counter("publishes_total", prometheus.Labels{
		"mode": "checked_version", "made_active": "false", "written_with_agent": "true",
	}))

	_, err = admin.Client.PublishTemplateDraft(ctx, chat.ID, codersdk.PublishTemplateDraftRequest{})
	requireStatus(t, err, http.StatusConflict)
	require.Equal(t, 1, counter("publish_refusals_total", prometheus.Labels{"reason": "closed"}))
}
