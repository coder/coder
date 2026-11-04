package httpmw_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/testutil"
)

func TestFoundationParam(t *testing.T) {
	t.Parallel()

	// serve routes a request for the given foundation and version through
	// the param middleware and returns the status and the version it found.
	serve := func(t *testing.T, db database.Store, foundationID, versionID string) (int, database.FoundationVersion) {
		t.Helper()

		var found database.FoundationVersion
		rtr := chi.NewRouter()
		rtr.Use(httpmw.ExtractFoundationParam(db), httpmw.ExtractFoundationVersionParam(db))
		rtr.Get("/", func(rw http.ResponseWriter, r *http.Request) {
			found = httpmw.FoundationVersionParam(r)
			require.Equal(t, found.FoundationID, httpmw.FoundationParam(r).ID)
			rw.WriteHeader(http.StatusOK)
		})

		r := httptest.NewRequest(http.MethodGet, "/", nil)
		routeCtx := chi.NewRouteContext()
		routeCtx.URLParams.Add("foundation", foundationID)
		routeCtx.URLParams.Add("foundationversion", versionID)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, routeCtx))
		rw := httptest.NewRecorder()
		rtr.ServeHTTP(rw, r)

		res := rw.Result()
		defer res.Body.Close()
		return res.StatusCode, found
	}

	t.Run("Found", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		version := dbgen.FoundationVersion(t, db, database.FoundationVersion{})

		status, found := serve(t, db, version.FoundationID.String(), version.ID.String())
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, version.ID, found.ID)
	})

	t.Run("BadUUID", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		status, _ := serve(t, db, "not-a-uuid", uuid.NewString())
		require.Equal(t, http.StatusBadRequest, status)
	})

	t.Run("FoundationNotFound", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		status, _ := serve(t, db, uuid.NewString(), uuid.NewString())
		require.Equal(t, http.StatusNotFound, status)
	})

	t.Run("FoundationDeleted", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		version := dbgen.FoundationVersion(t, db, database.FoundationVersion{})
		require.NoError(t, db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			ID:        version.FoundationID,
			UpdatedAt: dbtime.Now(),
		}))

		status, _ := serve(t, db, version.FoundationID.String(), version.ID.String())
		require.Equal(t, http.StatusNotFound, status)
	})

	t.Run("VersionOfOtherFoundation", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		version := dbgen.FoundationVersion(t, db, database.FoundationVersion{})
		other := dbgen.Foundation(t, db, database.Foundation{})

		status, _ := serve(t, db, other.ID.String(), version.ID.String())
		require.Equal(t, http.StatusNotFound, status)
	})

	t.Run("VersionNotFound", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		foundation := dbgen.Foundation(t, db, database.Foundation{})

		status, _ := serve(t, db, foundation.ID.String(), uuid.NewString())
		require.Equal(t, http.StatusNotFound, status)
	})
}

func TestFoundationBuildParam(t *testing.T) {
	t.Parallel()

	// serve routes a request for the given foundation and build through the
	// param middleware and returns the status and the build it found.
	serve := func(t *testing.T, db database.Store, foundationID, buildID string) (int, database.FoundationBuild) {
		t.Helper()

		var found database.FoundationBuild
		rtr := chi.NewRouter()
		rtr.Use(httpmw.ExtractFoundationParam(db), httpmw.ExtractFoundationBuildParam(db))
		rtr.Get("/", func(rw http.ResponseWriter, r *http.Request) {
			found = httpmw.FoundationBuildParam(r)
			require.Equal(t, found.FoundationID, httpmw.FoundationParam(r).ID)
			rw.WriteHeader(http.StatusOK)
		})

		r := httptest.NewRequest(http.MethodGet, "/", nil)
		routeCtx := chi.NewRouteContext()
		routeCtx.URLParams.Add("foundation", foundationID)
		routeCtx.URLParams.Add("foundationbuild", buildID)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, routeCtx))
		rw := httptest.NewRecorder()
		rtr.ServeHTTP(rw, r)

		res := rw.Result()
		defer res.Body.Close()
		return res.StatusCode, found
	}

	t.Run("Found", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		build := dbgen.FoundationBuild(t, db, database.FoundationBuild{})

		status, found := serve(t, db, build.FoundationID.String(), build.ID.String())
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, build.ID, found.ID)
	})

	t.Run("BadUUID", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		foundation := dbgen.Foundation(t, db, database.Foundation{})

		status, _ := serve(t, db, foundation.ID.String(), "not-a-uuid")
		require.Equal(t, http.StatusBadRequest, status)
	})

	t.Run("BuildOfOtherFoundation", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		build := dbgen.FoundationBuild(t, db, database.FoundationBuild{})
		other := dbgen.Foundation(t, db, database.Foundation{})

		status, _ := serve(t, db, other.ID.String(), build.ID.String())
		require.Equal(t, http.StatusNotFound, status)
	})

	t.Run("BuildNotFound", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		foundation := dbgen.Foundation(t, db, database.Foundation{})

		status, _ := serve(t, db, foundation.ID.String(), uuid.NewString())
		require.Equal(t, http.StatusNotFound, status)
	})
}
