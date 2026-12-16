package mcp_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	mcpserver "github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// producerEventsDeploymentValues turns on the MCP HTTP endpoint and
// producer events.
func producerEventsDeploymentValues(t testing.TB) *codersdk.DeploymentValues {
	return coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
		dv.Experiments = []string{
			string(codersdk.ExperimentMCPServerHTTP),
			string(codersdk.ExperimentMCPServerProducerEvents),
		}
	})
}

// connectEvents opens a session with Coder's own events client, the one
// that Automations uses, so the tests check what that consumer sees.
func connectEvents(ctx context.Context, t *testing.T, url, token string) *mcpclient.EventsSession {
	t.Helper()
	session, err := mcpclient.ConnectEvents(ctx, slogtest.Make(t, nil), database.MCPServerConfig{
		Url:          url,
		AuthType:     "api_key",
		APIKeyHeader: codersdk.SessionTokenHeader,
		APIKeyValue:  token,
	}, nil, nil, coderdtest.NewIsolatedHTTPClient(nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPHTTP_ProducerEvents_List(t *testing.T) {
	t.Parallel()

	t.Run("ExperimentOff", func(t *testing.T) {
		t.Parallel()
		client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: mcpDeploymentValues(t)})
		defer closer.Close()
		_ = coderdtest.CreateFirstUser(t, client)
		ctx := testutil.Context(t, testutil.WaitLong)

		session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, client.SessionToken())
		require.False(t, session.Supported())
	})

	t.Run("ExperimentOn", func(t *testing.T) {
		t.Parallel()
		client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: producerEventsDeploymentValues(t)})
		defer closer.Close()
		_ = coderdtest.CreateFirstUser(t, client)
		ctx := testutil.Context(t, testutil.WaitLong)

		session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, client.SessionToken())
		require.True(t, session.Supported())
		types, err := session.List(ctx)
		require.NoError(t, err)
		names := make([]string, 0, len(types))
		for _, et := range types {
			names = append(names, et.Name)
		}
		require.Equal(t, []string{mcpserver.EventWorkspaceBuildCompleted}, names)
	})

	t.Run("ChatGPTToolset", func(t *testing.T) {
		t.Parallel()
		client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: producerEventsDeploymentValues(t)})
		defer closer.Close()
		_ = coderdtest.CreateFirstUser(t, client)
		ctx := testutil.Context(t, testutil.WaitLong)

		session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint+"?toolset=chatgpt", client.SessionToken())
		require.False(t, session.Supported(), "the ChatGPT toolset does not offer events")
	})
}
