package coderd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// requireFoundationVersionsEqual compares versions as the API returns them.
// Times are compared as instants.
func requireFoundationVersionsEqual(t *testing.T, want, got []codersdk.FoundationVersion) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		require.True(t, want[i].CreatedAt.Equal(got[i].CreatedAt), "created_at of %q", want[i].Name)
		got[i].CreatedAt = want[i].CreatedAt
	}
	require.Equal(t, want, got)
}

func TestFoundationVersions(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	// Three versions that differ in every field the list shows, and a
	// version of another foundation.
	foundation := ft.foundation(t)
	pushedAt := dbtime.Now().Add(-time.Hour)
	var want []codersdk.FoundationVersion
	for i, seed := range []database.FoundationVersion{
		{Name: "first", Message: "The network.", CreatedBy: ft.userID},
		{Name: "second", Message: "", CreatedBy: ft.readerID},
		{Name: "third", Message: "A subnet\nfor each zone.", CreatedBy: ft.plannerID},
	} {
		seed.FoundationID = foundation.ID
		seed.FileID = dbgen.File(t, ft.db, database.File{CreatedBy: ft.userID, Hash: uuid.NewString()}).ID
		seed.CreatedAt = pushedAt.Add(time.Duration(i) * time.Minute)
		version := dbgen.FoundationVersion(t, ft.db, seed)
		// The list is newest first.
		want = append([]codersdk.FoundationVersion{{
			ID:            version.ID,
			FoundationID:  foundation.ID,
			VersionNumber: int32(i + 1), //nolint:gosec // Three versions.
			Name:          seed.Name,
			Message:       seed.Message,
			FileID:        seed.FileID,
			CreatedByID:   seed.CreatedBy,
			CreatedAt:     seed.CreatedAt,
		}}, want...)
	}
	third, second, first := want[0], want[1], want[2]
	other := ft.foundation(t)
	otherVersion := ft.version(t, other)

	t.Run("All", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The reader holds read and nothing else. The foundation is named
		// by its name and by its ID.
		for _, name := range []string{foundation.Name, foundation.ID.String()} {
			got, err := ft.reader.FoundationVersions(ctx, ft.orgID, name, codersdk.Pagination{})
			require.NoError(t, err)
			requireFoundationVersionsEqual(t, []codersdk.FoundationVersion{third, second, first}, got)
		}
	})

	t.Run("Pages", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		got, err := ft.reader.FoundationVersions(ctx, ft.orgID, foundation.Name, codersdk.Pagination{Limit: 2})
		require.NoError(t, err)
		requireFoundationVersionsEqual(t, []codersdk.FoundationVersion{third, second}, got)

		got, err = ft.reader.FoundationVersions(ctx, ft.orgID, foundation.Name, codersdk.Pagination{AfterID: second.ID})
		require.NoError(t, err)
		requireFoundationVersionsEqual(t, []codersdk.FoundationVersion{first}, got)

		// The next page as a client asks for it: a cursor and a limit.
		got, err = ft.reader.FoundationVersions(ctx, ft.orgID, foundation.Name, codersdk.Pagination{AfterID: third.ID, Limit: 1})
		require.NoError(t, err)
		requireFoundationVersionsEqual(t, []codersdk.FoundationVersion{second}, got)

		got, err = ft.reader.FoundationVersions(ctx, ft.orgID, foundation.Name, codersdk.Pagination{Offset: 1, Limit: 1})
		require.NoError(t, err)
		requireFoundationVersionsEqual(t, []codersdk.FoundationVersion{second}, got)
	})

	t.Run("AfterIDNotOfTheFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		for _, afterID := range []uuid.UUID{otherVersion.ID, uuid.New()} {
			_, err := ft.reader.FoundationVersions(ctx, ft.orgID, foundation.Name, codersdk.Pagination{AfterID: afterID})
			apiErr := requireStatus(t, err, http.StatusBadRequest)
			require.Contains(t, apiErr.Message, afterID.String())
		}
	})

	t.Run("NoVersion", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		got, err := ft.reader.FoundationVersions(ctx, ft.orgID, ft.foundation(t).Name, codersdk.Pagination{})
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Empty(t, got)
	})

	t.Run("NotAllowed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// None of these callers can read the foundation.
		for name, caller := range map[string]*codersdk.ExperimentalClient{
			"member":        ft.member,
			"creator":       ft.creator,
			"otherOrgAdmin": ft.otherOrgAdmin,
		} {
			_, err := caller.FoundationVersions(ctx, ft.orgID, foundation.ID.String(), codersdk.Pagination{})
			require.Error(t, err, name)
			requireStatus(t, err, http.StatusNotFound)
		}
	})
}

func TestFoundationVersion(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	// Two versions of one foundation, and a version of another whose name
	// the first foundation does not have.
	foundation := ft.foundation(t)
	first := dbgen.FoundationVersion(t, ft.db, database.FoundationVersion{
		FoundationID: foundation.ID,
		Name:         "first",
		Message:      "The network.",
		FileID:       dbgen.File(t, ft.db, database.File{CreatedBy: ft.userID, Hash: uuid.NewString()}).ID,
		CreatedBy:    ft.plannerID,
		CreatedAt:    dbtime.Now().Add(-time.Hour),
	})
	second := ft.version(t, foundation)
	other := ft.foundation(t)
	otherVersion := dbgen.FoundationVersion(t, ft.db, database.FoundationVersion{
		FoundationID: other.ID,
		Name:         "elsewhere",
		FileID:       dbgen.File(t, ft.db, database.File{CreatedBy: ft.userID, Hash: uuid.NewString()}).ID,
		CreatedBy:    ft.userID,
	})

	t.Run("ByNameAndByID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		want := codersdk.FoundationVersion{
			ID:            first.ID,
			FoundationID:  foundation.ID,
			VersionNumber: 1,
			Name:          "first",
			Message:       "The network.",
			FileID:        first.FileID,
			CreatedByID:   ft.plannerID,
			CreatedAt:     first.CreatedAt,
		}
		// The reader holds read and nothing else.
		for _, name := range []string{"first", first.ID.String()} {
			got, err := ft.reader.FoundationVersion(ctx, ft.orgID, foundation.Name, name)
			require.NoError(t, err)
			requireFoundationVersionsEqual(t, []codersdk.FoundationVersion{want}, []codersdk.FoundationVersion{got})
		}

		got, err := ft.reader.FoundationVersion(ctx, ft.orgID, foundation.ID.String(), second.Name)
		require.NoError(t, err)
		require.Equal(t, second.ID, got.ID)
		require.EqualValues(t, 2, got.VersionNumber)
	})

	t.Run("NotAVersionOfTheFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		for _, name := range []string{
			// A version of another foundation, by its ID and by its name.
			otherVersion.ID.String(),
			"elsewhere",
			// No version at all.
			uuid.NewString(),
			"nowhere",
		} {
			_, err := ft.reader.FoundationVersion(ctx, ft.orgID, foundation.Name, name)
			requireStatus(t, err, http.StatusNotFound)
		}

		// The other foundation has it.
		got, err := ft.reader.FoundationVersion(ctx, ft.orgID, other.Name, "elsewhere")
		require.NoError(t, err)
		require.Equal(t, otherVersion.ID, got.ID)
	})

	t.Run("NotAllowed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// None of these callers can read the foundation.
		for name, caller := range map[string]*codersdk.ExperimentalClient{
			"member":        ft.member,
			"creator":       ft.creator,
			"otherOrgAdmin": ft.otherOrgAdmin,
		} {
			_, err := caller.FoundationVersion(ctx, ft.orgID, foundation.ID.String(), first.ID.String())
			require.Error(t, err, name)
			requireStatus(t, err, http.StatusNotFound)
		}
	})
}
