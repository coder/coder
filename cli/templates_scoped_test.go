package cli_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/testutil"
)

func TestCompositeTemplateScopes(t *testing.T) {
	t.Parallel()

	client := coderdtest.New(t, &coderdtest.Options{IncludeProvisionerDaemon: true})
	owner := coderdtest.CreateFirstUser(t, client)
	templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.RoleTemplateAdmin())
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)

	scopedClient := func(t *testing.T, scope codersdk.APIKeyScope) *codersdk.Client {
		t.Helper()
		token, err := templateAdmin.CreateToken(testutil.Context(t, testutil.WaitShort), codersdk.Me, codersdk.CreateTokenRequest{
			Scopes: []codersdk.APIKeyScope{scope},
		})
		require.NoError(t, err)
		return codersdk.New(client.URL, codersdk.WithSessionToken(token.Key))
	}

	t.Run("AuthorPushes", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		name := testutil.GetRandomNameHyphenated(t)
		source := clitest.CreateTemplateVersionSource(t, &echo.Responses{
			Parse:          echo.ParseComplete,
			ProvisionApply: echo.ApplyComplete,
		})
		inv, root := clitest.New(t, "templates", "push", name, "--directory", source, "--test.provisioner", string(database.ProvisionerTypeEcho), "--yes")
		clitest.SetupConfig(t, scopedClient(t, codersdk.APIKeyScopeCoderTemplatesAuthor), root)
		require.NoError(t, inv.WithContext(ctx).Run())

		_, err := client.TemplateByName(ctx, owner.OrganizationID, name)
		require.NoError(t, err)
	})

	t.Run("BuildPulls", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		inv, root := clitest.New(t, "templates", "pull", "--tar", template.Name)
		clitest.SetupConfig(t, scopedClient(t, codersdk.APIKeyScopeCoderTemplatesBuild), root)
		var stdout bytes.Buffer
		inv.Stdout = &stdout
		require.NoError(t, inv.WithContext(ctx).Run())
		require.NotEmpty(t, stdout.Bytes())
	})
}
