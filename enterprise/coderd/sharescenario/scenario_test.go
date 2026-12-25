package sharescenario_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
)

// The scenarios use CanSSH because it is fast. This test shows it gives the
// same answer as opening the connection, for each kind of user.
func TestCanSSHAgreesWithConnect(t *testing.T) {
	t.Parallel()

	s := sharescenario.New(t)
	uma, ben, ana := s.Member("uma"), s.Member("ben"), s.Admin("ana")
	ws := s.Workspace(uma, "uma-dev")

	for _, tc := range []struct {
		user    *sharescenario.User
		allowed bool
	}{
		{uma, true},
		{ben, false},
		// Owner access is on in this package, so the admin can connect.
		{ana, true},
	} {
		canSSH, connect := s.CanSSH(tc.user, ws), s.Connect(tc.user, ws)
		if tc.allowed {
			s.Assert(s.Allowed(canSSH), s.Allowed(connect))
			continue
		}
		s.Assert(s.Refused(canSSH, 0), s.Refused(connect, http.StatusNotFound))
	}

	require.NoError(t, s.Share(uma, ws, ben, codersdk.WorkspaceRoleUse))
	s.Assert(
		s.HasEntry(ws, ben, codersdk.WorkspaceRoleUse),
		s.Allowed(s.CanSSH(ben, ws)),
		s.Allowed(s.Connect(ben, ws)),
	)
}

func TestRecorderKeepsOrder(t *testing.T) {
	t.Parallel()

	rec := sharescenario.NewRecorder()
	rec.Record("test", "first %d", 1)
	rec.Record("audit", "second")

	events := rec.Events()
	require.Len(t, events, 2)
	require.Equal(t, "first 1", events[0].Text)
	require.Equal(t, "audit", events[1].Source)
	require.Contains(t, rec.String(), "first 1\n")
}
