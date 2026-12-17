package coderd_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations/foundationstest"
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

// foundationModule is the Terraform files of a version that declares no
// variable.
var foundationModule = map[string]string{
	"main.tf": `resource "null_resource" "network" {}` + "\n" + `output "subnet" { value = "10.0.0.0/24" }` + "\n",
}

// uploadFoundationFiles uploads the files as a tar archive, as the caller,
// and returns the ID of the file.
func uploadFoundationFiles(ctx context.Context, t *testing.T, caller *codersdk.ExperimentalClient, files map[string]string) uuid.UUID {
	t.Helper()
	uploaded, err := caller.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(t, files)))
	require.NoError(t, err)
	return uploaded.ID
}

func TestPostFoundationVersion(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	stored := func(ctx context.Context, t *testing.T, foundation database.Foundation) []database.FoundationVersion {
		t.Helper()
		versions, err := ft.db.GetFoundationVersionsByFoundationID(ctx, database.GetFoundationVersionsByFoundationIDParams{
			FoundationID: foundation.ID,
		})
		require.NoError(t, err)
		return versions
	}

	t.Run("Pushed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		// The planner holds read and update, and uploaded the files.
		fileID := uploadFoundationFiles(ctx, t, ft.planner, foundationModule)
		got, err := ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationVersionRequest{
			Name:    "v1.0",
			Message: "The network.",
			FileID:  fileID,
		})
		require.NoError(t, err)

		rows := stored(ctx, t, foundation)
		require.Len(t, rows, 1)
		require.Equal(t, database.FoundationVersion{
			ID:             got.ID,
			VersionNumber:  1,
			FoundationID:   foundation.ID,
			OrganizationID: ft.orgID,
			Name:           "v1.0",
			Message:        "The network.",
			FileID:         fileID,
			CreatedBy:      ft.plannerID,
			CreatedAt:      rows[0].CreatedAt,
		}, rows[0])
		require.WithinDuration(t, dbtime.Now(), rows[0].CreatedAt, testutil.WaitLong)
		require.True(t, rows[0].CreatedAt.After(foundation.CreatedAt), "created_at is the time of the push")
		requireFoundationVersionsEqual(t, []codersdk.FoundationVersion{{
			ID:            rows[0].ID,
			FoundationID:  foundation.ID,
			VersionNumber: 1,
			Name:          "v1.0",
			Message:       "The network.",
			FileID:        fileID,
			CreatedByID:   ft.plannerID,
			CreatedAt:     rows[0].CreatedAt,
		}}, []codersdk.FoundationVersion{got})

		require.True(t, ft.auditor.Contains(t, database.AuditLog{
			Action:         database.AuditActionCreate,
			ResourceType:   database.ResourceTypeFoundationVersion,
			ResourceID:     got.ID,
			ResourceTarget: "v1.0",
			UserID:         ft.plannerID,
			OrganizationID: ft.orgID,
			StatusCode:     http.StatusCreated,
		}), "audit entry of the push")

		// The next version gets the next number, and a name when the
		// request has none. The foundation is named by its ID.
		next, err := ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.ID.String(), codersdk.CreateFoundationVersionRequest{
			FileID: fileID,
		})
		require.NoError(t, err)
		require.EqualValues(t, 2, next.VersionNumber)
		require.NotEmpty(t, next.Name)
		require.NotEqual(t, got.Name, next.Name)
		require.Empty(t, next.Message)

		// A push starts no build.
		builds, err := ft.db.GetFoundationBuildsByFoundationID(ctx, database.GetFoundationBuildsByFoundationIDParams{
			FoundationID: foundation.ID,
		})
		require.NoError(t, err)
		require.Empty(t, builds)
	})

	t.Run("NotAllowed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)

		// These callers can read the foundation and hold no update. Each
		// uploaded the files itself.
		for name, caller := range map[string]*codersdk.ExperimentalClient{
			"reader":  ft.reader,
			"applier": ft.applier,
			"deleter": ft.deleter,
		} {
			fileID := uploadFoundationFiles(ctx, t, caller, foundationModule)
			_, err := caller.CreateFoundationVersion(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationVersionRequest{FileID: fileID})
			require.Error(t, err, name)
			requireStatus(t, err, http.StatusForbidden)
		}
		// They are told so, whatever the request holds.
		_, err := ft.reader.CreateFoundationVersion(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationVersionRequest{FileID: uuid.New()})
		requireStatus(t, err, http.StatusForbidden)

		// These cannot read it.
		for name, caller := range map[string]*codersdk.ExperimentalClient{
			"member":        ft.member,
			"creator":       ft.creator,
			"otherOrgAdmin": ft.otherOrgAdmin,
		} {
			_, err := caller.CreateFoundationVersion(ctx, ft.orgID, foundation.ID.String(), codersdk.CreateFoundationVersionRequest{FileID: uuid.New()})
			require.Error(t, err, name)
			requireStatus(t, err, http.StatusNotFound)
		}
		require.Empty(t, stored(ctx, t, foundation))
	})

	t.Run("Refused", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		fileID := uploadFoundationFiles(ctx, t, ft.planner, foundationModule)
		push := func(req codersdk.CreateFoundationVersionRequest) error {
			_, err := ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.Name, req)
			return err
		}

		// A variable is refused with or without a default.
		for _, variable := range []string{
			`variable "region" { default = "eu" }`,
			`variable "region" { type = string }`,
		} {
			withVariable := uploadFoundationFiles(ctx, t, ft.planner, map[string]string{
				"main.tf":      foundationModule["main.tf"],
				"variables.tf": variable + "\n",
			})
			apiErr := requireStatus(t, push(codersdk.CreateFoundationVersionRequest{FileID: withVariable}), http.StatusBadRequest)
			require.Equal(t, "The version declares variables.", apiErr.Message)
			require.Contains(t, apiErr.Detail, "region")
		}

		notTerraform := uploadFoundationFiles(ctx, t, ft.planner, map[string]string{"main.tf": `resource "null_resource" {` + "\n"})
		apiErr := requireStatus(t, push(codersdk.CreateFoundationVersionRequest{FileID: notTerraform}), http.StatusBadRequest)
		require.Equal(t, "The files cannot be read as a Terraform module.", apiErr.Message)

		// A file that does not exist, and one that the planner cannot
		// read, get the same answer.
		for _, id := range []uuid.UUID{uuid.New(), ft.file.ID} {
			apiErr = requireStatus(t, push(codersdk.CreateFoundationVersionRequest{FileID: id}), http.StatusNotFound)
			require.Equal(t, "The file does not exist.", apiErr.Message)
			require.Len(t, apiErr.Validations, 1)
			require.Equal(t, "file_id", apiErr.Validations[0].Field)
		}

		// 32 hexadecimal digits are a valid name and a UUID without hyphens.
		apiErr = requireStatus(t, push(codersdk.CreateFoundationVersionRequest{
			Name:   "0123456789abcdef0123456789abcdef",
			FileID: fileID,
		}), http.StatusBadRequest)
		require.Equal(t, "The name parses as an ID.", apiErr.Message)

		// The request's own fields.
		for _, tc := range []struct {
			field string
			req   codersdk.CreateFoundationVersionRequest
		}{
			{field: "name", req: codersdk.CreateFoundationVersionRequest{Name: "not a name", FileID: fileID}},
			{field: "message", req: codersdk.CreateFoundationVersionRequest{Message: strings.Repeat("a", 1<<20+1), FileID: fileID}},
			// A NUL character.
			{field: "message", req: codersdk.CreateFoundationVersionRequest{Message: "a\x00b", FileID: fileID}},
			{field: "file_id", req: codersdk.CreateFoundationVersionRequest{}},
		} {
			apiErr = requireStatus(t, push(tc.req), http.StatusBadRequest)
			require.Len(t, apiErr.Validations, 1, tc.field)
			require.Equal(t, tc.field, apiErr.Validations[0].Field)
		}

		require.Empty(t, stored(ctx, t, foundation))
	})

	t.Run("FilesAreCheckedBeforeTheLock", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		withVariable := uploadFoundationFiles(ctx, t, ft.planner, map[string]string{
			"main.tf": foundationModule["main.tf"] + `variable "region" {}` + "\n",
		})

		// Another transaction holds the foundation's row. The refusal of
		// the files is answered while it does.
		release, held := ft.holdFoundationRow(ctx, t, foundation.ID, func(database.Store, database.Foundation) error { return nil })
		pushCtx := testutil.Context(t, testutil.WaitShort)
		_, err := ft.planner.CreateFoundationVersion(pushCtx, ft.orgID, foundation.ID.String(), codersdk.CreateFoundationVersionRequest{FileID: withVariable})
		apiErr := requireStatus(t, err, http.StatusBadRequest)
		require.Equal(t, "The version declares variables.", apiErr.Message)

		close(release)
		require.NoError(t, testutil.TryReceive(ctx, t, held))
	})

	t.Run("NameTaken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		fileID := uploadFoundationFiles(ctx, t, ft.planner, foundationModule)
		req := codersdk.CreateFoundationVersionRequest{Name: "Taken.v1", FileID: fileID}

		_, err := ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.Name, req)
		require.NoError(t, err)
		_, err = ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.Name, req)
		apiErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, `A version named "Taken.v1" already exists for this foundation.`, apiErr.Message)
		require.Len(t, stored(ctx, t, foundation), 1)

		// Another foundation may have a version of that name.
		_, err = ft.planner.CreateFoundationVersion(ctx, ft.orgID, ft.foundation(t).Name, req)
		require.NoError(t, err)
	})

	t.Run("AtOnce", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		fileID := uploadFoundationFiles(ctx, t, ft.planner, foundationModule)

		const pushes = 6
		start := make(chan struct{})
		numbers := make(chan int32, pushes)
		errs := make(chan error, pushes)
		for range pushes {
			go func() {
				<-start
				version, err := ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationVersionRequest{FileID: fileID})
				errs <- err
				numbers <- version.VersionNumber
			}()
		}
		close(start)
		var got []int32
		for range pushes {
			require.NoError(t, testutil.TryReceive(ctx, t, errs))
			got = append(got, testutil.TryReceive(ctx, t, numbers))
		}
		require.ElementsMatch(t, []int32{1, 2, 3, 4, 5, 6}, got)
	})
}

// TestPostFoundationVersionWaitsForLock shows that a push takes its number
// with the foundation locked.
func TestPostFoundationVersionWaitsForLock(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	foundation := ft.foundation(t)
	fileID := uploadFoundationFiles(ctx, t, ft.planner, foundationModule)

	// Another push holds the foundation and has stored the first version.
	release, first := ft.holdFoundationRow(ctx, t, foundation.ID, func(tx database.Store, current database.Foundation) error {
		_, err := tx.InsertFoundationVersion(ctx, database.InsertFoundationVersionParams{
			ID:             uuid.New(),
			FoundationID:   current.ID,
			OrganizationID: current.OrganizationID,
			Name:           "first",
			Message:        "",
			FileID:         fileID,
			CreatedBy:      ft.userID,
			CreatedAt:      dbtime.Now(),
		})
		return err
	})

	type pushed struct {
		version codersdk.FoundationVersion
		err     error
	}
	second := make(chan pushed, 1)
	go func() {
		version, err := ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.ID.String(), codersdk.CreateFoundationVersionRequest{FileID: fileID})
		second <- pushed{version: version, err: err}
	}()
	foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)
	close(release)
	require.NoError(t, testutil.TryReceive(ctx, t, first))

	got := testutil.TryReceive(ctx, t, second)
	require.NoError(t, got.err)
	require.EqualValues(t, 2, got.version.VersionNumber)
}

// TestPostFoundationVersionInsertsUnderLock shows that a push stores its
// version while it holds the foundation's row lock.
func TestPostFoundationVersionInsertsUnderLock(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	foundation := ft.foundation(t)
	fileID := uploadFoundationFiles(ctx, t, ft.planner, foundationModule)

	// A transaction that does not hold the foundation's row has stored a
	// version and stays open. A push takes the same number, so its insert
	// waits for this transaction.
	errRollBack := xerrors.New("roll back")
	stored, release, blocker := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		blocker <- ft.db.InTx(func(tx database.Store) error {
			_, err := tx.InsertFoundationVersion(ctx, database.InsertFoundationVersionParams{
				ID:             uuid.New(),
				FoundationID:   foundation.ID,
				OrganizationID: foundation.OrganizationID,
				Name:           "blocker",
				Message:        "",
				FileID:         fileID,
				CreatedBy:      ft.userID,
				CreatedAt:      dbtime.Now(),
			})
			if err != nil {
				return err
			}
			close(stored)
			select {
			case <-release:
				return errRollBack
			case <-ctx.Done():
				return ctx.Err()
			}
		}, nil)
	}()
	testutil.TryReceive(ctx, t, stored)

	type pushed struct {
		version codersdk.FoundationVersion
		err     error
	}
	push := make(chan pushed, 1)
	go func() {
		version, err := ft.planner.CreateFoundationVersion(ctx, ft.orgID, foundation.ID.String(), codersdk.CreateFoundationVersionRequest{FileID: fileID})
		push <- pushed{version: version, err: err}
	}()

	// A backend that inserts into foundation_versions waits for another
	// transaction: the push is at its insert.
	const waitsAtInsert = `
SELECT EXISTS (
	SELECT
		1
	FROM
		pg_locks AS waiting
	INNER JOIN
		pg_locks AS at_table ON at_table.pid = waiting.pid
	WHERE
		NOT waiting.granted
		AND waiting.locktype = 'transactionid'
		AND at_table.locktype = 'relation'
		AND at_table.mode = 'RowExclusiveLock'
		AND at_table.database = (SELECT oid FROM pg_database WHERE datname = current_database())
		AND at_table.relation = 'foundation_versions' :: regclass
)`
	require.Eventually(t, func() bool {
		var waits bool
		if err := ft.sqlDB.QueryRowContext(ctx, waitsAtInsert).Scan(&waits); err != nil {
			return false
		}
		return waits
	}, testutil.WaitShort, testutil.IntervalFast, "the push does not wait at its insert")

	// The push holds the foundation's row meanwhile, so nobody else gets it.
	tx, err := ft.sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, lockErr := tx.ExecContext(ctx, `SELECT 1 FROM foundations WHERE id = $1 FOR NO KEY UPDATE NOWAIT`, foundation.ID)
	require.NoError(t, tx.Rollback())
	var pqErr *pq.Error
	require.ErrorAs(t, lockErr, &pqErr, "the foundation's row is not locked while the push inserts")
	require.Equal(t, "lock_not_available", pqErr.Code.Name())

	close(release)
	require.ErrorIs(t, testutil.TryReceive(ctx, t, blocker), errRollBack)
	got := testutil.TryReceive(ctx, t, push)
	require.NoError(t, got.err)
	require.EqualValues(t, 1, got.version.VersionNumber)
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

// TestFoundationVersionArchive holds who reads the archive of a foundation's
// version through GET /api/v2/files/{id}.
func TestFoundationVersionArchive(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	archive := []byte("archive of the version")
	version := ft.versionWithFiles(t, ft.foundation(t), archive)

	requireNotFound := func(t *testing.T, client *codersdk.ExperimentalClient, fileID uuid.UUID) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		_, _, err := client.Download(ctx, fileID)
		var apiErr *codersdk.Error
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, http.StatusNotFound, apiErr.StatusCode())
	}

	t.Run("TemplateAdmin", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The version's file was uploaded by another user.
		data, _, err := ft.admin.Download(ctx, version.FileID)
		require.NoError(t, err)
		require.Equal(t, archive, data)
	})

	t.Run("NoFoundationVersion", func(t *testing.T) {
		t.Parallel()

		file := dbgen.File(t, ft.db, database.File{CreatedBy: ft.userID, Hash: uuid.NewString(), Data: archive})
		requireNotFound(t, ft.reader, file.ID)
		requireNotFound(t, ft.admin, file.ID)
	})
}
