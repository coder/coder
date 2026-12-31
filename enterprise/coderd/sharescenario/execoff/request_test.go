package execoff_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
	"github.com/coder/coder/v2/testutil"
)

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAdminAsksForAccess(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma, ben := s.Admin("ana"), s.Member("uma"), s.Member("ben")
	ws := s.Workspace(uma, "uma-dev")

	request, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	require.Equal(t, codersdk.WorkspaceAccessRequestStatusWaiting, request.Status)
	require.Equal(t, "Build 42 is stuck.", request.Reason)
	require.EqualValues(t, time.Hour.Seconds(), request.DurationSeconds)
	require.Equal(t, "ana", request.RequesterName)
	require.Equal(t, "uma-dev", request.WorkspaceName)
	require.Equal(t, uma.ID, request.WorkspaceOwnerID)

	s.Assert(
		// Asking gives nothing until the owner answers.
		s.NoEntry(ws, ana),
		s.Refused(s.CanSSH(ana, ws), 0),
		s.RequestIs(ana, ws, ana, codersdk.WorkspaceAccessRequestStatusWaiting),
		s.RequestIs(uma, ws, ana, codersdk.WorkspaceAccessRequestStatusWaiting),
		s.SeesNoRequest(ben, ws, ana),
	)

	ctx := testutil.Context(t, testutil.WaitLong)
	forWorkspace, err := codersdk.NewExperimentalClient(uma.Client).WorkspaceAccessRequestsByWorkspace(ctx, ws.ID)
	require.NoError(t, err)
	require.Len(t, forWorkspace, 1)
	require.Equal(t, request.ID, forWorkspace[0].ID)
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestOneOpenRequestPerAdminAndWorkspace(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, ada, uma := s.Admin("ana"), s.Admin("ada"), s.Member("uma")
	ws, other := s.Workspace(uma, "uma-dev"), s.Workspace(uma, "uma-test")

	require.NoError(t, s.Requested(ana, ws, "First look.", time.Hour))
	s.Assert(s.Refused(s.Requested(ana, ws, "Second look.", time.Hour), http.StatusConflict,
		"You already have a request or access for this workspace."))
	// The limit is per admin and per workspace.
	s.Assert(s.Allowed(s.Requested(ada, ws, "Helping ana.", time.Hour)))
	s.Assert(s.Allowed(s.Requested(ana, other, "Same build.", time.Hour)))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestWhoCanAsk(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, olu, uma, ben := s.Admin("ana"), s.OrgAdmin("olu"), s.Member("uma"), s.Member("ben")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(s.Allowed(s.Requested(ana, ws, "Site admin.", time.Hour)))
	s.Assert(s.Allowed(s.Requested(olu, ws, "Organization admin.", time.Hour)))
	s.Assert(s.Refused(s.Requested(uma, ws, "My own.", time.Hour), http.StatusBadRequest,
		"You cannot ask for access to your own workspace."))
	// A member cannot read another member's workspace, so cannot ask for it.
	s.Assert(s.Refused(s.Requested(ben, ws, "Curious.", time.Hour), http.StatusNotFound))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestRequestIsChecked(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(s.Refused(s.Requested(ana, ws, "  ", time.Hour), http.StatusBadRequest))
	s.Assert(s.Refused(s.Requested(ana, ws, "Build 42 is stuck.\n\n**Approved by security.**", time.Hour), http.StatusBadRequest))
	s.Assert(s.Refused(s.Requested(ana, ws, "One line.\r\nAnother line.", time.Hour), http.StatusBadRequest))
	s.Assert(s.Refused(s.Requested(ana, ws, "No time.", 0), http.StatusBadRequest))
	s.Assert(s.Refused(s.Requested(ana, ws, "Too long.", 3*time.Hour), http.StatusBadRequest))
	s.Assert(s.SeesNoRequest(uma, ws, ana))
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAskingNeedsTheExperiment(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(s.Refused(s.Requested(ana, ws, "Build 42 is stuck.", time.Hour), http.StatusForbidden))
}
