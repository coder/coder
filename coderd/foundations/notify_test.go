package foundations_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestNotifyBuildFailed(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	// user inserts a user who is a member of each of the organizations with
	// the given organization roles.
	user := func(seed database.User, orgIDs []uuid.UUID, orgRoles ...string) database.User {
		t.Helper()
		created := dbgen.User(t, f.seedDB, database.User{RBACRoles: seed.RBACRoles})
		for _, orgID := range orgIDs {
			dbgen.OrganizationMember(t, f.seedDB, database.OrganizationMember{
				UserID:         created.ID,
				OrganizationID: orgID,
				Roles:          orgRoles,
			})
		}
		if seed.Deleted {
			require.NoError(t, f.seedDB.UpdateUserDeletedByID(testutil.Context(t, testutil.WaitShort), created.ID))
		}
		return created
	}
	inOrg := []uuid.UUID{f.org.ID}
	otherOrg := dbgen.Organization(t, f.seedDB, database.Organization{})

	initiator := user(database.User{}, inOrg)
	siteAdmin := user(database.User{RBACRoles: []string{codersdk.RoleTemplateAdmin}}, inOrg)
	orgAdmin := user(database.User{}, inOrg, codersdk.RoleOrganizationTemplateAdmin)
	// None of these is a recipient.
	user(database.User{RBACRoles: []string{codersdk.RoleTemplateAdmin}}, []uuid.UUID{otherOrg.ID})
	user(database.User{}, []uuid.UUID{otherOrg.ID}, codersdk.RoleOrganizationTemplateAdmin)
	user(database.User{RBACRoles: []string{codersdk.RoleOwner}}, inOrg)
	user(database.User{}, inOrg, codersdk.RoleOrganizationAdmin)
	user(database.User{}, inOrg)
	user(database.User{RBACRoles: []string{codersdk.RoleTemplateAdmin}, Deleted: true}, inOrg)
	// leaver initiated builds and is not a member of the organization.
	leaver := user(database.User{}, nil)

	// build inserts a build of a new foundation of the organization that the
	// user initiated.
	build := func(action database.FoundationBuildAction, initiator database.User) (database.Foundation, database.FoundationBuild) {
		t.Helper()
		tf := f.foundation(t, database.Foundation{})
		job := dbgen.ProvisionerJob(t, f.seedDB, nil, database.ProvisionerJob{
			OrganizationID: f.org.ID,
			InitiatorID:    initiator.ID,
			Type:           database.ProvisionerJobTypeFoundationBuild,
		})
		return tf.Foundation, dbgen.FoundationBuild(t, f.seedDB, database.FoundationBuildTable{
			FoundationID:        tf.ID,
			FoundationVersionID: tf.version.ID,
			Action:              action,
			InitiatorID:         initiator.ID,
			JobID:               job.ID,
		})
	}
	// requireSent requires one message about the build for each recipient,
	// with the labels of the build and the status.
	requireSent := func(t *testing.T, enqueuer *notificationstest.FakeEnqueuer, foundation database.Foundation, build database.FoundationBuild, action, status string, initiator database.User, recipients ...database.User) {
		t.Helper()
		sent := enqueuer.Sent()
		want := make([]uuid.UUID, 0, len(recipients))
		for _, recipient := range recipients {
			want = append(want, recipient.ID)
		}
		got := make([]uuid.UUID, 0, len(sent))
		for _, notification := range sent {
			got = append(got, notification.UserID)
			require.Equal(t, notifications.TemplateFoundationBuildFailed, notification.TemplateID)
			require.Equal(t, map[string]string{
				"foundation":   foundation.Name,
				"organization": f.org.Name,
				"action":       action,
				"build_number": strconv.Itoa(int(build.BuildNumber)),
				"initiator":    initiator.Username,
				"status":       status,
			}, notification.Labels)
			require.Nil(t, notification.Data)
			require.Equal(t, "foundations", notification.CreatedBy)
			require.Equal(t, []uuid.UUID{foundation.ID, build.ID}, notification.Targets)
		}
		require.ElementsMatch(t, want, got)
	}

	t.Run("Recipients", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		enqueuer := notificationstest.NewFakeEnqueuer()

		foundation, apply := build(database.FoundationBuildActionApply, initiator)
		foundations.NotifyBuildFailed(ctx, testutil.Logger(t), f.db, enqueuer, foundation, apply, foundations.BuildFailed)
		requireSent(t, enqueuer, foundation, apply, "Apply", "failed", initiator, initiator, siteAdmin, orgAdmin)
	})

	t.Run("CanceledDestroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		enqueuer := notificationstest.NewFakeEnqueuer()

		foundation, destroy := build(database.FoundationBuildActionDestroy, initiator)
		foundations.NotifyBuildFailed(ctx, testutil.Logger(t), f.db, enqueuer, foundation, destroy, foundations.BuildCanceled)
		requireSent(t, enqueuer, foundation, destroy, "Destroy", "canceled", initiator, initiator, siteAdmin, orgAdmin)
	})

	t.Run("InitiatorWhoIsATemplateAdmin", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		enqueuer := notificationstest.NewFakeEnqueuer()

		foundation, apply := build(database.FoundationBuildActionApply, orgAdmin)
		foundations.NotifyBuildFailed(ctx, testutil.Logger(t), f.db, enqueuer, foundation, apply, foundations.BuildFailed)
		requireSent(t, enqueuer, foundation, apply, "Apply", "failed", orgAdmin, siteAdmin, orgAdmin)
	})

	t.Run("InitiatorWhoLeftTheOrganization", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		enqueuer := notificationstest.NewFakeEnqueuer()

		foundation, apply := build(database.FoundationBuildActionApply, leaver)
		foundations.NotifyBuildFailed(ctx, testutil.Logger(t), f.db, enqueuer, foundation, apply, foundations.BuildFailed)
		requireSent(t, enqueuer, foundation, apply, "Apply", "failed", leaver, siteAdmin, orgAdmin)
	})

	// The end that calls it may have committed as its request or stream
	// went away.
	t.Run("CanceledContext", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitShort))
		cancel()
		enqueuer := notificationstest.NewFakeEnqueuer()

		foundation, apply := build(database.FoundationBuildActionApply, initiator)
		foundations.NotifyBuildFailed(ctx, testutil.Logger(t), f.db, enqueuer, foundation, apply, foundations.BuildFailed)
		requireSent(t, enqueuer, foundation, apply, "Apply", "failed", initiator, initiator, siteAdmin, orgAdmin)
	})

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		enqueuer := notificationstest.NewFakeEnqueuer()

		foundation, plan := build(database.FoundationBuildActionPlan, initiator)
		foundations.NotifyBuildFailed(ctx, testutil.Logger(t), f.db, enqueuer, foundation, plan, foundations.BuildFailed)
		require.Empty(t, enqueuer.Sent())
	})
}
