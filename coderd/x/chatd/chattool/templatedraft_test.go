package chattool_test

import (
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/testutil"
)

func TestCheckTemplate_RefusedPastTheLimit(t *testing.T) {
	t.Parallel()

	// The tool refuses before it reaches the draft, so the test needs no
	// database. A nil Drafts would panic if a check were started.
	tools := chattool.TemplateDraftTools(chattool.TemplateDraftToolsOptions{
		Drafts:       nil,
		ChatID:       uuid.New(),
		Owner:        rbac.Subject{ID: uuid.NewString()},
		FailedChecks: chattool.MaxFailedTemplateChecks,
	})
	var check fantasy.AgentTool
	for _, tool := range tools {
		if tool.Info().Name == chattool.CheckTemplateToolName {
			check = tool
		}
	}
	require.NotNil(t, check)

	ctx := testutil.Context(t, testutil.WaitShort)
	resp, err := check.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: chattool.CheckTemplateToolName, Input: `{}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "The check limit for this prompt is reached.")
}
