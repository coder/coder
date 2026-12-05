package httpmw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
)

func TestAsAuthzSystem(t *testing.T) {
	t.Parallel()
	userActor := coderdtest.RandomRBACSubject()

	base := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		actor, ok := dbauthz.ActorFromContext(r.Context())
		assert.True(t, ok, "actor should exist")
		assert.True(t, userActor.Equal(actor), "actor should be the user actor")
	})

	mwSetUser := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			r = r.WithContext(dbauthz.As(r.Context(), userActor))
			next.ServeHTTP(rw, r)
		})
	}

	mwAssertSystem := mwAssert(func(req *http.Request) {
		actor, ok := dbauthz.ActorFromContext(req.Context())
		assert.True(t, ok, "actor should exist")
		assert.False(t, userActor.Equal(actor), "systemActor should not be the user actor")
		assert.Contains(t, actor.Roles.Names(), rbac.RoleIdentifier{Name: "system"}, "should have system role")
	})

	mwAssertUser := mwAssert(func(req *http.Request) {
		actor, ok := dbauthz.ActorFromContext(req.Context())
		assert.True(t, ok, "actor should exist")
		assert.True(t, userActor.Equal(actor), "should be the useractor")
	})

	mwAssertNoUser := mwAssert(func(req *http.Request) {
		_, ok := dbauthz.ActorFromContext(req.Context())
		assert.False(t, ok, "actor should not exist")
	})

	// Request as the user actor
	const pattern = "/"
	req := httptest.NewRequest("GET", pattern, nil)
	res := httptest.NewRecorder()

	handler := chi.NewRouter()
	handler.Route(pattern, func(r chi.Router) {
		r.Use(
			// First assert there is no actor context
			mwAssertNoUser,
			httpmw.AsAuthzSystem(
				// Assert the system actor
				mwAssertSystem,
				mwAssertSystem,
			),
			// Assert no user present outside of the AsAuthzSystem chain
			mwAssertNoUser,
			// ----
			// Set to the user actor
			mwSetUser,
			// Assert the user actor
			mwAssertUser,
			httpmw.AsAuthzSystem(
				// Assert the system actor
				mwAssertSystem,
				mwAssertSystem,
			),
			// Check the user actor was returned to the context
			mwAssertUser,
		)
		r.Handle("/", base)
		r.NotFound(func(http.ResponseWriter, *http.Request) {
			assert.Fail(t, "should not hit not found, the route should be correct")
		})
	})

	handler.ServeHTTP(res, req)
}

func mwAssert(assertF func(req *http.Request)) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			assertF(r)
			next.ServeHTTP(rw, r)
		})
	}
}

func TestRecordAuthzChecksSink(t *testing.T) {
	t.Parallel()

	authorizer := rbac.Recorder(&coderdtest.FakeAuthorizer{})
	user := rbac.Subject{ID: "user", Type: rbac.SubjectTypeUser}
	system := rbac.Subject{ID: "system", Type: rbac.SubjectTypeSystemRestricted}

	var (
		records []httpmw.AuthzRequestRecord
		header  string
	)
	r := chi.NewRouter()
	r.Use(httpmw.RecordAuthzChecks(false, func(record httpmw.AuthzRequestRecord) {
		records = append(records, record)
	}))
	r.Route("/api/v2/workspaces/{workspace}", func(r chi.Router) {
		// Parameter extractors authorize before the route is fully matched.
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				_ = authorizer.Authorize(r.Context(), user, policy.ActionRead, rbac.ResourceWorkspace)
				next.ServeHTTP(rw, r)
			})
		})
		r.Delete("/builds/{build}", func(rw http.ResponseWriter, r *http.Request) {
			_ = authorizer.Authorize(r.Context(), system, policy.ActionDelete, rbac.ResourceTemplate)
			_, _ = authorizer.Prepare(r.Context(), user, policy.ActionRead, rbac.ResourceTemplate.Type)
			if rec, ok := rbac.GetAuthzCheckRecorder(r.Context()); ok {
				header = rec.String()
			}
			rw.WriteHeader(http.StatusNoContent)
		})
	})

	req := httptest.NewRequest(http.MethodDelete, "/api/v2/workspaces/abc/builds/1", nil)
	r.ServeHTTP(httptest.NewRecorder(), req)

	assert.Equal(t, []httpmw.AuthzRequestRecord{{
		Method:       http.MethodDelete,
		RoutePattern: "/api/v2/workspaces/{workspace}/builds/{build}",
		Status:       http.StatusNoContent,
		Checks: []rbac.AuthzCheck{
			{SubjectType: rbac.SubjectTypeUser, Action: policy.ActionRead, ObjectType: "workspace", Authorized: true},
			{SubjectType: rbac.SubjectTypeSystemRestricted, Action: policy.ActionDelete, ObjectType: "template", Authorized: true},
			{SubjectType: rbac.SubjectTypeUser, Action: policy.ActionRead, ObjectType: "template", Prepared: true, Authorized: true},
		},
	}}, records)
	// Prepare calls must not leak into the x-authz-checks header value.
	assert.Equal(t, "workspace.read=true; template.delete=true", header)
}
