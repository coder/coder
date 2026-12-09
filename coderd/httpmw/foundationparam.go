package httpmw

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
)

type (
	foundationParamContextKey        struct{}
	foundationVersionParamContextKey struct{}
	foundationBuildParamContextKey   struct{}
)

// FoundationParamAsID returns the ID that a "foundation", "version" or "build"
// URL parameter holds, and false when the parameter does not hold an ID. It
// is the test of the resolvers in this file: a value that parses as a UUID,
// in any of the forms uuid.Parse accepts, is an ID and is never looked up as
// a name. A route that sets the name of a foundation or of a version refuses
// a name for which this reports true, because no request could reach it by
// that name.
func FoundationParamAsID(param string) (uuid.UUID, bool) {
	id, err := uuid.Parse(param)
	return id, err == nil
}

// FoundationParam returns the foundation from the ExtractFoundationParam handler.
func FoundationParam(r *http.Request) database.Foundation {
	foundation, ok := r.Context().Value(foundationParamContextKey{}).(database.Foundation)
	if !ok {
		panic("developer error: foundation param middleware not provided")
	}
	return foundation
}

// ExtractFoundationParam grabs a foundation of the organization from the
// "foundation" URL parameter, which holds a name or an ID. A value that parses
// as a UUID is an ID and is never looked up as a name. A deleted foundation is
// not found. This middleware requires the ExtractOrganizationParam middleware
// higher in the call stack.
func ExtractFoundationParam(db database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			organization := OrganizationParam(r)
			arg := chi.URLParam(r, "foundation")
			// No foundation has a name that holds a NUL character.
			if strings.ContainsRune(arg, 0) {
				httpapi.ResourceNotFound(rw)
				return
			}

			var foundation database.Foundation
			var err error
			if id, isID := FoundationParamAsID(arg); isID {
				foundation, err = db.GetFoundationByID(ctx, id)
			} else {
				foundation, err = db.GetFoundationByOrganizationAndName(ctx, database.GetFoundationByOrganizationAndNameParams{
					OrganizationID: organization.ID,
					Name:           arg,
				})
			}
			if httpapi.Is404Error(err) {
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
			if foundation.Deleted || foundation.OrganizationID != organization.ID {
				httpapi.ResourceNotFound(rw)
				return
			}

			ctx = context.WithValue(ctx, foundationParamContextKey{}, foundation)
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

// ExtractFoundationVersionParam grabs a version of the foundation from the
// "version" URL parameter, which holds a name or an ID. A value that parses
// as a UUID is an ID and is never looked up as a name. This middleware
// requires the ExtractFoundationParam middleware higher in the call stack.
func ExtractFoundationVersionParam(db database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			foundation := FoundationParam(r)
			arg := chi.URLParam(r, "version")
			// No version has a name that holds a NUL character.
			if strings.ContainsRune(arg, 0) {
				httpapi.ResourceNotFound(rw)
				return
			}

			var version database.FoundationVersion
			var err error
			if id, isID := FoundationParamAsID(arg); isID {
				version, err = db.GetFoundationVersionByID(ctx, id)
			} else {
				version, err = db.GetFoundationVersionByFoundationIDAndName(ctx, database.GetFoundationVersionByFoundationIDAndNameParams{
					FoundationID: foundation.ID,
					Name:         arg,
				})
			}
			if httpapi.Is404Error(err) {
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
			if version.FoundationID != foundation.ID {
				httpapi.ResourceNotFound(rw)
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

// ExtractFoundationBuildParam grabs a build of the foundation from the
// "build" URL parameter, which holds a build number or an ID. This middleware
// requires the ExtractFoundationParam middleware higher in the call stack.
func ExtractFoundationBuildParam(db database.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			foundation := FoundationParam(r)
			arg := chi.URLParam(r, "build")

			var build database.FoundationBuild
			var err error
			if number, parseErr := strconv.ParseInt(arg, 10, 32); parseErr == nil {
				build, err = db.GetFoundationBuildByFoundationIDAndBuildNumber(ctx, database.GetFoundationBuildByFoundationIDAndBuildNumberParams{
					FoundationID: foundation.ID,
					BuildNumber:  int32(number),
				})
			} else if id, isID := FoundationParamAsID(arg); isID {
				build, err = db.GetFoundationBuildByID(ctx, id)
			} else {
				httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
					Message: fmt.Sprintf("Invalid foundation build %q.", arg),
					Detail:  "A foundation build is identified by its build number or its ID.",
				})
				return
			}
			if httpapi.Is404Error(err) {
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
			if build.FoundationID != foundation.ID {
				httpapi.ResourceNotFound(rw)
				return
			}

			ctx = context.WithValue(ctx, foundationBuildParamContextKey{}, build)
			next.ServeHTTP(rw, r.WithContext(ctx))
		})
	}
}
