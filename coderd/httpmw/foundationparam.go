package httpmw

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
)

type (
	foundationParamContextKey        struct{}
	foundationVersionParamContextKey struct{}
	foundationBuildParamContextKey   struct{}
)

// FoundationParam returns the foundation from the ExtractFoundationParam
// handler.
func FoundationParam(r *http.Request) database.Foundation {
	foundation, ok := r.Context().Value(foundationParamContextKey{}).(database.Foundation)
	if !ok {
		panic("developer error: foundation param middleware not provided")
	}
	return foundation
}

// ExtractFoundationParam grabs a foundation from the "foundation" URL
// parameter. Deleted foundations and foundations the caller cannot read are
// reported as not found.
func ExtractFoundationParam(db database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			foundationID, parsed := ParseUUIDParam(rw, r, "foundation")
			if !parsed {
				return
			}
			foundation, err := db.GetFoundationByID(ctx, foundationID)
			if httpapi.Is404Error(err) || (err == nil && foundation.Deleted) {
				httpapi.ResourceNotFound(rw)
				return
			}
			if err != nil {
				httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
					Message: "Internal error fetching foundation.",
					Detail:  err.Error(),
				})
				return
			}

			ctx = context.WithValue(ctx, foundationParamContextKey{}, foundation)
			chi.RouteContext(ctx).URLParams.Add("organization", foundation.OrganizationID.String())
			next.ServeHTTP(rw, r.WithContext(ctx))
		})
	}
}

// FoundationVersionParam returns the foundation version from the
// ExtractFoundationVersionParam handler.
func FoundationVersionParam(r *http.Request) database.FoundationVersion {
	version, ok := r.Context().Value(foundationVersionParamContextKey{}).(database.FoundationVersion)
	if !ok {
		panic("developer error: foundation version param middleware not provided")
	}
	return version
}

// ExtractFoundationVersionParam grabs a foundation version from the
// "foundationversion" URL parameter. It must run after
// ExtractFoundationParam; versions of other foundations are reported as not
// found.
func ExtractFoundationVersionParam(db database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			versionID, parsed := ParseUUIDParam(rw, r, "foundationversion")
			if !parsed {
				return
			}
			version, err := db.GetFoundationVersionByID(ctx, versionID)
			if httpapi.Is404Error(err) || (err == nil && version.FoundationID != FoundationParam(r).ID) {
				httpapi.ResourceNotFound(rw)
				return
			}
			if err != nil {
				httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
					Message: "Internal error fetching foundation version.",
					Detail:  err.Error(),
				})
				return
			}

			ctx = context.WithValue(ctx, foundationVersionParamContextKey{}, version)
			next.ServeHTTP(rw, r.WithContext(ctx))
		})
	}
}

// FoundationBuildParam returns the foundation build from the
// ExtractFoundationBuildParam handler.
func FoundationBuildParam(r *http.Request) database.FoundationBuild {
	build, ok := r.Context().Value(foundationBuildParamContextKey{}).(database.FoundationBuild)
	if !ok {
		panic("developer error: foundation build param middleware not provided")
	}
	return build
}

// ExtractFoundationBuildParam grabs a foundation build from the
// "foundationbuild" URL parameter. It must run after ExtractFoundationParam;
// builds of other foundations are reported as not found.
func ExtractFoundationBuildParam(db database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			buildID, parsed := ParseUUIDParam(rw, r, "foundationbuild")
			if !parsed {
				return
			}
			build, err := db.GetFoundationBuildByID(ctx, buildID)
			if httpapi.Is404Error(err) || (err == nil && build.FoundationID != FoundationParam(r).ID) {
				httpapi.ResourceNotFound(rw)
				return
			}
			if err != nil {
				httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
					Message: "Internal error fetching foundation build.",
					Detail:  err.Error(),
				})
				return
			}

			ctx = context.WithValue(ctx, foundationBuildParamContextKey{}, build)
			next.ServeHTTP(rw, r.WithContext(ctx))
		})
	}
}
