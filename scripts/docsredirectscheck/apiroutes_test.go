package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ok is a response object, so each operation below is valid Swagger.
const ok = `"responses": {"200": {"description": "OK"}}`

// endpointsSwagger lists its paths out of alphabetical order, because the
// engine numbers repeated summaries in document order.
const endpointsSwagger = `{
	"swagger": "2.0",
	"basePath": "/api/v2/",
	"paths": {
		"/things/all": {"get": {"tags": ["Things"], "summary": "List things", ` + ok + `}},
		"/things": {
			"post": {"tags": ["Things"], "summary": "List things", ` + ok + `},
			"get": {"tags": ["Things"], "summary": "List things", ` + ok + `},
			"parameters": []
		},
		"/things/{id}": {"get": {"tags": ["Things"], "summary": "Get thing - by ID", ` + ok + `}},
		"/other": {"post": {"tags": ["Other Things", "Things"], "summary": "Make thing", ` + ok + `}},
		"/untagged": {"get": {` + ok + `}},
		"/null-tag": {"get": {"tags": [null], "summary": null, ` + ok + `}},
		"/hidden": {"get": {"tags": ["Things"], "summary": "Hidden", "x-apidocgen": {"skip": true}, ` + ok + `}},
		"/shown": {"get": {"tags": ["Things"], "summary": "Shown", "x-apidocgen": {"skip": "true"}, ` + ok + `}},
		"/not-an-item": [],
		"/not-an-operation": {"get": "nope"}
	}
}`

func TestAPIEndpoints(t *testing.T) {
	t.Parallel()

	endpoints, err := apiEndpoints([]byte(endpointsSwagger))
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, formatEndpoints(&out, endpoints))
	require.Equal(t, strings.Join([]string{
		"reference/api/things/list-things\tGET /api/v2/things/all",
		// get comes before post within a path item, whatever the document order.
		"reference/api/things/list-things-1\tGET /api/v2/things",
		"reference/api/things/list-things-2\tPOST /api/v2/things",
		// The slug is get-thing---by-id; the route collapses the run of hyphens.
		"reference/api/things/get-thing-by-id\tGET /api/v2/things/{id}",
		"reference/api/otherthings/make-thing\tPOST /api/v2/other",
		"reference/api/general/get-apiv2untagged\tGET /api/v2/untagged",
		"reference/api/general/get-apiv2null-tag\tGET /api/v2/null-tag",
		"reference/api/things/shown\tGET /api/v2/shown",
	}, "\n")+"\n", out.String())
}

func TestAPIEndpointsWithoutBasePath(t *testing.T) {
	t.Parallel()

	endpoints, err := apiEndpoints([]byte(`{"paths": {"/api/v2/users": {"get": {"tags": ["Users"], "summary": "Get users"}}}}`))
	require.NoError(t, err)
	require.Equal(t, []endpoint{{route: "reference/api/users/get-users", method: "get", path: "/api/v2/users"}}, endpoints)
}

func TestAPIEndpointsFailWhereTheEngineDoes(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		paths string
		want  string
	}{
		"unnameable tag":     {`"/a": {"get": {"tags": ["!!!"], "summary": "A"}}`, `tag "!!!" has no characters`},
		"unnameable summary": {`"/a": {"get": {"tags": ["A"], "summary": "!!!"}}`, `summary "!!!" has no characters`},
		"shared route": {
			`"/a": {"get": {"tags": ["A"], "summary": "Get a - b"}}, "/b": {"get": {"tags": ["A"], "summary": "Get a b"}}`,
			"reference/api/a/get-a-b.md and reference/api/a/get-a---b.md share the route reference/api/a/get-a-b",
		},
		"tag page route":     {`"/a": {"get": {"tags": ["A"], "summary": "Index"}}`, "share the route reference/api/a"},
		"schemas page route": {`"/a": {"get": {"tags": ["Schemas"], "summary": "A"}}`, "share the route reference/api/schemas"},
		"landing page route": {`"/a": {"get": {"tags": ["Index"], "summary": "A"}}`, "share the route reference/api"},
		"not JSON":           {`nope`, "invalid JSON"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := apiEndpoints([]byte(`{"paths": {` + tc.paths + `}}`))
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// TestGithubSlugger pins values the github-slugger package returns.
func TestGithubSlugger(t *testing.T) {
	t.Parallel()

	s := newGithubSlugger()
	var got []string
	for _, v := range []string{"a", "a", "a-1", "a"} {
		got = append(got, s.slug(v))
	}
	require.Equal(t, []string{"a", "a-1", "a-1-1", "a-2"}, got)

	for value, want := range map[string]string{
		"Get user by name":                  "get-user-by-name",
		"Get thing - by ID":                 "get-thing---by-id",
		"OAuth2 (RFC 7591) \u2014 register": "oauth2-rfc-7591--register",
		"H\u00e9llo w\u00f6rld_x":           "h\u00e9llo-w\u00f6rld_x",
		"Tab\there":                         "tabhere",
		"\u00dcn\u00efc\u00f6d\u00e9 \u00b2\u00b3 r\u00e9sum\u00e9": "\u00fcn\u00efc\u00f6d\u00e9--r\u00e9sum\u00e9",
		"GET /api/v2/{user}/x.y":                                    "get-apiv2userxy",
	} {
		require.Equal(t, want, githubSlug(value), value)
	}
}

func TestEngineRoute(t *testing.T) {
	t.Parallel()

	for file, want := range map[string]string{
		"reference/api/users/get-user.md":              "reference/api/users/get-user",
		"reference/api/users/h\u00e9llo-w\u00f6rld.md": "reference/api/users/h-llo-w-rld",
		"reference/api/users/-x--y-.md":                "reference/api/users/x-y",
		"reference/api/users/---.md":                   "reference/api/users/page",
		"reference/api/users/index.md":                 "reference/api/users",
		"reference/api/README.md":                      "reference/api",
	} {
		require.Equal(t, want, engineRoute(file), file)
	}
}

func TestMovedEndpoints(t *testing.T) {
	t.Parallel()

	base := []endpoint{
		{route: "reference/api/users/get-user", method: "get", path: "/users/{user}"},
		{route: "reference/api/users/delete-user", method: "delete", path: "/users/{user}"},
		{route: "reference/api/users/list-users", method: "get", path: "/users"},
	}
	head := []endpoint{
		{route: "reference/api/members/get-user", method: "get", path: "/users/{user}"},
		{route: "reference/api/users/list-users", method: "get", path: "/users"},
	}
	require.Equal(t, map[string]string{"reference/api/users/get-user": "reference/api/members/get-user"}, movedEndpoints(base, head))
}

// TestRepositorySwagger derives the endpoint pages from the repository's own
// Swagger document, so a change the docs site could not build fails go test.
func TestRepositorySwagger(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "coderd", "apidoc", "swagger.json"))
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("coderd/apidoc/swagger.json not found relative to the test")
	}
	require.NoError(t, err)
	endpoints, err := apiEndpoints(data)
	require.NoError(t, err)
	require.Greater(t, len(endpoints), 300)
	require.Contains(t, endpoints, endpoint{route: "reference/api/users/get-user-by-name", method: "get", path: "/api/v2/users/{user}"})
}

// ---- run with REST API endpoint pages ----

const manifestAPI = `{"routes": [
	{"title": "About", "path": "./README.md"},
	{"title": "REST API", "path": "./reference/api/index.md", "children": [
		{"title": "Users", "path": "./reference/api/users.md"}
	]}
]}`

func usersSwagger(summaries ...string) string {
	paths := []string{}
	for i, s := range summaries {
		paths = append(paths, `"/api/v2/users/`+string(rune('a'+i))+`": {"get": {"tags": ["Users"], "summary": "`+s+`"}}`)
	}
	return `{"paths": {` + strings.Join(paths, ", ") + `}}`
}

func apiGit(baseSwagger string) *fakeGit {
	return &fakeGit{
		revs: map[string]bool{"HEAD^1": true},
		files: map[string]string{
			"HEAD^1:" + manifestRepoPath: manifestAPI,
			"HEAD^1:" + swaggerRepoPath:  baseSwagger,
		},
	}
}

func TestRunRenamedEndpointSuggestsItsNewPage(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, manifestAPI, `[]`)
	e.writeSwagger(t, usersSwagger("Get a user", "List users"))
	require.Equal(t, 1, e.run(runArgs{offline: true, git: apiGit(usersSwagger("Get user", "List users")), env: prEnv}))
	out := e.stderr.String()
	require.Contains(t, out, `docs route "reference/api/users/get-user" no longer resolves (from the GET /api/v2/users/a page from coderd/apidoc/swagger.json on the base branch)`)
	require.Contains(t, out, `{"source": "reference/api/users/get-user", "destination": "reference/api/users/get-a-user"}`)
	require.NotContains(t, out, "list-users")
}

func TestRunRemovedEndpointSuggestsItsSection(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, manifestAPI, `[]`)
	e.writeSwagger(t, usersSwagger("List users"))
	require.Equal(t, 1, e.run(runArgs{offline: true, git: apiGit(usersSwagger("List users", "Get user")), env: prEnv}))
	require.Contains(t, e.stderr.String(), `{"source": "reference/api/users/get-user", "destination": "reference/api/users"}`)
}

// A removed endpoint that frees a numbered slug moves the page that had it.
func TestRunRenumberedEndpointIsCaught(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, manifestAPI, `[]`)
	e.writeSwagger(t, `{"paths": {"/api/v2/users/b": {"get": {"tags": ["Users"], "summary": "Get user"}}}}`)
	base := `{"paths": {
		"/api/v2/users/a": {"get": {"tags": ["Users"], "summary": "Get user"}},
		"/api/v2/users/b": {"get": {"tags": ["Users"], "summary": "Get user"}}
	}}`
	require.Equal(t, 1, e.run(runArgs{offline: true, git: apiGit(base), env: prEnv}))
	out := e.stderr.String()
	require.Contains(t, out, `{"source": "reference/api/users/get-user-1", "destination": "reference/api/users/get-user"}`)
	require.Contains(t, out, "1 docs route no longer resolves")
}

func TestRunRuleToAnEndpointPageIsValid(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, manifestAPI, `[{"source": "reference/api/users/get-user", "destination": "reference/api/users/get-a-user"}]`)
	e.writeSwagger(t, usersSwagger("Get a user"))
	require.Equal(t, 0, e.run(runArgs{offline: true, git: apiGit(usersSwagger("Get user")), env: prEnv}), e.stderr.String())

	// Without the Swagger document the destination is not a page.
	e = newRunEnv(t, manifestAPI, `[{"source": "reference/api/users/get-user", "destination": "reference/api/users/get-a-user"}]`)
	require.Equal(t, 1, e.run(runArgs{offline: true}))
	require.Contains(t, e.stdout.String(), "not found; REST API endpoint pages not checked")
}

func TestRunRuleHidingAnEndpointPageFails(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, manifestAPI, `[{"source": "reference/api/users/get-user", "destination": "/"}]`)
	e.writeSwagger(t, usersSwagger("Get user"))
	require.Equal(t, 1, e.run(runArgs{offline: true}))
	require.Contains(t, e.stderr.String(), "1 problem found")
}

func TestRunEndpointPagesTheDocsSiteCannotBuildFail(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, manifestAPI, `[]`)
	e.writeSwagger(t, usersSwagger("Index"))
	require.Equal(t, 1, e.run(runArgs{offline: true}))
	require.Contains(t, e.stderr.String(), "the docs site cannot generate the REST API endpoint pages")
}

func TestRunUnreadableBaseSwaggerIsANote(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, manifestAPI, `[]`)
	e.writeSwagger(t, usersSwagger("Get user"))
	g := apiGit("")
	delete(g.files, "HEAD^1:"+swaggerRepoPath)
	require.Equal(t, 0, e.run(runArgs{offline: true, git: g, env: prEnv}), e.stderr.String())
	require.Contains(t, e.stdout.String(), "base REST API endpoint pages not compared")
}

func TestRunPrintAPIRoutes(t *testing.T) {
	t.Parallel()

	e := newRunEnv(t, "", "")
	e.writeSwagger(t, usersSwagger("Get user", "Get user"))
	require.Equal(t, 0, e.run(runArgs{printAPIRoutes: true}), e.stderr.String())
	require.Equal(t, "reference/api/users/get-user\tGET /api/v2/users/a\nreference/api/users/get-user-1\tGET /api/v2/users/b\n", e.stdout.String())

	e = newRunEnv(t, "", "")
	require.Equal(t, 2, e.run(runArgs{printAPIRoutes: true}))
}
