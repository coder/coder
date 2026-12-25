package execoff_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
)

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestWhoCanAddAnEntry(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, bo, uma := s.Admin("ana"), s.Admin("bo"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	t.Run("AdminNamesThemselves", func(t *testing.T) {
		s.Assert(
			s.Refused(s.Share(ana, ws, ana, codersdk.WorkspaceRoleUse), http.StatusBadRequest,
				"You cannot change your own workspace sharing role."),
			s.NoEntry(ws, ana),
			s.Refused(s.CanSSH(ana, ws), 0),
		)
	})

	t.Run("AdminNamesAnotherAdmin", func(t *testing.T) {
		s.Assert(
			s.Refused(s.Share(bo, ws, ana, codersdk.WorkspaceRoleUse), http.StatusForbidden,
				"Only the owner of this workspace can add to its share list."),
			s.NoEntry(ws, ana),
		)
	})

	t.Run("OwnerAddsTheAdmin", func(t *testing.T) {
		require.NoError(t, s.Share(uma, ws, ana, codersdk.WorkspaceRoleUse))
		s.Assert(
			s.HasEntry(ws, ana, codersdk.WorkspaceRoleUse),
			s.Allowed(s.CanSSH(ana, ws)),
			s.Allowed(s.Connect(ana, ws)),
		)
	})

	t.Run("AdminRemovesThemselves", func(t *testing.T) {
		require.NoError(t, s.Unshare(ana, ws, ana))
		s.Assert(s.NoEntry(ws, ana), s.Refused(s.CanSSH(ana, ws), 0))
	})
}

// Without the experiment the guard is off, and an admin can still add
// themselves to a share list.
//
//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAdminSharesWithSelfWhenExperimentIsOff(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	require.NoError(t, s.Share(ana, ws, ana, codersdk.WorkspaceRoleUse))
	s.Assert(s.Allowed(s.CanSSH(ana, ws)))
}
