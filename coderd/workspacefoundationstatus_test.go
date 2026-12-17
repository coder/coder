package coderd_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// summaryReadsStore records the foundation IDs that each call of
// GetFoundationSummariesByIDs names.
type summaryReadsStore struct {
	database.Store
	// log is shared by the copies that InTx makes.
	log *summaryReadLog
}

type summaryReadLog struct {
	mu    sync.Mutex
	calls [][]uuid.UUID
}

func newSummaryReadsStore(db database.Store) *summaryReadsStore {
	return &summaryReadsStore{Store: db, log: &summaryReadLog{}}
}

func (s *summaryReadsStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&summaryReadsStore{Store: tx, log: s.log})
	}, opts)
}

func (s *summaryReadsStore) GetFoundationSummariesByIDs(ctx context.Context, ids []uuid.UUID) ([]database.GetFoundationSummariesByIDsRow, error) {
	s.log.mu.Lock()
	s.log.calls = append(s.log.calls, slices.Clone(ids))
	s.log.mu.Unlock()
	return s.Store.GetFoundationSummariesByIDs(ctx, ids)
}

// calls returns the foundation IDs of each call so far, in order.
func (s *summaryReadsStore) calls() [][]uuid.UUID {
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	return slices.Clone(s.log.calls)
}

// failingSummariesStore fails every call of GetFoundationSummariesByIDs.
type failingSummariesStore struct {
	database.Store
}

func (s failingSummariesStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(failingSummariesStore{Store: tx})
	}, opts)
}

func (failingSummariesStore) GetFoundationSummariesByIDs(context.Context, []uuid.UUID) ([]database.GetFoundationSummariesByIDsRow, error) {
	return nil, xerrors.New("summaries unavailable")
}

// statusFoundation inserts a foundation of the organization with one version,
// and builds of that version that give the foundation the status.
func statusFoundation(t *testing.T, db database.Store, orgID, userID uuid.UUID, status codersdk.FoundationStatus) database.Foundation {
	t.Helper()
	foundation := dbgen.Foundation(t, db, database.Foundation{
		OrganizationID: orgID,
		CreatedBy:      userID,
		Provisioner:    database.ProvisionerTypeTerraform,
	})
	file := dbgen.File(t, db, database.File{CreatedBy: userID, Hash: uuid.NewString()})
	version := dbgen.FoundationVersion(t, db, database.FoundationVersion{
		FoundationID: foundation.ID,
		FileID:       file.ID,
		CreatedBy:    userID,
	})
	build := func(action database.FoundationBuildAction, job database.ProvisionerJob) {
		job.OrganizationID = orgID
		job.InitiatorID = userID
		job.Type = database.ProvisionerJobTypeFoundationBuild
		dbgen.FoundationBuild(t, db, database.FoundationBuildTable{
			FoundationID:        foundation.ID,
			OrganizationID:      orgID,
			FoundationVersionID: version.ID,
			Action:              action,
			InitiatorID:         userID,
			JobID:               dbgen.ProvisionerJob(t, db, nil, job).ID,
		})
	}
	switch status {
	case codersdk.FoundationStatusNeverApplied:
	case codersdk.FoundationStatusApplied:
		build(database.FoundationBuildActionApply, succeededFoundationJob(0))
	case codersdk.FoundationStatusFailed:
		build(database.FoundationBuildActionApply, failedFoundationJob(0))
	case codersdk.FoundationStatusDestroyed:
		build(database.FoundationBuildActionApply, succeededFoundationJob(0))
		build(database.FoundationBuildActionDestroy, succeededFoundationJob(2))
	default:
		require.FailNow(t, "no seed for the status", "status %q", status)
	}
	return foundation
}

// usableTemplate inserts a template that the organization's members can use,
// with an active version whose import succeeded. It attaches the template to
// the foundation unless foundationID is uuid.Nil.
func usableTemplate(t *testing.T, db database.Store, orgID, userID, foundationID uuid.UUID) database.Template {
	t.Helper()
	versionID := uuid.New()
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:          orgID,
		CreatedBy:               userID,
		ActiveVersionID:         versionID,
		UseClassicParameterFlow: true,
	})
	dbfake.TemplateVersion(t, db).Seed(database.TemplateVersion{
		ID:             versionID,
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
		OrganizationID: orgID,
		CreatedBy:      userID,
	}).Do()
	if foundationID != uuid.Nil {
		attached, err := db.UpdateTemplateFoundationIDByID(context.Background(), database.UpdateTemplateFoundationIDByIDParams{
			FoundationID:        uuid.NullUUID{UUID: foundationID, Valid: true},
			UpdatedAt:           dbtime.Now(),
			ID:                  template.ID,
			CurrentFoundationID: uuid.NullUUID{},
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, attached)
	}
	return template
}

// ownedWorkspace gives the user a workspace of the template with one build.
func ownedWorkspace(t *testing.T, db database.Store, template database.Template, ownerID uuid.UUID) database.WorkspaceTable {
	t.Helper()
	return dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID:        ownerID,
		OrganizationID: template.OrganizationID,
		TemplateID:     template.ID,
	}).Do().Workspace
}

// TestWorkspaceTemplateFoundationStatus holds the status of the foundation of
// a workspace's template, as a workspace's owner with no permission on
// foundations gets it.
func TestWorkspaceTemplateFoundationStatus(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	noPermissions := database.CustomRolePermissions{}

	t.Run("EachStatus", func(t *testing.T) {
		t.Parallel()

		for _, status := range []codersdk.FoundationStatus{
			codersdk.FoundationStatusNeverApplied,
			codersdk.FoundationStatusApplied,
			codersdk.FoundationStatusFailed,
			codersdk.FoundationStatusDestroyed,
		} {
			t.Run(string(status), func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				member, memberID := ft.caller(t, noPermissions)
				foundation := statusFoundation(t, ft.db, ft.orgID, ft.userID, status)
				workspace := ownedWorkspace(t, ft.db, usableTemplate(t, ft.db, ft.orgID, ft.userID, foundation.ID), memberID)

				got, err := member.Workspace(ctx, workspace.ID)
				require.NoError(t, err)
				require.Equal(t, status, got.TemplateFoundationStatus, "one workspace")

				list, err := member.Workspaces(ctx, codersdk.WorkspaceFilter{})
				require.NoError(t, err)
				require.Len(t, list.Workspaces, 1)
				require.Equal(t, status, list.Workspaces[0].TemplateFoundationStatus, "the list")

				byName, err := member.WorkspaceByOwnerAndName(ctx, codersdk.Me, workspace.Name)
				require.NoError(t, err)
				require.Equal(t, status, byName.TemplateFoundationStatus, "by owner and name")

				events, err := member.WatchWorkspace(ctx, workspace.ID)
				require.NoError(t, err)
				first := testutil.RequireReceive(ctx, t, events)
				require.Equal(t, status, first.TemplateFoundationStatus, "the first watch event")

				res, err := member.Request(ctx, http.MethodPut, fmt.Sprintf("/api/v2/workspaces/%s/dormant", workspace.ID), codersdk.UpdateWorkspaceDormancy{Dormant: true})
				require.NoError(t, err)
				defer res.Body.Close()
				require.Equal(t, http.StatusOK, res.StatusCode)
				var dormant codersdk.Workspace
				require.NoError(t, codersdk.ReadBodyAsJSON(res, &dormant))
				require.Equal(t, status, dormant.TemplateFoundationStatus, "the dormancy update")
			})
		}
	})

	t.Run("NoFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		member, memberID := ft.caller(t, noPermissions)
		workspace := ownedWorkspace(t, ft.db, usableTemplate(t, ft.db, ft.orgID, ft.userID, uuid.Nil), memberID)

		got, err := member.Workspace(ctx, workspace.ID)
		require.NoError(t, err)
		require.Empty(t, got.TemplateFoundationStatus)
	})

	t.Run("CreateResponse", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		member, _ := ft.caller(t, noPermissions)
		foundation := statusFoundation(t, ft.db, ft.orgID, ft.userID, codersdk.FoundationStatusFailed)
		template := usableTemplate(t, ft.db, ft.orgID, ft.userID, foundation.ID)

		created, err := member.CreateUserWorkspace(ctx, codersdk.Me, codersdk.CreateWorkspaceRequest{
			TemplateID: template.ID,
			Name:       testutil.GetRandomNameHyphenated(t),
		})
		require.NoError(t, err)
		require.Empty(t, created.TemplateFoundationStatus, "the create response")

		got, err := member.Workspace(ctx, created.ID)
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationStatusFailed, got.TemplateFoundationStatus, "the workspace read again")
	})
}

// TestWorkspaceTemplateFoundationStatusReadFails holds that a failed read of
// the summaries leaves the status absent and the workspace routes answering.
func TestWorkspaceTemplateFoundationStatusReadFails(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTestWithStore(t, func(db database.Store) database.Store {
		return failingSummariesStore{Store: db}
	})
	ctx := testutil.Context(t, testutil.WaitLong)

	member, memberID := ft.caller(t, database.CustomRolePermissions{})
	foundation := statusFoundation(t, ft.db, ft.orgID, ft.userID, codersdk.FoundationStatusFailed)
	workspace := ownedWorkspace(t, ft.db, usableTemplate(t, ft.db, ft.orgID, ft.userID, foundation.ID), memberID)

	got, err := member.Workspace(ctx, workspace.ID)
	require.NoError(t, err)
	require.Empty(t, got.TemplateFoundationStatus, "one workspace")

	list, err := member.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	require.Len(t, list.Workspaces, 1)
	require.Empty(t, list.Workspaces[0].TemplateFoundationStatus, "the list")
}

// TestWorkspaceTemplateFoundationStatusReads holds that a list of workspaces
// reads the summaries of its templates' foundations at once, and not when no
// template has a foundation.
func TestWorkspaceTemplateFoundationStatusReads(t *testing.T) {
	t.Parallel()

	var store *summaryReadsStore
	ft := newFoundationsTestWithStore(t, func(db database.Store) database.Store {
		store = newSummaryReadsStore(db)
		return store
	})
	ctx := testutil.Context(t, testutil.WaitLong)
	noPermissions := database.CustomRolePermissions{}

	// Two workspaces of a template of each of two foundations.
	member, memberID := ft.caller(t, noPermissions)
	applied := statusFoundation(t, ft.db, ft.orgID, ft.userID, codersdk.FoundationStatusApplied)
	failed := statusFoundation(t, ft.db, ft.orgID, ft.userID, codersdk.FoundationStatusFailed)
	want := map[uuid.UUID]codersdk.FoundationStatus{}
	for foundationID, status := range map[uuid.UUID]codersdk.FoundationStatus{
		applied.ID: codersdk.FoundationStatusApplied,
		failed.ID:  codersdk.FoundationStatusFailed,
	} {
		template := usableTemplate(t, ft.db, ft.orgID, ft.userID, foundationID)
		for range 2 {
			want[ownedWorkspace(t, ft.db, template, memberID).ID] = status
		}
	}

	before := len(store.calls())
	list, err := member.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	got := map[uuid.UUID]codersdk.FoundationStatus{}
	for _, workspace := range list.Workspaces {
		got[workspace.ID] = workspace.TemplateFoundationStatus
	}
	require.Equal(t, want, got)
	calls := store.calls()[before:]
	require.Len(t, calls, 1, "one summary read for the list")
	require.ElementsMatch(t, []uuid.UUID{applied.ID, failed.ID}, calls[0])

	// Workspaces of templates with no foundation.
	other, otherID := ft.caller(t, noPermissions)
	ownedWorkspace(t, ft.db, usableTemplate(t, ft.db, ft.orgID, ft.userID, uuid.Nil), otherID)
	ownedWorkspace(t, ft.db, usableTemplate(t, ft.db, ft.orgID, ft.userID, uuid.Nil), otherID)

	before = len(store.calls())
	list, err = other.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	require.Len(t, list.Workspaces, 2)
	require.Len(t, store.calls(), before, "no summary read without a foundation")
}

// TestWorkspaceTemplateFoundationStatusExperimentOff holds that the status is
// absent and no summary is read while the foundations experiment is off.
func TestWorkspaceTemplateFoundationStatusExperimentOff(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	store := newSummaryReadsStore(db)
	client := coderdtest.New(t, &coderdtest.Options{Database: store, Pubsub: ps})
	owner := coderdtest.CreateFirstUser(t, client)
	member, memberUser := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	ctx := testutil.Context(t, testutil.WaitLong)

	foundation := statusFoundation(t, db, owner.OrganizationID, owner.UserID, codersdk.FoundationStatusFailed)
	workspace := ownedWorkspace(t, db, usableTemplate(t, db, owner.OrganizationID, owner.UserID, foundation.ID), memberUser.ID)

	got, err := member.Workspace(ctx, workspace.ID)
	require.NoError(t, err)
	require.Empty(t, got.TemplateFoundationStatus, "one workspace")

	list, err := member.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	require.Len(t, list.Workspaces, 1)
	require.Empty(t, list.Workspaces[0].TemplateFoundationStatus, "the list")

	require.Empty(t, store.calls(), "no summary read")
}
