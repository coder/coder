package cli_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/testutil"
)

func TestTemplatePushFailureTTL(t *testing.T) {
	t.Parallel()

	client, owner := coderdenttest.New(t, &coderdenttest.Options{
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{codersdk.FeatureAdvancedTemplateScheduling: 1},
		},
		Options: &coderdtest.Options{IncludeProvisionerDaemon: true},
	})
	templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.RoleTemplateAdmin())
	source := clitest.CreateTemplateVersionSource(t, &echo.Responses{
		Parse:          echo.ParseComplete,
		ProvisionApply: echo.ApplyComplete,
	})
	ctx := testutil.Context(t, testutil.WaitLong)
	const name = "failure-cleanup"
	checkInvalid := func(value string) {
		t.Helper()
		inv, root := newCLI(t, "templates", "push", name, "--failure-ttl="+value, "--directory=-")
		clitest.SetupConfig(t, templateAdmin, root)
		require.ErrorContains(t, inv.WithContext(ctx).Run(), "--failure-ttl must be zero or at least one minute")
	}
	var stderr bytes.Buffer
	push := func(want time.Duration, flags ...string) codersdk.Template {
		t.Helper()
		args := []string{"templates", "push", name, "--directory", source, "--test.provisioner", string(database.ProvisionerTypeEcho), "--yes"}
		inv, root := newCLI(t, append(args, flags...)...)
		clitest.SetupConfig(t, templateAdmin, root)
		stderr.Reset()
		inv.Stderr = &stderr
		clitest.Run(t, inv.WithContext(ctx))
		template, err := templateAdmin.TemplateByName(ctx, owner.OrganizationID, name)
		require.NoError(t, err)
		require.Equal(t, want.Milliseconds(), template.FailureTTLMillis)
		return template
	}

	checkInvalid("30s")
	checkInvalid("-1m")
	created := push(time.Minute, "--failure-ttl=1m")
	updated := push(30*time.Minute, "--failure-ttl=30m", "--activate=false")
	require.Equal(t, created.ActiveVersionID, updated.ActiveVersionID)
	require.Contains(t, stderr.String(), "failure cleanup delay to 30m")
	push(30*time.Minute, "--display-name=Updated")
	push(0, "--failure-ttl=0s")
	require.Contains(t, stderr.String(), "turning off template failure cleanup")
}

func TestTemplatePushFailureTTLNotEntitled(t *testing.T) {
	t.Parallel()

	client, owner := coderdenttest.New(t, &coderdenttest.Options{
		LicenseOptions: &coderdenttest.LicenseOptions{Features: license.Features{}},
	})
	templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.RoleTemplateAdmin())
	inv, root := newCLI(t, "templates", "push", "example", "--failure-ttl=1h", "--directory=-")
	clitest.SetupConfig(t, templateAdmin, root)
	require.ErrorContains(t, inv.Run(), "--failure-ttl requires Advanced Template Scheduling")
}
