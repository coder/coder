package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest/authzcov"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/scripts/scopecoverage/static"
)

// A new RBAC action must be classified, or the method check silently treats
// it as a domain verb.
func TestActionClassesCoverPolicy(t *testing.T) {
	t.Parallel()

	for resource, def := range policy.RBACPermissions {
		for action := range def.Actions {
			_, ok := actionClasses[action]
			require.Truef(t, ok, "action %q of %q has no class in actionClasses", action, resource)
		}
	}
}

// pairs builds workspace pairs from action names. A trailing "?" marks a
// pair that a minority of requests needed.
func pairs(names ...string) []Pair {
	out := make([]Pair, 0, len(names))
	for _, name := range names {
		action, rare := strings.CutSuffix(name, "?")
		pair := Pair{Resource: "workspace", Action: action, Class: classOf(action), Share: 1}
		if rare {
			pair.Share = 0.1
			pair.Conditional = true
		}
		out = append(out, pair)
	}
	return out
}

func TestMethodStatus(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		method  string
		actions []string
		want    string
	}{
		{"GetReads", "get", []string{"read", "read_personal"}, MethodMatch},
		{"GetWrites", "get", []string{"read", "update"}, MethodMismatch},
		{"GetDomainVerb", "get", []string{"read", "ssh"}, MethodCustom},
		{"PostCreates", "post", []string{"read", "create"}, MethodMatch},
		{"PostUpdates", "post", []string{"read", "update"}, MethodMismatch},
		{"PostDomainVerb", "post", []string{"read", "start"}, MethodCustom},
		{"PostOnlyReads", "post", []string{"read"}, MethodReadOnlyWrite},
		{"PutUpdatesPersonal", "put", []string{"update_personal"}, MethodMatch},
		{"PatchUpdates", "PATCH", []string{"update", "delete"}, MethodMatch},
		{"DeleteDeletes", "delete", []string{"read", "delete"}, MethodMatch},
		{"DeleteUpdates", "delete", []string{"update"}, MethodMismatch},
		{"NoChecks", "post", nil, MethodNotApplicable},
		// A write a minority of requests made is a probe or a side effect,
		// not what the GET is for.
		{"GetRareWrite", "get", []string{"read", "update?"}, MethodMatch},
		{"GetOnlyRareWrite", "get", []string{"update?"}, MethodMismatch},
		// A mutating method counts a write only some requests reached.
		{"PostRareCreate", "post", []string{"read", "create?"}, MethodMatch},
		{"PostRareOtherWrite", "post", []string{"read", "update?"}, MethodMismatch},
		{"PostRareDomainVerb", "post", []string{"read", "start?", "stop?"}, MethodCustom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, methodStatus(tc.method, pairs(tc.actions...)))
		})
	}
}

func TestScopeStatus(t *testing.T) {
	t.Parallel()

	ext := func(action string) Pair { return Pair{Resource: "workspace", Action: action, External: true, Share: 1} }
	internal := func(action string) Pair { return Pair{Resource: "system", Action: action, Share: 1} }
	seenIn := func(share float64, p Pair) Pair { p.Share = share; p.Conditional = true; return p }

	for _, tc := range []struct {
		name     string
		required []Pair
		want     string
	}{
		{"AllExternal", []Pair{ext("read"), ext("update")}, ScopeCovered},
		{"SomeInternal", []Pair{ext("read"), internal("read")}, ScopePartial},
		{"AllInternal", []Pair{internal("read")}, ScopeUncovered},
		{"MinorityInternalIgnored", []Pair{ext("read"), seenIn(0.1, internal("read"))}, ScopeCovered},
		{"MajorityInternalCounts", []Pair{ext("read"), seenIn(0.6, internal("read"))}, ScopePartial},
		// A dormant workspace is rare in tests; the common case decides.
		{"AllConditionalMajorityDecides", []Pair{seenIn(0.9, ext("read")), seenIn(0.1, internal("read"))}, ScopeCovered},
		{"OnlyMinorityPairsAllCount", []Pair{seenIn(0.2, ext("read")), seenIn(0.1, internal("read"))}, ScopePartial},
		{"NoPairs", nil, ScopeUnenforced},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, scopeStatus(tc.required, ScopeUnenforced))
		})
	}
}

func TestRouteKey(t *testing.T) {
	t.Parallel()

	// Swagger and chi name parameters differently and chi keeps the
	// trailing slash of a subrouter root.
	require.Equal(t,
		routeKey("get", "/api/v2/users/{user}/workspace/{workspacename}"),
		routeKey("GET", "/api/v2/users/{user}/workspace/{workspace}/"))
	require.NotEqual(t, routeKey("get", "/api/v2/users"), routeKey("post", "/api/v2/users"))
	require.Equal(t, "get /", routeKey("GET", "/"))
}

func TestBuildMatrix(t *testing.T) {
	t.Parallel()

	const (
		// system:read stands in for a pair no API key can request.
		internalResource = "system"
		route            = "/api/v2/things/{thing}"
	)
	check := func(subject, resource, action string, requests int, mods ...func(*authzcov.Check)) authzcov.Check {
		c := authzcov.Check{SubjectType: subject, Resource: resource, Action: action, Authorized: true, Requests: requests}
		for _, mod := range mods {
			mod(&c)
		}
		return c
	}
	prepared := func(c *authzcov.Check) { c.Prepared = true }
	denied := func(c *authzcov.Check) { c.Authorized = false }

	recorded := make(map[string]*recordedRoute)
	// chi names the parameter differently and keeps a trailing slash.
	addRecord(recorded, authzcov.Record{
		Method: "PATCH", Route: "/api/v2/things/{id}/", OK: true, Requests: 4,
		Checks: []authzcov.Check{
			check("user", "workspace", "read", 4),
			check("user", "workspace", "update", 4),
			check("user", "template", "read", 1),
			check("user", "file", "read", 4, prepared),
			check("user", "organization", "delete", 4, denied),
			check("system_restricted", "user", "update", 4),
		},
	})
	// A failed request stops early and must not add or dilute anything.
	addRecord(recorded, authzcov.Record{
		Method: "PATCH", Route: "/api/v2/things/{id}/", OK: false, Requests: 9,
		Checks: []authzcov.Check{check("user", "license", "create", 9)},
	})
	addRecord(recorded, authzcov.Record{
		Method: "GET", Route: "/api/v2/unrouted/*", OK: true, Requests: 1,
	})
	addRecord(recorded, authzcov.Record{
		Method: "GET", Route: "/api/v2/open", OK: true, Requests: 2,
		Checks: []authzcov.Check{check("system_restricted", "api_key", "read", 2)},
	})

	analysis := &static.Result{Operations: []static.Operation{
		{Method: "patch", Path: route, Handler: "(*coderd.API).patchThing", Checks: []static.Check{
			{Resource: "workspace", Action: "update"},
			{Resource: "workspace", Action: "delete"},
			{Resource: "user", Action: "update", System: true},
		}},
		{Method: "delete", Path: route, Checks: []static.Check{
			{Resource: "workspace", Action: "delete"},
			{Resource: internalResource, Action: "read"},
		}},
		{Method: "post", Path: "/api/v2/agent", Checks: []static.Check{{Resource: "workspace", Action: "create"}}},
	}}

	ops := []Operation{
		{Method: "patch", Path: route, APIKey: true},
		{Method: "delete", Path: route, APIKey: true},
		{Method: "get", Path: "/api/v2/open", APIKey: true},
		{Method: "get", Path: "/api/v2/untested", APIKey: true},
		{Method: "post", Path: "/api/v2/agent", APIKey: false},
	}
	m := buildMatrix(ops, recorded, analysis)
	byName := make(map[string]Operation)
	for _, op := range m.Operations {
		byName[op.Method+" "+op.Path] = op
	}

	patch := byName["patch "+route]
	require.Equal(t, []Pair{
		{Resource: "file", Action: "read", Class: ClassRead, External: true, Source: sourceRecorded, Share: 1, Filter: true},
		{Resource: "template", Action: "read", Class: ClassRead, External: true, Source: sourceRecorded, Share: 0.25, Conditional: true},
		{Resource: "workspace", Action: "read", Class: ClassRead, External: true, Source: sourceRecorded, Share: 1},
		{Resource: "workspace", Action: "update", Class: ClassUpdate, External: true, Source: sourceBoth, Share: 1},
	}, patch.Required)
	require.Equal(t, 4, patch.OKRequests)
	require.Equal(t, []string{"user:update"}, patch.System)
	require.Equal(t, []string{"organization:delete"}, patch.Denied)
	require.Equal(t, []string{"workspace:delete"}, patch.StaticOnly)
	require.Equal(t, ScopeCovered, patch.ScopeStatus)
	require.Equal(t, MethodMatch, patch.MethodStatus)
	// Static also reaches workspace:delete, so the sources disagree.
	require.Equal(t, ConfidenceRecorded, patch.Confidence)
	require.Empty(t, patch.MissingScopes)

	del := byName["delete "+route]
	require.Equal(t, ConfidenceStatic, del.Confidence)
	require.Equal(t, ScopePartial, del.ScopeStatus)
	require.Equal(t, []string{internalResource + ":read"}, del.MissingScopes)
	require.Equal(t, MethodMatch, del.MethodStatus)

	// Recorded requests that made no check as the user.
	open := byName["get /api/v2/open"]
	require.Equal(t, ScopeUnenforced, open.ScopeStatus)
	require.Equal(t, MethodNotApplicable, open.MethodStatus)

	// Neither source knows the operation.
	untested := byName["get /api/v2/untested"]
	require.Equal(t, ScopeUnknown, untested.ScopeStatus)
	require.Equal(t, ConfidenceNone, untested.Confidence)

	agent := byName["post /api/v2/agent"]
	require.Equal(t, ScopeNA, agent.ScopeStatus)
	require.Equal(t, MethodNotApplicable, agent.MethodStatus)

	require.Equal(t, []string{"get /api/v2/unrouted/*"}, m.UnmatchedRoutes)
}
