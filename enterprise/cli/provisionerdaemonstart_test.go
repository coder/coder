package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/buildinfo"
	agplcli "github.com/coder/coder/v2/cli"
	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/coder/v2/testutil/expecter"
)

func TestProvisionerDaemon_PSK(t *testing.T) {
	t.Parallel()

	t.Run("OK", func(t *testing.T) {
		t.Parallel()

		client, _ := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		inv, conf := newCLI(t, "provisionerd", "start", "--psk=provisionersftw", "--name=matt-daemon")
		err := conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
		defer cancel()
		clitest.Start(t, inv)
		stdout.ExpectNoMatchBefore(ctx, "check entitlement", "starting provisioner daemon")
		stdout.ExpectMatch(ctx, "matt-daemon")

		var daemons []codersdk.ProvisionerDaemon
		require.Eventually(t, func() bool {
			daemons, err = client.ProvisionerDaemons(ctx)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		require.Equal(t, "matt-daemon", daemons[0].Name)
		require.Equal(t, provisionersdk.ScopeOrganization, daemons[0].Tags[provisionersdk.TagScope])
		require.Equal(t, buildinfo.Version(), daemons[0].Version)
		require.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})

	t.Run("AnotherOrgByNameWithUser", func(t *testing.T) {
		t.Parallel()
		client, _ := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		anotherOrg := coderdenttest.CreateOrganization(t, client, coderdenttest.CreateOrganizationOptions{})
		anotherClient, _ := coderdtest.CreateAnotherUser(t, client, anotherOrg.ID, rbac.RoleTemplateAdmin())
		inv, conf := newCLI(t, "provisionerd", "start", "--name", "org-daemon", "--org", anotherOrg.Name)
		clitest.SetupConfig(t, anotherClient, conf)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
		defer cancel()
		clitest.Start(t, inv)
		stdout.ExpectMatch(ctx, "starting provisioner daemon")
	})

	t.Run("NoUserNoPSK", func(t *testing.T) {
		t.Parallel()
		client, _ := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
				},
			},
		})
		inv, conf := newCLI(t, "provisionerd", "start", "--name", "org-daemon")
		err := conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
		defer cancel()
		err = inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "must provide a pre-shared key or provisioner key when not authenticated as a user")
	})
}

func TestProvisionerDaemon_SessionToken(t *testing.T) {
	t.Parallel()
	t.Run("ScopeUser", func(t *testing.T) {
		t.Parallel()
		client, admin := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
				},
			},
		})
		anotherClient, anotherUser := coderdtest.CreateAnotherUser(t, client, admin.OrganizationID)
		inv, conf := newCLI(t, "provisionerd", "start", "--tag", "scope=user", "--name", "my-daemon")
		clitest.SetupConfig(t, anotherClient, conf)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
		defer cancel()
		clitest.Start(t, inv)
		stdout.ExpectMatch(ctx, "starting provisioner daemon")

		var daemons []codersdk.ProvisionerDaemon
		var err error
		require.Eventually(t, func() bool {
			daemons, err = client.ProvisionerDaemons(ctx)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		assert.Equal(t, "my-daemon", daemons[0].Name)
		assert.Equal(t, provisionersdk.ScopeUser, daemons[0].Tags[provisionersdk.TagScope])
		assert.Equal(t, anotherUser.ID.String(), daemons[0].Tags[provisionersdk.TagOwner])
		assert.Equal(t, buildinfo.Version(), daemons[0].Version)
		assert.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})

	t.Run("ScopeAnotherUser", func(t *testing.T) {
		t.Parallel()
		client, admin := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
				},
			},
		})
		anotherClient, anotherUser := coderdtest.CreateAnotherUser(t, client, admin.OrganizationID)
		inv, conf := newCLI(t, "provisionerd", "start", "--tag", "scope=user", "--tag", "owner="+admin.UserID.String(), "--name", "my-daemon")
		clitest.SetupConfig(t, anotherClient, conf)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
		defer cancel()
		clitest.Start(t, inv)
		stdout.ExpectMatch(ctx, "starting provisioner daemon")

		var daemons []codersdk.ProvisionerDaemon
		var err error
		require.Eventually(t, func() bool {
			daemons, err = client.ProvisionerDaemons(ctx)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		assert.Equal(t, "my-daemon", daemons[0].Name)
		assert.Equal(t, provisionersdk.ScopeUser, daemons[0].Tags[provisionersdk.TagScope])
		// This should get clobbered to the user who started the daemon.
		assert.Equal(t, anotherUser.ID.String(), daemons[0].Tags[provisionersdk.TagOwner])
		assert.Equal(t, buildinfo.Version(), daemons[0].Version)
		assert.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})

	t.Run("ScopeOrg", func(t *testing.T) {
		t.Parallel()
		client, admin := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
				},
			},
		})
		anotherClient, _ := coderdtest.CreateAnotherUser(t, client, admin.OrganizationID, rbac.RoleTemplateAdmin())
		inv, conf := newCLI(t, "provisionerd", "start", "--tag", "scope=organization", "--name", "org-daemon")
		clitest.SetupConfig(t, anotherClient, conf)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
		defer cancel()
		clitest.Start(t, inv)
		stdout.ExpectMatch(ctx, "starting provisioner daemon")

		var daemons []codersdk.ProvisionerDaemon
		var err error
		require.Eventually(t, func() bool {
			daemons, err = client.ProvisionerDaemons(ctx)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		assert.Equal(t, "org-daemon", daemons[0].Name)
		assert.Equal(t, provisionersdk.ScopeOrganization, daemons[0].Tags[provisionersdk.TagScope])
		assert.Equal(t, buildinfo.Version(), daemons[0].Version)
		assert.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})

	t.Run("ScopeUserAnotherOrg", func(t *testing.T) {
		t.Parallel()
		client, _ := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		anotherOrg := coderdenttest.CreateOrganization(t, client, coderdenttest.CreateOrganizationOptions{})
		anotherClient, anotherUser := coderdtest.CreateAnotherUser(t, client, anotherOrg.ID, rbac.RoleTemplateAdmin())
		inv, conf := newCLI(t, "provisionerd", "start", "--tag", "scope=user", "--name", "org-daemon", "--org", anotherOrg.ID.String())
		clitest.SetupConfig(t, anotherClient, conf)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
		defer cancel()
		clitest.Start(t, inv)
		stdout.ExpectMatch(ctx, "starting provisioner daemon")

		var daemons []codersdk.ProvisionerDaemon
		var err error
		require.Eventually(t, func() bool {
			daemons, err = client.OrganizationProvisionerDaemons(ctx, anotherOrg.ID, nil)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		assert.Equal(t, "org-daemon", daemons[0].Name)
		assert.Equal(t, provisionersdk.ScopeUser, daemons[0].Tags[provisionersdk.TagScope])
		assert.Equal(t, anotherUser.ID.String(), daemons[0].Tags[provisionersdk.TagOwner])
		assert.Equal(t, buildinfo.Version(), daemons[0].Version)
		assert.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})
}

func TestProvisionerDaemon_ProvisionerKey(t *testing.T) {
	t.Parallel()

	t.Run("OK", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()
		client, user := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		// nolint:gocritic // test
		res, err := client.CreateProvisionerKey(ctx, user.OrganizationID, codersdk.CreateProvisionerKeyRequest{
			Name: "dont-TEST-me",
		})
		require.NoError(t, err)
		inv, conf := newCLI(t, "provisionerd", "start", "--key", res.Key, "--name=matt-daemon")
		err = conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		clitest.Start(t, inv)
		stdout.ExpectNoMatchBefore(ctx, "check entitlement", "starting provisioner daemon")
		stdout.ExpectMatch(ctx, "matt-daemon")

		var daemons []codersdk.ProvisionerDaemon
		require.Eventually(t, func() bool {
			daemons, err = client.OrganizationProvisionerDaemons(ctx, user.OrganizationID, nil)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		require.Equal(t, "matt-daemon", daemons[0].Name)
		require.Equal(t, provisionersdk.ScopeOrganization, daemons[0].Tags[provisionersdk.TagScope])
		require.Equal(t, buildinfo.Version(), daemons[0].Version)
		require.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})

	t.Run("OKWithTags", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()
		client, user := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		//nolint:gocritic // ignore This client is operating as the owner user, which has unrestricted permissions
		res, err := client.CreateProvisionerKey(ctx, user.OrganizationID, codersdk.CreateProvisionerKeyRequest{
			Name: "dont-TEST-me",
			Tags: map[string]string{
				"tag1": "value1",
				"tag2": "value2",
			},
		})
		require.NoError(t, err)
		inv, conf := newCLI(t, "provisionerd", "start", "--key", res.Key, "--name=matt-daemon")
		err = conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		clitest.Start(t, inv)
		stdout.ExpectNoMatchBefore(ctx, "check entitlement", "starting provisioner daemon")
		stdout.ExpectMatch(ctx, `tags={"tag1":"value1","tag2":"value2"}`)

		var daemons []codersdk.ProvisionerDaemon
		require.Eventually(t, func() bool {
			daemons, err = client.OrganizationProvisionerDaemons(ctx, user.OrganizationID, nil)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		require.Equal(t, "matt-daemon", daemons[0].Name)
		require.Equal(t, provisionersdk.ScopeOrganization, daemons[0].Tags[provisionersdk.TagScope])
		require.Equal(t, buildinfo.Version(), daemons[0].Version)
		require.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})

	t.Run("NoProvisionerKeyFound", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()
		client, _ := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})

		inv, conf := newCLI(t, "provisionerd", "start", "--key", "ThisKeyDoesNotExist", "--name=matt-daemon")
		err := conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		err = inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "unable to get provisioner key details")
	})

	t.Run("NoPSK", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()
		client, user := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		// nolint:gocritic // test
		res, err := client.CreateProvisionerKey(ctx, user.OrganizationID, codersdk.CreateProvisionerKeyRequest{
			Name: "dont-TEST-me",
		})
		require.NoError(t, err)
		inv, conf := newCLI(t, "provisionerd", "start", "--psk", "provisionersftw", "--key", res.Key, "--name=matt-daemon")
		err = conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		err = inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "cannot provide both provisioner key --key and pre-shared key --psk")
	})

	t.Run("NoTags", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()
		client, user := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		// nolint:gocritic // test
		res, err := client.CreateProvisionerKey(ctx, user.OrganizationID, codersdk.CreateProvisionerKeyRequest{
			Name: "dont-TEST-me",
		})
		require.NoError(t, err)
		inv, conf := newCLI(t, "provisionerd", "start", "--tag", "mykey=yourvalue", "--key", res.Key, "--name=matt-daemon")
		err = conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		err = inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "cannot provide tags when using provisioner key")
	})

	t.Run("AnotherOrg", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()
		client, _ := coderdenttest.New(t, &coderdenttest.Options{
			ProvisionerDaemonPSK: "provisionersftw",
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
					codersdk.FeatureMultipleOrganizations:      1,
				},
			},
		})
		anotherOrg := coderdenttest.CreateOrganization(t, client, coderdenttest.CreateOrganizationOptions{})
		// nolint:gocritic // test
		res, err := client.CreateProvisionerKey(ctx, anotherOrg.ID, codersdk.CreateProvisionerKeyRequest{
			Name: "dont-TEST-me",
		})
		require.NoError(t, err)
		inv, conf := newCLI(t, "provisionerd", "start", "--key", res.Key, "--name=matt-daemon")
		err = conf.URL().Write(client.URL.String())
		require.NoError(t, err)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		clitest.Start(t, inv)
		stdout.ExpectNoMatchBefore(ctx, "check entitlement", "starting provisioner daemon")
		stdout.ExpectMatch(ctx, "matt-daemon")
		var daemons []codersdk.ProvisionerDaemon
		require.Eventually(t, func() bool {
			daemons, err = client.OrganizationProvisionerDaemons(ctx, anotherOrg.ID, nil)
			if err != nil {
				return false
			}
			return len(daemons) == 1
		}, testutil.WaitShort, testutil.IntervalSlow)
		require.Equal(t, "matt-daemon", daemons[0].Name)
		require.Equal(t, provisionersdk.ScopeOrganization, daemons[0].Tags[provisionersdk.TagScope])
		require.Equal(t, buildinfo.Version(), daemons[0].Version)
		require.Equal(t, proto.CurrentVersion.String(), daemons[0].APIVersion)
	})
}

// A provisioner daemon accepts the job types that --job-type gives, and no
// others. Without the flag it accepts the default ones.
func TestProvisionerDaemon_JobTypes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		args []string
		// env is the value of CODER_PROVISIONER_DAEMON_JOB_TYPES.
		env  string
		want []database.ProvisionerJobType
	}{
		{
			name: "Given",
			// The flag takes a job type in any case.
			args: []string{"--job-type", "foundation_build", "--job-type", "Workspace_Build"},
			want: []database.ProvisionerJobType{
				database.ProvisionerJobTypeWorkspaceBuild,
				database.ProvisionerJobTypeFoundationBuild,
			},
		},
		{
			name: "CommaSeparated",
			args: []string{"--job-type", "workspace_build,template_version_import"},
			want: []database.ProvisionerJobType{
				database.ProvisionerJobTypeTemplateVersionImport,
				database.ProvisionerJobTypeWorkspaceBuild,
			},
		},
		{
			name: "Environment",
			env:  "workspace_build,template_version_import",
			want: []database.ProvisionerJobType{
				database.ProvisionerJobTypeTemplateVersionImport,
				database.ProvisionerJobTypeWorkspaceBuild,
			},
		},
		{
			name: "NoneGiven",
			want: []database.ProvisionerJobType{
				database.ProvisionerJobTypeTemplateVersionImport,
				database.ProvisionerJobTypeWorkspaceBuild,
				database.ProvisionerJobTypeTemplateVersionDryRun,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, ps := dbtestutil.NewDB(t)
			client, _ := coderdenttest.New(t, &coderdenttest.Options{
				Options: &coderdtest.Options{
					Database: db,
					Pubsub:   ps,
				},
				ProvisionerDaemonPSK: "provisionersftw",
				LicenseOptions: &coderdenttest.LicenseOptions{
					Features: license.Features{
						codersdk.FeatureExternalProvisionerDaemons: 1,
					},
				},
			})
			args := append([]string{"provisionerd", "start", "--psk=provisionersftw", "--name=job-types"}, tc.args...)
			inv, conf := newCLI(t, args...)
			if tc.env != "" {
				inv.Environ.Set("CODER_PROVISIONER_DAEMON_JOB_TYPES", tc.env)
			}
			err := conf.URL().Write(client.URL.String())
			require.NoError(t, err)
			ctx := testutil.Context(t, testutil.WaitLong)
			clitest.Start(t, inv.WithContext(ctx))

			var daemons []database.ProvisionerDaemon
			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				daemons, err = db.GetProvisionerDaemons(ctx)
				return assert.NoError(t, err) && len(daemons) == 1
			}, testutil.IntervalFast)
			require.Len(t, daemons, 1)
			require.Equal(t, "job-types", daemons[0].Name)
			require.Equal(t, tc.want, daemons[0].JobTypes)
		})
	}

	// The command refuses a user-scoped daemon that accepts foundation
	// builds, and does not connect.
	t.Run("UserScopeWithFoundationBuild", func(t *testing.T) {
		t.Parallel()

		client, admin := coderdenttest.New(t, &coderdenttest.Options{
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
				},
			},
		})
		anotherClient, _ := coderdtest.CreateAnotherUser(t, client, admin.OrganizationID)
		inv, conf := newCLI(t, "provisionerd", "start", "--name=user-scoped", "--tag", "scope=user", "--job-type", "foundation_build")
		clitest.SetupConfig(t, anotherClient, conf)
		ctx := testutil.Context(t, testutil.WaitLong)
		err := inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, `a provisioner daemon with scope "user" cannot accept the job type "foundation_build"`)
	})

	// The same with a provisioner key whose tags make the daemon
	// user-scoped.
	t.Run("UserScopedKeyWithFoundationBuild", func(t *testing.T) {
		t.Parallel()

		client, owner := coderdenttest.New(t, &coderdenttest.Options{
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureExternalProvisionerDaemons: 1,
				},
			},
		})
		ctx := testutil.Context(t, testutil.WaitLong)
		//nolint:gocritic // Only an owner creates a provisioner key.
		key, err := client.CreateProvisionerKey(ctx, owner.OrganizationID, codersdk.CreateProvisionerKeyRequest{
			Name: "user-scoped",
			Tags: map[string]string{provisionersdk.TagScope: provisionersdk.ScopeUser},
		})
		require.NoError(t, err)
		inv, conf := newCLI(t, "provisionerd", "start", "--key", key.Key, "--name=user-scoped", "--job-type", "foundation_build")
		require.NoError(t, conf.URL().Write(client.URL.String()))
		err = inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, `a provisioner daemon with scope "user" cannot accept the job type "foundation_build"`)
	})

	// The command refuses a value that is no job type.
	t.Run("Unknown", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		inv, _ := newCLI(t, "provisionerd", "start", "--psk=provisionersftw", "--job-type", "unknown")
		err := inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "invalid choice: unknown")
	})
}

// The daemon waits for a foundation Apply that it runs when it gets an
// interrupt, and does not cancel it. A second stop signal ends the wait, and
// a third one ends the delivery of the result.
func TestProvisionerDaemon_InterruptWaitsForFoundationApply(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("The command of the resource is a POSIX shell command.")
	}

	// overFourMiB is the size of the value of the resource padding. With it
	// the state that Terraform returns, in the result of the Apply and in
	// its failure, is larger than 4 MiB.
	const overFourMiB = 5 << 20

	for _, tc := range []struct {
		name string
		// secondSignal ends the wait. Without it the Apply is let finish.
		secondSignal bool
		// thirdSignal ends the delivery of the result of the killed Apply.
		// coderd is out of reach from the second signal on.
		thirdSignal bool
	}{
		{name: "Finishes"},
		{name: "SecondSignal", secondSignal: true},
		{name: "ThirdSignalWithoutCoderd", secondSignal: true, thirdSignal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			client, owner := coderdenttest.New(t, &coderdenttest.Options{
				Options: &coderdtest.Options{
					DeploymentValues: coderdtest.DeploymentValues(t, func(v *codersdk.DeploymentValues) {
						v.Experiments = []string{string(codersdk.ExperimentFoundations)}
					}),
				},
				ProvisionerDaemonPSK: "provisionersftw",
				LicenseOptions: &coderdenttest.LicenseOptions{
					Features: license.Features{
						codersdk.FeatureExternalProvisionerDaemons: 1,
					},
				},
			})
			templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))
			admin := codersdk.NewExperimentalClient(templateAdmin)
			ctx := testutil.Context(t, testutil.WaitSuperLong)

			inv, conf := newCLI(t, "provisionerd", "start", "--psk=provisionersftw", "--name=waits",
				"--job-type", "foundation_build", "--cache-dir", t.TempDir())
			coderdURL := client.URL.String()
			// cutCoderd puts coderd out of the reach of the daemon.
			cutCoderd := func() {}
			if tc.thirdSignal {
				// The daemon reaches coderd through a proxy. The context
				// of its requests ends the connections that are open.
				var reachable context.Context
				reachable, cutCoderd = context.WithCancel(context.Background())
				proxy := httptest.NewUnstartedServer(httputil.NewSingleHostReverseProxy(client.URL))
				proxy.Config.BaseContext = func(net.Listener) context.Context { return reachable }
				proxy.Start()
				t.Cleanup(proxy.Close)
				t.Cleanup(cutCoderd)
				coderdURL = proxy.URL
			}
			err := conf.URL().Write(coderdURL)
			require.NoError(t, err)
			// The command registers the stop signals with the interrupt
			// only after its first signal: they are then the second one.
			// It registers them once more when the delivery of the result
			// begins: they are then the third one.
			interrupt := make(chan context.CancelFunc, 1)
			secondSignal := make(chan context.CancelFunc, 4)
			inv = inv.WithTestSignalNotifyContext(t, func(parent context.Context, signals ...os.Signal) (context.Context, context.CancelFunc) {
				signalCtx, signal := context.WithCancel(parent)
				switch {
				case reflect.DeepEqual(agplcli.InterruptSignals, signals):
					interrupt <- signal
				case reflect.DeepEqual(agplcli.StopSignals, signals):
					secondSignal <- signal
				}
				return signalCtx, signal
			})
			stdout := expecter.NewAttachedToInvocation(t, inv)
			commandErr := make(chan error, 1)
			go func() {
				commandErr <- inv.WithContext(ctx).Run()
			}()

			// The command of the second resource runs for as long as the
			// file hold exists.
			started := filepath.Join(t.TempDir(), "started")
			hold := filepath.Join(t.TempDir(), "hold")
			require.NoError(t, os.WriteFile(hold, nil, 0o600))
			t.Cleanup(func() { _ = os.Remove(hold) })
			foundation, err := admin.CreateFoundation(ctx, owner.OrganizationID, codersdk.CreateFoundationRequest{Name: "network"})
			require.NoError(t, err)
			// Terraform's range gives at most 1024 values.
			const paddingParts = 1024
			file, err := admin.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(t, map[string]string{
				"main.tf": fmt.Sprintf(`
resource "terraform_data" "network" {
  input = "10.0.0.0/16"
}

resource "terraform_data" "padding" {
  input = join("", [for i in range(%d) : %q])
}

resource "terraform_data" "slow" {
  depends_on = [terraform_data.network, terraform_data.padding]

  provisioner "local-exec" {
    command = "touch '%s'; while [ -e '%s' ]; do sleep 0.1; done"
  }
}
`, paddingParts, strings.Repeat("x", overFourMiB/paddingParts), started, hold),
			})))
			require.NoError(t, err)
			_, err = admin.CreateFoundationVersion(ctx, owner.OrganizationID, foundation.Name, codersdk.CreateFoundationVersionRequest{FileID: file.ID})
			require.NoError(t, err)
			// completed waits for the job of the build to complete, and
			// returns the build as it reads then.
			completed := func(build codersdk.FoundationBuild) codersdk.FoundationBuild {
				t.Helper()
				buildID := build.ID.String()
				testutil.Eventually(ctx, t, func(ctx context.Context) bool {
					build, err = admin.FoundationBuild(ctx, owner.OrganizationID, foundation.Name, buildID)
					return assert.NoError(t, err) && build.Job.CompletedAt != nil
				}, testutil.IntervalFast)
				return build
			}
			plan, err := admin.CreateFoundationPlan(ctx, owner.OrganizationID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
			require.NoError(t, err)
			plan = completed(plan)
			require.Equal(t, codersdk.ProvisionerJobSucceeded, plan.Job.Status, plan.Job.Error)
			apply, err := admin.CreateFoundationApply(ctx, owner.OrganizationID, foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
			require.NoError(t, err)
			testutil.Eventually(ctx, t, func(context.Context) bool {
				_, err := os.Stat(started)
				return err == nil
			}, testutil.IntervalFast)

			testutil.TryReceive(ctx, t, interrupt)()
			// The daemon says which build it waits for, on its output
			// and in its log.
			stdout.ExpectMatch(ctx, fmt.Sprintf("Waiting for the apply of foundation %q (build %s) to finish. A further stop signal ends the wait and kills Terraform: the state that Terraform wrote is then saved only if coderd takes the result.", foundation.Name, apply.ID))
			stdout.ExpectRegexMatch(ctx, "waiting for a foundation build to finish, a further stop signal ends the wait.*foundation_build_id="+apply.ID.String())
			// cut is when coderd was put out of the reach of the daemon.
			var cut time.Time
			if tc.thirdSignal {
				cutCoderd()
				cut = time.Now()
				// The daemon has lost its connection, and its dials fail.
				stdout.ExpectMatch(ctx, "coderd client failed to dial")
			}
			if tc.secondSignal {
				testutil.TryReceive(ctx, t, secondSignal)()
				stdout.ExpectMatch(ctx, fmt.Sprintf("Ending the wait for the apply of foundation %q (build %s): Terraform is killed", foundation.Name, apply.ID))
			} else {
				// The Apply runs on: its job gets two more heartbeats
				// after the interrupt, and has not ended by then.
				heartbeats := 0
				var last time.Time
				testutil.Eventually(ctx, t, func(ctx context.Context) bool {
					apply, err = admin.FoundationBuild(ctx, owner.OrganizationID, foundation.Name, apply.ID.String())
					if !assert.NoError(t, err) || apply.LastHeartbeatAt == nil {
						return false
					}
					if apply.LastHeartbeatAt.After(last) {
						last = *apply.LastHeartbeatAt
						heartbeats++
					}
					return heartbeats > 2
				}, testutil.IntervalFast)
				require.Nil(t, apply.Job.CompletedAt, apply.Job.Error)
				require.NoError(t, os.Remove(hold))
			}
			if tc.thirdSignal {
				// The daemon closes with the result of the killed Apply,
				// which cannot reach coderd. The third signal, which the
				// command registers when the delivery begins, ends the
				// delivery once it has had its minimum, and the command
				// returns the error that names the build.
				testutil.TryReceive(ctx, t, secondSignal)()
				var notDelivered provisionerd.ResultNotDeliveredError
				require.ErrorAs(t, testutil.TryReceive(ctx, t, commandErr), &notDelivered)
				require.Equal(t, apply.ID.String(), notDelivered.Job.FoundationBuildID)
				// The delivery, which began after the cut, did not last its
				// time.
				require.Less(t, time.Since(cut), provisionerd.DefaultResultDeliveryTimeout)
				return
			}
			require.NoError(t, testutil.TryReceive(ctx, t, commandErr))

			// coderd has the result of the Apply when the command returns.
			apply, err = admin.FoundationBuild(ctx, owner.OrganizationID, foundation.Name, apply.ID.String())
			require.NoError(t, err)
			require.NotNil(t, apply.Job.CompletedAt)
			require.True(t, apply.HasState)
			state, stateBuildID, err := admin.FoundationState(ctx, owner.OrganizationID, foundation.Name)
			require.NoError(t, err)
			require.Equal(t, apply.ID, stateBuildID)
			require.Greater(t, len(state), overFourMiB)
			foundation, err = admin.Foundation(ctx, owner.OrganizationID, foundation.Name)
			require.NoError(t, err)
			if tc.secondSignal {
				// Terraform was killed while it created the second resource.
				require.Equal(t, codersdk.ProvisionerJobFailed, apply.Job.Status)
				require.Equal(t, codersdk.TerraformKilled, apply.Job.ErrorCode)
				require.Equal(t, codersdk.FoundationStatusFailed, foundation.Status)
			} else {
				require.Equal(t, codersdk.ProvisionerJobSucceeded, apply.Job.Status, apply.Job.Error)
				require.Equal(t, codersdk.FoundationStatusApplied, foundation.Status)
			}
		})
	}
}

// The daemon cancels a workspace build that it runs when it gets an
// interrupt. At another stop signal it waits for the build, and a second
// stop signal changes nothing: no foundation Apply or Destroy runs.
func TestProvisionerDaemon_StopWithWorkspaceBuild(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("The command of the resource is a POSIX shell command.")
	}

	for _, tc := range []struct {
		name string
		// first are the signals of the first stop signal.
		first []os.Signal
		// secondSignal sends a second stop signal, and then has the build
		// finish.
		secondSignal bool
		status       codersdk.ProvisionerJobStatus
	}{
		{name: "InterruptCancels", first: agplcli.InterruptSignals, status: codersdk.ProvisionerJobFailed},
		{name: "SecondSignalChangesNothing", first: agplcli.StopSignalsNoInterrupt, secondSignal: true, status: codersdk.ProvisionerJobSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			client, owner := coderdenttest.New(t, &coderdenttest.Options{
				ProvisionerDaemonPSK: "provisionersftw",
				LicenseOptions: &coderdenttest.LicenseOptions{
					Features: license.Features{
						codersdk.FeatureExternalProvisionerDaemons: 1,
					},
				},
			})
			templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))
			ctx := testutil.Context(t, testutil.WaitSuperLong)

			inv, conf := newCLI(t, "provisionerd", "start", "--psk=provisionersftw", "--name=stops", "--cache-dir", t.TempDir())
			err := conf.URL().Write(client.URL.String())
			require.NoError(t, err)
			// The daemon registers the stop signals with the interrupt
			// only after its first signal: they are then the second one.
			firstSignal := make(chan context.CancelFunc, 1)
			secondSignal := make(chan context.CancelFunc, 4)
			inv = inv.WithTestSignalNotifyContext(t, func(parent context.Context, signals ...os.Signal) (context.Context, context.CancelFunc) {
				signalCtx, signal := context.WithCancel(parent)
				switch {
				case reflect.DeepEqual(tc.first, signals):
					firstSignal <- signal
				case reflect.DeepEqual(agplcli.StopSignals, signals):
					secondSignal <- signal
				}
				return signalCtx, signal
			})
			commandErr := make(chan error, 1)
			go func() {
				commandErr <- inv.WithContext(ctx).Run()
			}()

			// The command of the resource runs when a workspace starts,
			// for as long as the file hold exists. It answers the file
			// ping with the file pong.
			dir := t.TempDir()
			started, hold, ping, pong := filepath.Join(dir, "started"), filepath.Join(dir, "hold"), filepath.Join(dir, "ping"), filepath.Join(dir, "pong")
			require.NoError(t, os.WriteFile(hold, nil, 0o600))
			t.Cleanup(func() { _ = os.Remove(hold) })
			file, err := templateAdmin.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(t, map[string]string{
				"main.tf": fmt.Sprintf(`
resource "terraform_data" "slow" {
  provisioner "local-exec" {
    command = "touch '%s'; while [ -e '%s' ]; do if [ -e '%s' ]; then touch '%s'; fi; sleep 0.1; done"
  }
}
`, started, hold, ping, pong),
			})))
			require.NoError(t, err)
			version, err := templateAdmin.CreateTemplateVersion(ctx, owner.OrganizationID, codersdk.CreateTemplateVersionRequest{
				Name:          testutil.GetRandomName(t),
				FileID:        file.ID,
				StorageMethod: codersdk.ProvisionerStorageMethodFile,
				Provisioner:   codersdk.ProvisionerTypeTerraform,
			})
			require.NoError(t, err)
			coderdtest.AwaitTemplateVersionJobCompletedWithTimeout(t, templateAdmin, version.ID, testutil.WaitSuperLong)
			template := coderdtest.CreateTemplate(t, templateAdmin, owner.OrganizationID, version.ID)
			workspace := coderdtest.CreateWorkspace(t, templateAdmin, template.ID)
			exists := func(path string) func(context.Context) bool {
				return func(context.Context) bool {
					_, err := os.Stat(path)
					return err == nil
				}
			}
			testutil.Eventually(ctx, t, exists(started), testutil.IntervalFast)

			testutil.TryReceive(ctx, t, firstSignal)()
			if tc.secondSignal {
				testutil.TryReceive(ctx, t, secondSignal)()
				// The build runs on after the second signal.
				require.NoError(t, os.WriteFile(ping, nil, 0o600))
				testutil.Eventually(ctx, t, exists(pong), testutil.IntervalFast)
				require.NoError(t, os.Remove(hold))
			}
			require.NoError(t, testutil.TryReceive(ctx, t, commandErr))

			build, err := templateAdmin.WorkspaceBuild(ctx, workspace.LatestBuild.ID)
			require.NoError(t, err)
			require.Equal(t, tc.status, build.Job.Status, build.Job.Error)
		})
	}
}

//nolint:paralleltest,tparallel // Test uses a static port.
func TestProvisionerDaemon_PrometheusEnabled(t *testing.T) {
	// Ephemeral ports have a tendency to conflict and fail with `bind: address already in use` error.
	// This workaround forces a static port for Prometheus that hopefully won't be used by other tests.
	prometheusPort := 32001

	// Configure CLI client
	client, admin := coderdenttest.New(t, &coderdenttest.Options{
		ProvisionerDaemonPSK: "provisionersftw",
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureExternalProvisionerDaemons: 1,
			},
		},
	})
	anotherClient, _ := coderdtest.CreateAnotherUser(t, client, admin.OrganizationID, rbac.RoleTemplateAdmin())
	inv, conf := newCLI(t, "provisionerd", "start", "--name", "daemon-with-prometheus", "--prometheus-enable", "--prometheus-address", fmt.Sprintf("127.0.0.1:%d", prometheusPort))
	clitest.SetupConfig(t, anotherClient, conf)
	stdout := expecter.NewAttachedToInvocation(t, inv)
	ctx, cancel := context.WithTimeout(inv.Context(), testutil.WaitLong)
	defer cancel()

	// Start "provisionerd" command
	clitest.Start(t, inv)
	stdout.ExpectMatch(ctx, "starting provisioner daemon")

	var daemons []codersdk.ProvisionerDaemon
	var err error
	require.Eventually(t, func() bool {
		daemons, err = client.ProvisionerDaemons(ctx)
		if err != nil {
			return false
		}
		return len(daemons) == 1
	}, testutil.WaitLong, testutil.IntervalSlow)
	require.Equal(t, "daemon-with-prometheus", daemons[0].Name)

	// Fetch metrics from Prometheus endpoint
	var req *http.Request
	var res *http.Response
	httpClient := &http.Client{}
	require.Eventually(t, func() bool {
		req, err = http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d", prometheusPort), nil)
		if err != nil {
			t.Logf("unable to create new HTTP request: %s", err.Error())
			return false
		}

		// nolint:bodyclose
		res, err = httpClient.Do(req)
		if err != nil {
			t.Logf("unable to call Prometheus endpoint: %s", err.Error())
			return false
		}
		return true
	}, testutil.WaitShort, testutil.IntervalMedium)
	defer res.Body.Close()

	// Scan for metric patterns
	scanner := bufio.NewScanner(res.Body)
	hasOneDaemon := false
	hasGoStats := false
	hasPromHTTP := false
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "coderd_provisionerd_num_daemons 1") {
			hasOneDaemon = true
			continue
		}
		if strings.HasPrefix(scanner.Text(), "go_goroutines") {
			hasGoStats = true
			continue
		}
		if strings.HasPrefix(scanner.Text(), "promhttp_metric_handler_requests_total") {
			hasPromHTTP = true
			continue
		}
		t.Logf("scanned %s", scanner.Text())
	}
	require.NoError(t, scanner.Err())

	// Verify patterns
	require.True(t, hasOneDaemon, "should be one daemon running")
	require.True(t, hasGoStats, "Go stats are missing")
	require.True(t, hasPromHTTP, "Prometheus HTTP metrics are missing")
}
