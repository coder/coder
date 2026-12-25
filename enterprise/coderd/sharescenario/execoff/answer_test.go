package execoff_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/shareexpiry"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
)

const (
	waiting   = codersdk.WorkspaceAccessRequestStatusWaiting
	accepted  = codersdk.WorkspaceAccessRequestStatusAccepted
	declined  = codersdk.WorkspaceAccessRequestStatusDeclined
	withdrawn = codersdk.WorkspaceAccessRequestStatusWithdrawn
	timedOut  = codersdk.WorkspaceAccessRequestStatusTimedOut
)

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAdminAsksOwnerAccepts(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(s.Refused(s.Connect(ana, ws), http.StatusNotFound))

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	// The owner takes half an hour to answer. The hour starts at the answer.
	s.Advance(30 * time.Minute)
	require.NoError(t, s.Accept(uma, request))
	s.Assert(
		s.RequestIs(ana, ws, ana, accepted),
		s.HasEntry(ws, ana, codersdk.WorkspaceRoleUse),
		s.EntryEndsIn(ws, ana, time.Hour),
		s.Allowed(s.CanSSH(ana, ws)),
		s.Allowed(s.Dial(ana, ws)),
		s.InList(ana, ws),
	)
	// The admin has access, so cannot ask for more.
	s.Assert(s.Refused(s.Requested(ana, ws, "More time.", time.Hour), http.StatusConflict))

	s.Advance(61 * time.Minute)
	s.Assert(
		s.Refused(s.CanSSH(ana, ws), 0),
		s.Refused(s.Connect(ana, ws), http.StatusNotFound),
	)

	require.Equal(t, 1, s.Cleanup().SharesEnded)
	s.Assert(
		s.NoEntry(ws, ana),
		s.RequestedShareEnded(uma, ws, ana, codersdk.WorkspaceShareEndCauseExpired),
	)
	s.Assert(s.Allowed(s.Requested(ana, ws, "Build 43 is stuck.", time.Hour)))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestOwnerDeclines(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	require.NoError(t, s.Decline(uma, request))
	s.Assert(
		s.RequestIs(ana, ws, ana, declined),
		s.NoEntry(ws, ana),
		s.Refused(s.CanSSH(ana, ws), 0),
	)
	// An answer is final.
	s.Assert(s.Refused(s.Accept(uma, request), http.StatusConflict, "This request is no longer waiting for an answer."))
	s.Assert(s.NoEntry(ws, ana))
	// A declined request does not stop the admin from asking again.
	s.Assert(s.Allowed(s.Requested(ana, ws, "It is still stuck.", time.Hour)))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAdminWithdraws(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	s.Assert(s.Refused(s.Withdraw(uma, request), http.StatusForbidden, "Only the user who made this request can withdraw it."))
	require.NoError(t, s.Withdraw(ana, request))
	s.Assert(s.RequestIs(uma, ws, ana, withdrawn))
	s.Assert(s.Refused(s.Accept(uma, request), http.StatusConflict))
	s.Assert(s.NoEntry(ws, ana))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestNobodyAnswers(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)

	s.Advance(shareexpiry.RequestTimeout - time.Hour)
	require.Zero(t, s.Cleanup().RequestsTimedOut)
	s.Assert(s.RequestIs(uma, ws, ana, waiting))

	s.Advance(2 * time.Hour)
	require.Equal(t, 1, s.Cleanup().RequestsTimedOut)
	require.Equal(t, 1, promhelp.CounterValue(t, s.Metrics,
		"coderd_workspace_share_expiry_requests_timed_out_total", prometheus.Labels{}))
	s.Assert(s.RequestIs(uma, ws, ana, timedOut))
	s.Assert(s.Refused(s.Accept(uma, request), http.StatusConflict))
	s.Assert(s.NoEntry(ws, ana))
	require.Zero(t, s.Cleanup().RequestsTimedOut)
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestOwnerRevokesRequestedAccess(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	require.NoError(t, s.Accept(uma, request))
	s.Assert(s.Allowed(s.CanSSH(ana, ws)))

	require.NoError(t, s.Unshare(uma, ws, ana))
	s.Assert(
		s.NoEntry(ws, ana),
		s.Refused(s.CanSSH(ana, ws), 0),
		s.RequestedShareEnded(ana, ws, ana, codersdk.WorkspaceShareEndCauseRevoked),
	)
	// The cleanup has nothing left to end for this request.
	s.Advance(2 * time.Hour)
	require.Zero(t, s.Cleanup().SharesEnded)
	s.Assert(s.RequestedShareEnded(ana, ws, ana, codersdk.WorkspaceShareEndCauseRevoked))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestOnlyTheOwnerAnswers(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, ada, uma, ben := s.Admin("ana"), s.Admin("ada"), s.Member("uma"), s.Member("ben")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)

	const onlyOwner = "Only the owner of this workspace can answer this request."
	s.Assert(s.Refused(s.Accept(ana, request), http.StatusForbidden, onlyOwner))
	s.Assert(s.Refused(s.Accept(ada, request), http.StatusForbidden, onlyOwner))
	s.Assert(s.Refused(s.Decline(ada, request), http.StatusForbidden, onlyOwner))
	s.Assert(s.Refused(s.Accept(ben, request), http.StatusNotFound))
	s.Assert(
		s.RequestIs(uma, ws, ana, waiting),
		s.NoEntry(ws, ana),
	)
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAcceptNeedsSharingEnabled(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)

	s.DisableSharing()
	// With sharing disabled a workspace owner can no longer share their
	// workspace, and that permission is also what lets them read requests.
	s.Assert(s.Refused(s.Accept(uma, request), http.StatusNotFound))
	s.Assert(s.Refused(s.Requested(ana, ws, "Again.", time.Hour), http.StatusForbidden, "Workspace sharing is disabled for this organization."))
	s.Assert(s.RequestIs(ana, ws, ana, waiting))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestOwnerSharesAgainOverRequestedAccess(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	require.NoError(t, s.Accept(uma, request))

	// The owner decides the admin can stay, and shares with no end.
	require.NoError(t, s.Share(uma, ws, ana, codersdk.WorkspaceRoleUse))
	s.Advance(2 * time.Hour)
	require.Zero(t, s.Cleanup().SharesEnded)
	s.Assert(
		s.EntryHasNoEnd(ws, ana),
		s.Allowed(s.CanSSH(ana, ws)),
		// The request stays open for as long as the entry it gave exists.
		s.RequestIs(uma, ws, ana, accepted),
	)
	s.Assert(s.Refused(s.Requested(ana, ws, "More.", time.Hour), http.StatusConflict))

	require.NoError(t, s.Unshare(uma, ws, ana))
	s.Assert(s.RequestedShareEnded(uma, ws, ana, codersdk.WorkspaceShareEndCauseRevoked))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestDeletedWorkspaceCannotBeShared(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	s.DeleteWorkspace(ws)

	s.Assert(s.Refused(s.Accept(uma, request), http.StatusConflict, "This workspace was deleted, so the request cannot be accepted."))
	// The requester can still close the request.
	s.Assert(s.Allowed(s.Withdraw(ana, request)))
}
