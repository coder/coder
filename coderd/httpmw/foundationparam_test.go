package httpmw_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestFoundationParams(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), testutil.Logger(t), coderdtest.AccessControlStorePointer())

	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})

	// The admin is a template admin of both organizations.
	admin := dbgen.User(t, db, database.User{})
	_, adminToken := dbgen.APIKey(t, db, database.APIKey{UserID: admin.ID})
	for _, organization := range []database.Organization{org, otherOrg} {
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         admin.ID,
			OrganizationID: organization.ID,
			Roles:          []string{codersdk.RoleOrganizationTemplateAdmin},
		})
	}
	member := dbgen.User(t, db, database.User{})
	_, memberToken := dbgen.APIKey(t, db, database.APIKey{UserID: member.ID})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: member.ID, OrganizationID: org.ID})

	file := dbgen.File(t, db, database.File{CreatedBy: admin.ID})
	newFoundation := func(seed database.Foundation) database.Foundation {
		seed.OrganizationID = org.ID
		seed.CreatedBy = admin.ID
		return dbgen.Foundation(t, db, seed)
	}
	newVersion := func(foundation database.Foundation, name string) database.FoundationVersion {
		return dbgen.FoundationVersion(t, db, database.FoundationVersion{
			FoundationID: foundation.ID,
			Name:         name,
			FileID:       file.ID,
			CreatedBy:    admin.ID,
		})
	}
	newBuild := func(version database.FoundationVersion) database.FoundationBuild {
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: version.OrganizationID,
			InitiatorID:    admin.ID,
			Type:           database.ProvisionerJobTypeFoundationBuild,
		})
		return dbgen.FoundationBuild(t, db, database.FoundationBuildTable{
			FoundationID:        version.FoundationID,
			FoundationVersionID: version.ID,
			InitiatorID:         admin.ID,
			JobID:               job.ID,
		})
	}

	foundation := newFoundation(database.Foundation{Name: "network"})
	// A name can parse as a UUID: here it is the first foundation's ID
	// without its hyphens.
	foundationNamedAsID := newFoundation(database.Foundation{Name: strings.ReplaceAll(foundation.ID.String(), "-", "")})
	// A name that parses as a UUID and is the ID of no foundation.
	foundationNamedAsUnknownID := newFoundation(database.Foundation{Name: strings.ReplaceAll(uuid.NewString(), "-", "")})
	otherFoundation := newFoundation(database.Foundation{})
	deletedFoundation := newFoundation(database.Foundation{Deleted: true})
	otherOrgFoundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: otherOrg.ID, CreatedBy: admin.ID})

	version := newVersion(foundation, "v1")
	versionNamedAsID := newVersion(foundation, version.ID.String())
	versionNamedAsUnknownID := newVersion(foundation, uuid.NewString())
	otherFoundationVersion := newVersion(otherFoundation, "v1")

	// Both builds have the build number 1.
	build := newBuild(version)
	otherFoundationBuild := newBuild(otherFoundationVersion)
	require.Equal(t, build.BuildNumber, otherFoundationBuild.BuildNumber)

	writeID := func(rw http.ResponseWriter, id uuid.UUID) {
		_, _ = rw.Write([]byte(id.String()))
	}
	rtr := chi.NewRouter()
	rtr.Route("/organizations/{organization}/foundations/{foundation}", func(r chi.Router) {
		r.Use(
			httpmw.ExtractAPIKeyMW(httpmw.ExtractAPIKeyConfig{
				DB:              db,
				RedirectToLogin: false,
			}),
			httpmw.ExtractOrganizationParam(authzDB),
			httpmw.ExtractFoundationParam(authzDB),
		)
		r.Get("/", func(rw http.ResponseWriter, r *http.Request) {
			writeID(rw, httpmw.FoundationParam(r).ID)
		})
		r.With(httpmw.ExtractFoundationVersionParam(authzDB)).Get("/versions/{version}", func(rw http.ResponseWriter, r *http.Request) {
			writeID(rw, httpmw.FoundationVersionParam(r).ID)
		})
		r.With(httpmw.ExtractFoundationBuildParam(authzDB)).Get("/builds/{build}", func(rw http.ResponseWriter, r *http.Request) {
			writeID(rw, httpmw.FoundationBuildParam(r).ID)
		})
	})

	for _, tc := range []struct {
		name  string
		token string
		// path follows /organizations/{organization}/foundations/.
		path       string
		wantStatus int
		// wantID is the row the middleware resolved, for a 200.
		wantID uuid.UUID
	}{
		{name: "FoundationByName", path: foundation.Name, wantStatus: http.StatusOK, wantID: foundation.ID},
		{name: "FoundationByID", path: foundation.ID.String(), wantStatus: http.StatusOK, wantID: foundation.ID},
		{name: "FoundationByNameThatIsAnID", path: foundationNamedAsID.Name, wantStatus: http.StatusOK, wantID: foundation.ID},
		{name: "FoundationByNameThatIsAnUnknownID", path: foundationNamedAsUnknownID.Name, wantStatus: http.StatusNotFound},
		{name: "FoundationUnknownName", path: "unknown", wantStatus: http.StatusNotFound},
		{name: "FoundationUnknownID", path: uuid.NewString(), wantStatus: http.StatusNotFound},
		{name: "FoundationOfOtherOrganization", path: otherOrgFoundation.ID.String(), wantStatus: http.StatusNotFound},
		{name: "FoundationDeleted", path: deletedFoundation.ID.String(), wantStatus: http.StatusNotFound},
		{name: "FoundationNotReadable", token: memberToken, path: foundation.ID.String(), wantStatus: http.StatusNotFound},
		{name: "FoundationNameWithNUL", path: "net%00work", wantStatus: http.StatusNotFound},

		{name: "VersionByName", path: foundation.Name + "/versions/" + version.Name, wantStatus: http.StatusOK, wantID: version.ID},
		{name: "VersionByID", path: foundation.Name + "/versions/" + version.ID.String(), wantStatus: http.StatusOK, wantID: version.ID},
		{name: "VersionByNameThatIsAnID", path: foundation.Name + "/versions/" + versionNamedAsID.Name, wantStatus: http.StatusOK, wantID: version.ID},
		{name: "VersionByNameThatIsAnUnknownID", path: foundation.Name + "/versions/" + versionNamedAsUnknownID.Name, wantStatus: http.StatusNotFound},
		{name: "VersionUnknownName", path: foundation.Name + "/versions/unknown", wantStatus: http.StatusNotFound},
		{name: "VersionOfOtherFoundation", path: foundation.Name + "/versions/" + otherFoundationVersion.ID.String(), wantStatus: http.StatusNotFound},
		{name: "VersionNameWithNUL", path: foundation.Name + "/versions/v%001", wantStatus: http.StatusNotFound},

		{name: "BuildByNumber", path: foundation.Name + "/builds/1", wantStatus: http.StatusOK, wantID: build.ID},
		{name: "BuildByID", path: foundation.Name + "/builds/" + build.ID.String(), wantStatus: http.StatusOK, wantID: build.ID},
		{name: "BuildUnknownNumber", path: foundation.Name + "/builds/2", wantStatus: http.StatusNotFound},
		{name: "BuildOfOtherFoundation", path: foundation.Name + "/builds/" + otherFoundationBuild.ID.String(), wantStatus: http.StatusNotFound},
		{name: "BuildNeitherNumberNorID", path: foundation.Name + "/builds/latest", wantStatus: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			token := tc.token
			if token == "" {
				token = adminToken
			}
			r := httptest.NewRequest(http.MethodGet, "/organizations/"+org.ID.String()+"/foundations/"+tc.path, nil)
			r.Header.Set(codersdk.SessionTokenHeader, token)
			rw := httptest.NewRecorder()
			rtr.ServeHTTP(rw, r)

			res := rw.Result()
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			require.NoError(t, err)
			require.Equal(t, tc.wantStatus, res.StatusCode, string(body))
			if tc.wantStatus == http.StatusOK {
				require.Equal(t, tc.wantID.String(), string(body))
			}
		})
	}
}
