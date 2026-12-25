package execoff_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
)

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestOwnerGivesTimedAccess(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(s.Refused(s.CanSSH(ana, ws), 0))

	require.NoError(t, s.ShareFor(uma, ws, ana, codersdk.WorkspaceRoleUse, 10*time.Minute))
	s.Assert(
		s.EntryEndsIn(ws, ana, 10*time.Minute),
		s.Allowed(s.CanSSH(ana, ws)),
		s.Allowed(s.Dial(ana, ws)),
	)

	s.Advance(9 * time.Minute)
	s.Assert(s.Allowed(s.CanSSH(ana, ws)))

	// Nothing removes the entry here. The permission check alone stops
	// access at the end time.
	s.Advance(2 * time.Minute)
	s.Assert(
		s.Refused(s.CanSSH(ana, ws), 0),
		s.Refused(s.Connect(ana, ws), http.StatusNotFound),
		s.NoEntry(ws, ana),
		s.Allowed(s.CanSSH(uma, ws)),
	)
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestSharingAgainReplacesEndTime(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	require.NoError(t, s.ShareFor(uma, ws, ana, codersdk.WorkspaceRoleUse, 10*time.Minute))
	require.NoError(t, s.ShareFor(uma, ws, ana, codersdk.WorkspaceRoleUse, time.Hour))
	s.Assert(s.EntryEndsIn(ws, ana, time.Hour))

	require.NoError(t, s.Share(uma, ws, ana, codersdk.WorkspaceRoleUse))
	s.Assert(s.EntryHasNoEnd(ws, ana))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestDurationIsChecked(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(
		s.Refused(s.ShareFor(uma, ws, ana, codersdk.WorkspaceRoleUse, coderd.WorkspaceShareMaxDuration+time.Second), http.StatusBadRequest),
		s.Refused(s.ShareFor(uma, ws, ana, codersdk.WorkspaceRoleUse, 0), http.StatusBadRequest),
		s.NoEntry(ws, ana),
	)
	// A new Assert, because every action in one Assert runs before its
	// first condition is checked.
	s.Assert(s.Allowed(s.ShareFor(uma, ws, ana, codersdk.WorkspaceRoleUse, coderd.WorkspaceShareMaxDuration)))
}

// The workspace list is filtered in SQL, apart from the permission check
// that guards a connection. Both must stop counting the entry at its end
// time.
//
//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestEndedShareLeavesTheWorkspaceList(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ben, uma := s.Member("ben"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	require.NoError(t, s.ShareFor(uma, ws, ben, codersdk.WorkspaceRoleUse, 10*time.Minute))
	s.Assert(s.InList(ben, ws))

	s.Advance(11 * time.Minute)
	s.Assert(s.NotInList(ben, ws), s.InList(uma, ws))
}
