package coderdenttest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
)

func TestEnterpriseEndpointsDocumented(t *testing.T) {
	t.Parallel()

	swaggerComments, err := coderdtest.ParseSwaggerComments(
		"..", "../legacyscim", "../../../coderd", "../../../coderd/workspaceconnwatcher", "../../../coderd/workspaceapps")
	require.NoError(t, err, "can't parse swagger comments")
	require.NotEmpty(t, swaggerComments, "swagger comments must be present")

	//nolint: dogsled
	_, _, api, _ := coderdenttest.NewWithAPI(t, nil)
	coderdtest.VerifySwaggerDefinitions(t, api.AGPL.APIHandler, swaggerComments,
		coderdtest.WithSwaggerRoutePrefix("/api/v2"),
		coderdtest.WithSwaggerDescriptionExemptions(enterpriseRoutesWithoutDescription))
}

// enterpriseRoutesWithoutDescription lists enterprise routes, formatted as
// "<method> <route>", that the API reference publishes without a
// @Description. They predate the requirement in
// coderdtest.VerifySwaggerDefinitions. Do not add routes here: give a new
// route a @Description, and remove a route from this list when you add one.
var enterpriseRoutesWithoutDescription = []string{
	"get /api/v2/organizations/{organization}/members/{user}/ai/spend",
}
