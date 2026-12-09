package coderd_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/testutil"
)

func TestAutobuildReplicaCoordinator(t *testing.T) {
	t.Parallel()

	owners := make([]uuid.UUID, 200)
	for i := range owners {
		owners[i] = uuid.New()
	}
	ownerFilter := func(api *coderd.API) func(uuid.UUID) bool {
		return (*api.AGPL.AutobuildReplicaCoordinator.Load()).WorkspaceOwnerFilter()
	}

	t.Run("SingleReplicaOwnsEveryone", func(t *testing.T) {
		t.Parallel()
		_, _, api, _ := coderdenttest.NewWithAPI(t, &coderdenttest.Options{
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{
					codersdk.FeatureHighAvailability: 1,
				},
			},
		})
		owns := ownerFilter(api)
		for _, owner := range owners {
			if !owns(owner) {
				t.Fatalf("single replica does not own %s", owner)
			}
		}
	})

	t.Run("QuotaBuildInFlightLimit", func(t *testing.T) {
		t.Parallel()
		limit := func(features license.Features) int {
			_, _, api, _ := coderdenttest.NewWithAPI(t, &coderdenttest.Options{
				LicenseOptions: &coderdenttest.LicenseOptions{Features: features},
			})
			return (*api.AGPL.AutobuildReplicaCoordinator.Load()).QuotaBuildInFlightLimit()
		}
		// Quotas are enforced with template RBAC.
		if got := limit(license.Features{codersdk.FeatureTemplateRBAC: 1}); got != 10 {
			t.Fatalf("expected limit 10 with template RBAC, got %d", got)
		}
		if got := limit(license.Features{codersdk.FeatureHighAvailability: 1}); got != 0 {
			t.Fatalf("expected no limit without template RBAC, got %d", got)
		}
	})

	t.Run("ReplicasSplitOwners", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		licenseOptions := &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureHighAvailability: 1,
			},
		}
		_, _, firstAPI, _ := coderdenttest.NewWithAPI(t, &coderdenttest.Options{
			Options:                   &coderdtest.Options{Database: db, Pubsub: ps},
			LicenseOptions:            licenseOptions,
			ReplicaSyncUpdateInterval: testutil.IntervalFast,
		})
		_, _, secondAPI, _ := coderdenttest.NewWithAPI(t, &coderdenttest.Options{
			Options:                   &coderdtest.Options{Database: db, Pubsub: ps},
			DontAddFirstUser:          true,
			DontAddLicense:            true,
			ReplicaSyncUpdateInterval: testutil.IntervalFast,
		})

		// Each replica owns everyone until it sees the other, so wait until
		// every owner has exactly one replica.
		testutil.Eventually(ctx, t, func(context.Context) bool {
			ownsFirst, ownsSecond := ownerFilter(firstAPI), ownerFilter(secondAPI)
			for _, owner := range owners {
				if ownsFirst(owner) == ownsSecond(owner) {
					return false
				}
			}
			return true
		}, testutil.IntervalFast)

		// Both replicas take a share of the owners.
		ownsFirst := ownerFilter(firstAPI)
		var first int
		for _, owner := range owners {
			if ownsFirst(owner) {
				first++
			}
		}
		if first == 0 || first == len(owners) {
			t.Fatalf("expected both replicas to own some of %d owners, first owns %d", len(owners), first)
		}
	})
}
