package cli_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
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
	source := clitest.CreateTemplateVersionSource(t, &echo.Responses{
		Parse:          echo.ParseComplete,
		ProvisionApply: echo.ApplyComplete,
	})
	ctx := testutil.Context(t, testutil.WaitLong)
	const name = "failure-cleanup"
	checkInvalid := func(value string) {
		t.Helper()
		inv, root := newCLI(t, "templates", "push", name, "--failure-ttl="+value, "--directory=-")
		clitest.SetupConfig(t, client, root)
		require.ErrorContains(t, inv.WithContext(ctx).Run(), "--failure-ttl must be zero or at least one minute")
	}
	push := func(want time.Duration, flags ...string) codersdk.Template {
		t.Helper()
		args := []string{"templates", "push", name, "--directory", source, "--test.provisioner", string(database.ProvisionerTypeEcho), "--yes"}
		inv, root := newCLI(t, append(args, flags...)...)
		clitest.SetupConfig(t, client, root)
		clitest.Run(t, inv.WithContext(ctx))
		template, err := client.TemplateByName(ctx, owner.OrganizationID, name)
		require.NoError(t, err)
		require.Equal(t, want.Milliseconds(), template.FailureTTLMillis)
		return template
	}

	checkInvalid("30s")
	created := push(time.Minute, "--failure-ttl=1m")
	checkInvalid("-1m")
	updated := push(30*time.Minute, "--failure-ttl=30m", "--activate=false")
	require.Equal(t, created.ActiveVersionID, updated.ActiveVersionID)
	push(30*time.Minute, "--display-name=Updated")
	push(0, "--failure-ttl=0s")
}

func TestTemplatePushFailureTTLNotEntitled(t *testing.T) {
	t.Parallel()

	client, _ := coderdenttest.New(t, &coderdenttest.Options{
		LicenseOptions: &coderdenttest.LicenseOptions{Features: license.Features{}},
	})
	inv, root := newCLI(t, "templates", "push", "example", "--failure-ttl=1h", "--directory=-")
	clitest.SetupConfig(t, client, root)
	require.ErrorContains(t, inv.Run(), "not entitled to use advanced template scheduling")
}
