package static_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/scripts/scopecoverage/static"
)

// TestAnalyzeQuerier runs the analysis on the real dbauthz package and checks
// one querier method per resolution path against the checks it is known to
// make.
func TestAnalyzeQuerier(t *testing.T) {
	t.Parallel()

	result, err := static.Analyze("../../..",
		"./coderd/rbac", "./coderd/database", "./coderd/database/dbauthz")
	require.NoError(t, err)

	pairs := func(method string) []string {
		checks, ok := result.Querier[method]
		require.Truef(t, ok, "querier method %s not analyzed", method)
		out := make([]string, 0, len(checks))
		for _, c := range checks {
			out = append(out, c.Resource+":"+c.Action)
		}
		return out
	}

	for _, tc := range []struct {
		name   string
		method string
		want   []string
	}{
		// fetch: action from the helper, resource from the type argument.
		{"GenericFetch", "GetWorkspaceByID", []string{"workspace:read"}},
		// update: the fetch closure decides the object type.
		{"GenericUpdate", "UpdateTemplateMetaByID", []string{"template:update"}},
		// deleteQ.
		{"GenericDelete", "DeleteAPIKeyByID", []string{"api_key:delete"}},
		// insert with an rbac.Resource* object, a nested querier call, and a
		// direct authorizeContext.
		{"InsertWithNestedCalls", "InsertWorkspace", []string{"template:read", "template:use", "workspace:create"}},
		// A SQL filter prepared inside the querier.
		{"PreparedFilter", "GetWorkspaces", []string{"workspace:read"}},
		// The action comes from a helper that maps the transition onto it.
		{"ActionFromHelper", "InsertWorkspaceBuild", []string{"workspace:delete", "workspace:start", "workspace:stop"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := pairs(tc.method)
			for _, want := range tc.want {
				require.Contains(t, got, want)
			}
		})
	}

	// Exact, not just contains: over-reporting here would spread to every
	// handler that calls the method.
	// A workspace is either resource depending on whether it is dormant.
	require.Equal(t, []string{"workspace:read", "workspace_dormant:read"}, pairs("GetWorkspaceByID"))
	require.Equal(t, []string{"template:update"}, pairs("UpdateTemplateMetaByID"))
}
