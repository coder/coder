package coderd_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestFoundationsExperiment(t *testing.T) {
	t.Parallel()

	// The request names a foundation that does not exist, so the routes
	// answer it with the same 404 whichever of them are registered.
	for _, tc := range []struct {
		name        string
		experiments []string
		wantStatus  int
		wantMessage string
	}{
		{
			name:        "Disabled",
			experiments: nil,
			wantStatus:  http.StatusForbidden,
			wantMessage: string(codersdk.ExperimentFoundations),
		},
		{
			name:        "Enabled",
			experiments: []string{string(codersdk.ExperimentFoundations)},
			wantStatus:  http.StatusNotFound,
			wantMessage: httpapi.ResourceNotFoundResponse.Message,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ownerClient := coderdtest.New(t, &coderdtest.Options{
				DeploymentValues: coderdtest.DeploymentValues(t, func(v *codersdk.DeploymentValues) {
					v.Experiments = tc.experiments
				}),
			})
			owner := coderdtest.CreateFirstUser(t, ownerClient)
			client, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))

			ctx := testutil.Context(t, testutil.WaitLong)
			res, err := client.Request(ctx, http.MethodGet,
				fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s", owner.OrganizationID, uuid.New()), nil)
			require.NoError(t, err)
			defer res.Body.Close()

			sdkErr, ok := codersdk.AsError(codersdk.ReadBodyAsError(res))
			require.True(t, ok)
			require.Equal(t, tc.wantStatus, sdkErr.StatusCode())
			require.Contains(t, sdkErr.Message, tc.wantMessage)
		})
	}
}
