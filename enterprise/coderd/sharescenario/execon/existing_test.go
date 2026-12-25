// Package execon_test holds the scenarios that run with owner workspace
// access left on, which is the default.
package execon_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
)

func TestAdminSharesWithSelfAsToday(t *testing.T) {
	t.Parallel()

	for name, opts := range map[string][]sharescenario.Option{
		"ExperimentOff": nil,
		// The experiment alone changes nothing while owner access is on.
		"ExperimentOn": {sharescenario.AccessRequests()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := sharescenario.New(t, opts...)
			ana, uma := s.Admin("ana"), s.Member("uma")
			ws := s.Workspace(uma, "uma-dev")

			require.NoError(t, s.Share(ana, ws, ana, codersdk.WorkspaceRoleAdmin))
			s.Assert(
				s.HasEntry(ws, ana, codersdk.WorkspaceRoleAdmin),
				s.Allowed(s.CanSSH(ana, ws)),
			)
		})
	}
}

func TestTimedShareNeedsTheExperiment(t *testing.T) {
	t.Parallel()

	s := sharescenario.New(t)
	uma, ben := s.Member("uma"), s.Member("ben")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(
		s.Refused(s.ShareFor(uma, ws, ben, codersdk.WorkspaceRoleUse, time.Minute), http.StatusBadRequest),
		s.NoEntry(ws, ben),
	)
}
