package database_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

func TestStringMapOfIntScan(t *testing.T) {
	t.Parallel()

	// A null column clears the map, so callers can tell no usage recorded from
	// an empty object.
	m := database.StringMapOfInt{"cursor": 1}
	require.NoError(t, m.Scan(nil))
	require.Nil(t, m)
	require.NoError(t, m.Scan([]byte(`{}`)))
	require.NotNil(t, m)
	require.Empty(t, m)
}

func TestWorkspaceBuildDeadlineSourcesValue(t *testing.T) {
	t.Parallel()

	type sources = database.WorkspaceBuildDeadlineSources
	const (
		app        = codersdk.WorkspaceBuildDeadlineSourceTypeApp
		connection = codersdk.WorkspaceBuildDeadlineSourceTypeConnection
		chat       = codersdk.WorkspaceBuildDeadlineSourceTypeChatHeartbeat
		ssh        = codersdk.ConnectionLogMethodSSH
		pty        = codersdk.ConnectionLogMethodReconnectingPTY
		ports      = codersdk.ConnectionLogMethodPortForwarding
		wsApp      = codersdk.ConnectionLogMethodWorkspaceApp
	)
	agent, appID := uuid.New(), uuid.New()

	// Nil encodes as an empty JSON array, never SQL NULL.
	v, err := sources(nil).Value()
	require.NoError(t, err)
	require.Equal(t, []byte("[]"), v)

	for _, tc := range []struct {
		name string
		in   sources
		err  string
	}{
		{"AllTypes", sources{
			{Type: app, Method: ssh, AppName: "vscode", AgentID: agent},
			{Type: app, Method: pty, AppName: "reconnecting_pty", AgentID: agent},
			{Type: app, Method: ports, AppName: "port_forwarding", AgentID: agent},
			{Type: app, Method: wsApp, AppID: appID, AgentID: agent, DisplayName: "Claude Code"},
			{Type: connection, AgentID: agent},
			{Type: chat},
			{Type: codersdk.WorkspaceBuildDeadlineSourceTypeChatWorkspaceUpload},
		}, ""},
		{"AppWithoutName", sources{{Type: app, Method: ssh, AgentID: agent}}, "requires a normalized app name"},
		{"AppWithUnnormalizedName", sources{{Type: app, Method: ssh, AppName: "VS-Code", AgentID: agent}}, "requires a normalized app name"},
		{"AppWithoutAgent", sources{{Type: app, Method: ssh, AppName: "vscode"}}, "requires a normalized app name"},
		{"AppWithOtherMethod", sources{{Type: app, Method: pty, AppName: "vscode", AgentID: agent}}, `has method "ssh"`},
		{"AppWithoutMethod", sources{{Type: app, AppName: "vscode", AgentID: agent}}, "unsupported method"},
		{"AppWithTunnel", sources{{Type: app, Method: codersdk.ConnectionLogMethodTunnel, AppName: "vscode", AgentID: agent}}, "unsupported method"},
		{"AppNameWithAppID", sources{{Type: app, Method: ssh, AppName: "vscode", AppID: appID, AgentID: agent}}, "unexpected fields"},
		{"WorkspaceAppWithoutAppID", sources{{Type: app, Method: wsApp, AgentID: agent, DisplayName: "Claude Code"}}, "workspace app source requires"},
		{"WorkspaceAppWithoutAgent", sources{{Type: app, Method: wsApp, AppID: appID, DisplayName: "Claude Code"}}, "workspace app source requires"},
		{"WorkspaceAppWithoutDisplayName", sources{{Type: app, Method: wsApp, AppID: appID, AgentID: agent}}, "workspace app source requires"},
		{"WorkspaceAppWithAppName", sources{{Type: app, Method: wsApp, AppName: "vscode", AppID: appID, AgentID: agent, DisplayName: "Claude Code"}}, "unexpected fields"},
		{"ConnectionWithoutAgent", sources{{Type: connection}}, "connection source requires"},
		{"ConnectionWithMethod", sources{{Type: connection, Method: ssh, AgentID: agent}}, "unexpected fields"},
		{"UnknownType", sources{{Type: "ssh"}}, "unknown deadline source type"},
		{"FieldOfAnotherType", sources{{Type: connection, AgentID: agent, AppName: "vscode"}}, "unexpected fields"},
		{"InvalidAfterValid", sources{{Type: chat}, {Type: chat, AgentID: agent}}, "unexpected fields"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := tc.in.Value()
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			var roundTrip sources
			require.NoError(t, roundTrip.Scan(raw))
			require.Equal(t, tc.in, roundTrip)
		})
	}
}

func TestWorkspaceACLEndTime(t *testing.T) {
	t.Parallel()

	end := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	perms := []policy.Action{policy.ActionRead, policy.ActionSSH}
	acl := database.WorkspaceACL{
		"timed":  {Permissions: perms, ExpiresAt: end},
		"no-end": {Permissions: perms},
	}

	// The entry gives access up to its end time and none from that
	// instant on.
	for _, tc := range []struct {
		name  string
		now   time.Time
		timed bool
	}{
		{"Before", end.Add(-time.Nanosecond), true},
		{"AtTheEndTime", end, false},
		{"After", end.Add(time.Nanosecond), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := acl.RBACACLAt(tc.now)
			require.Equal(t, perms, got["no-end"])
			_, ok := got["timed"]
			require.Equal(t, tc.timed, ok)
		})
	}

	// An entry stored before end times existed reads back with no end.
	var old database.WorkspaceACL
	require.NoError(t, old.Scan([]byte(`{"u":{"permissions":["read"]}}`)))
	require.True(t, old["u"].ExpiresAt.IsZero())
	require.False(t, old["u"].Ended(end))

	// An entry with no end is stored without the field, as before.
	stored, err := database.WorkspaceACL{"u": {Permissions: []policy.Action{policy.ActionRead}}}.Value()
	require.NoError(t, err)
	require.JSONEq(t, `{"u":{"permissions":["read"]}}`, string(stored.([]byte)))
}
