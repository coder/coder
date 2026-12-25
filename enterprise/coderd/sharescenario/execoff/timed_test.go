package execoff_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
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
		s.Audited(ws, "share_ended", ana, "", 0),
	)

	// The cleanup removes the entry and records that the share ended.
	result := s.Cleanup()
	require.Equal(t, 1, result.SharesEnded)
	s.Assert(
		s.Audited(ws, "share_ended", ana, "expired", 1),
		s.Refused(s.CanSSH(ana, ws), 0),
	)
	require.Equal(t, 1, promhelp.CounterValue(t, s.Metrics,
		"coderd_workspace_share_expiry_shares_ended_total", prometheus.Labels{"cause": "expired"}))

	// A second pass finds nothing and writes nothing.
	result = s.Cleanup()
	require.Zero(t, result.SharesEnded)
	s.Assert(s.Audited(ws, "share_ended", ana, "expired", 1))
}

// A share that has not ended, and a share with no end, are left alone.
//
//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestCleanupLeavesRunningShares(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, ben, uma := s.Admin("ana"), s.Member("ben"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	require.NoError(t, s.ShareFor(uma, ws, ana, codersdk.WorkspaceRoleUse, time.Hour))
	require.NoError(t, s.Share(uma, ws, ben, codersdk.WorkspaceRoleUse))

	s.Advance(30 * time.Minute)
	result := s.Cleanup()
	require.Zero(t, result.SharesEnded)
	require.EqualValues(t, 1, result.TimedSharing)
	s.Assert(
		s.EntryEndsIn(ws, ana, 30*time.Minute),
		s.EntryHasNoEnd(ws, ben),
	)

	s.Advance(31 * time.Minute)
	result = s.Cleanup()
	require.Equal(t, 1, result.SharesEnded)
	require.Zero(t, result.TimedSharing)
	s.Assert(
		s.NoEntry(ws, ana),
		s.EntryHasNoEnd(ws, ben),
		s.Allowed(s.CanSSH(ben, ws)),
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
