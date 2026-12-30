package execoff_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/shareexpiry"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
)

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAuditTellsTheWholeStory(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff(), sharescenario.AccessRequests())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	first, err := s.Request(ana, ws, "Build 42 is stuck.", time.Hour)
	require.NoError(t, err)
	s.Assert(
		s.Notified(uma, notifications.TemplateWorkspaceAccessRequested, 1),
		s.Notified(ana, notifications.TemplateWorkspaceAccessRequested, 0),
		// The owner answers by the request's ID, so the notification names it.
		s.NotifiedOfRequest(uma, first.ID),
	)
	require.NoError(t, s.Decline(uma, first))
	s.Assert(s.Notified(ana, notifications.TemplateWorkspaceAccessRequestDeclined, 1))

	second, err := s.Request(ana, ws, "It is still stuck.", time.Hour)
	require.NoError(t, err)
	require.NoError(t, s.Accept(uma, second))
	s.Assert(s.Notified(ana, notifications.TemplateWorkspaceAccessRequestAccepted, 1))
	s.Advance(61 * time.Minute)
	s.Cleanup()

	third, err := s.Request(ana, ws, "One more look.", time.Hour)
	require.NoError(t, err)
	require.NoError(t, s.Accept(uma, third))
	require.NoError(t, s.Unshare(uma, ws, ana))

	fourth, err := s.Request(ana, ws, "Never mind.", time.Hour)
	require.NoError(t, err)
	require.NoError(t, s.Withdraw(ana, fourth))

	_, err = s.Request(ana, ws, "Anyone there?", time.Hour)
	require.NoError(t, err)
	s.Advance(shareexpiry.RequestTimeout + time.Minute)
	s.Cleanup()
	s.Assert(
		s.Notified(ana, notifications.TemplateWorkspaceAccessRequestTimedOut, 1),
		s.Notified(uma, notifications.TemplateWorkspaceAccessRequested, 5),
	)

	require.Equal(t, []string{
		"requested", "declined",
		"requested", "accepted", "share_ended expired",
		"requested", "accepted", "share_ended revoked",
		"requested", "withdrawn",
		"requested", "timed_out",
	}, s.Story(ws))

	// Every entry about a request names it, so one request can be followed
	// through the audit log.
	s.Assert(
		s.Audited(ws, shareexpiry.EventAccepted, ana, "", 2),
		s.Audited(ws, shareexpiry.EventShareEnded, ana, "expired", 1),
		s.Audited(ws, shareexpiry.EventShareEnded, ana, "revoked", 1),
	)
}
