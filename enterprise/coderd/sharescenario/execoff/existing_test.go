// Package execoff_test holds the scenarios that run with owner workspace
// access disabled. That setting changes the built-in roles for the whole
// process, so these tests do not run in parallel and share the package
// with nothing else.
package execoff_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/sharescenario"
)

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestAdminCannotConnect(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff())
	ana, uma := s.Admin("ana"), s.Member("uma")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(
		s.Refused(s.CanSSH(ana, ws), 0),
		s.Refused(s.Connect(ana, ws), http.StatusNotFound),
		s.Allowed(s.CanSSH(uma, ws)),
		s.Allowed(s.Connect(uma, ws)),
	)
}

//nolint:paralleltest // Owner access off changes the built-in roles for the process.
func TestOrdinarySharingUnchanged(t *testing.T) {
	s := sharescenario.New(t, sharescenario.OwnerAccessOff())
	uma, ben := s.Member("uma"), s.Member("ben")
	ws := s.Workspace(uma, "uma-dev")

	s.Assert(s.Refused(s.CanSSH(ben, ws), 0))

	require.NoError(t, s.Share(uma, ws, ben, codersdk.WorkspaceRoleUse))
	s.Assert(
		s.HasEntry(ws, ben, codersdk.WorkspaceRoleUse),
		s.Allowed(s.CanSSH(ben, ws)),
		s.Allowed(s.Dial(ben, ws)),
	)

	require.NoError(t, s.Unshare(uma, ws, ben))
	s.Assert(
		s.NoEntry(ws, ben),
		s.Refused(s.CanSSH(ben, ws), 0),
		s.Refused(s.Connect(ben, ws), http.StatusNotFound),
	)
}
