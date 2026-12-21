package coderdtest_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestWorkspaceAgentWaiter(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"Update", "MissedUpdate", "ClosedStream"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			completed := time.Now()
			snapshot := func(version string) codersdk.Workspace {
				return codersdk.Workspace{LatestBuild: codersdk.WorkspaceBuild{
					Job: codersdk.ProvisionerJob{CompletedAt: &completed},
					Resources: []codersdk.WorkspaceResource{{Agents: []codersdk.WorkspaceAgent{
						{Name: "selected", Status: codersdk.WorkspaceAgentConnected, Version: version},
						{Name: "offline"},
					}}},
				}}
			}
			var watching atomic.Bool
			closed := make(chan struct{})
			server := testutil.NewHTTPTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/watch") {
					version := "old"
					if watching.Load() && mode != "Update" {
						version = "new"
					}
					_ = json.NewEncoder(w).Encode(snapshot(version))
					return
				}
				defer close(closed)
				watching.Store(true)
				w.Header().Set("Content-Type", "text/event-stream")
				if mode == "ClosedStream" {
					return
				}
				if mode == "Update" {
					_, _ = fmt.Fprint(w, "event: data\ndata: ")
					_ = json.NewEncoder(w).Encode(snapshot("new"))
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))

			client := codersdk.New(testutil.MustURL(t, server.URL))
			resources := coderdtest.NewWorkspaceAgentWaiter(t, client, uuid.New()).
				WithContext(ctx).AgentNames([]string{"selected"}).
				MatchResources(func(resources []codersdk.WorkspaceResource) bool {
					return resources[0].Agents[0].Version == "new"
				}).Wait()
			require.Len(t, resources, 1)
			require.Len(t, resources[0].Agents, 2)
			require.Equal(t, "new", resources[0].Agents[0].Version)
			testutil.TryReceive(ctx, t, closed)
			require.NoError(t, ctx.Err())
		})
	}
}
