package chatd

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/codersdk"
)

func TestTurnExperiments(t *testing.T) {
	t.Parallel()

	const on, off = codersdk.Experiment("chat-on"), codersdk.Experiment("chat-off")
	owner := uuid.New()
	reads := 0
	server := &Server{userExperiments: func(_ context.Context, ownerID uuid.UUID) codersdk.Experiments {
		require.Equal(t, owner, ownerID)
		reads++
		return codersdk.Experiments{on}
	}}

	experiments := server.newTurnExperiments(t.Context(), owner)
	require.Zero(t, reads, "a turn that no experiment could change must not read the rules")

	require.True(t, experiments.apply(on, "variant"))
	require.False(t, experiments.apply(off, "variant"))
	require.Equal(t, 1, reads, "one turn must not mix two versions of the rules")
	require.Equal(t, chatloop.ExperimentArms{
		on:  "variant",
		off: chatloop.ExperimentArmBaseline,
	}, experiments.arms)
}
