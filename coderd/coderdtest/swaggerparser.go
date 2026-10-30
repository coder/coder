package coderdtest

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/aibridge"
)

type SwaggerComment struct {
	summary     string
	description string
	id          string
	security    string
	tags        string
	accept      string
	produce     string

	method string
	router string

	// skip is true when @x-apidocgen hides the route from the published
	// API reference.
	skip bool

	successes []response
	failures  []response

	parameters []parameter

	raw []*ast.Comment
}

type parameter struct {
	name string
	kind string
}

type response struct {
	status string
	kind   string // {object} or {array}
	model  string
}

func ParseSwaggerComments(dirs ...string) ([]SwaggerComment, error) {
	fileSet := token.NewFileSet()

	var swaggerComments []SwaggerComment
	for _, dir := range dirs {
		nodes, err := parser.ParseDir(fileSet, dir, nil, parser.ParseComments)
		if err != nil {
			return nil, xerrors.Errorf(`parser.ParseDir failed for "%s": %w`, dir, err)
		}

		for _, node := range nodes {
			ast.Inspect(node, func(n ast.Node) bool {
				commentGroup, ok := n.(*ast.CommentGroup)
				if !ok {
					return true
				}

				var isSwaggerComment bool
				for _, line := range commentGroup.List {
					text := strings.TrimSpace(line.Text)
					if strings.HasPrefix(text, "//") && strings.Contains(text, "@Router") {
						isSwaggerComment = true
						break
					}
				}

				if isSwaggerComment {
					swaggerComments = append(swaggerComments, parseSwaggerComment(commentGroup))
				}
				return true
			})
		}
	}
	return swaggerComments, nil
}

func parseSwaggerComment(commentGroup *ast.CommentGroup) SwaggerComment {
	c := SwaggerComment{
		raw:        commentGroup.List,
		parameters: []parameter{},
		successes:  []response{},
		failures:   []response{},
	}
	for _, line := range commentGroup.List {
		// "// @<annotationName> [args...]" -> []string{"//", "@<annotationName>", "args..."}
		splitN := strings.SplitN(strings.TrimSpace(line.Text), " ", 3)
		if len(splitN) < 3 {
			continue // comment prefix without any content
		}

		if !strings.HasPrefix(splitN[1], "@") {
			continue // not a swagger annotation
		}

		annotationName := splitN[1]
		annotationArgs := splitN[2]
		args := strings.Split(splitN[2], " ")

		switch annotationName {
		case "@Router":
			c.router = args[0]
			c.method = args[1][1 : len(args[1])-1]
		case "@Success", "@Failure":
			var r response
			if len(args) > 0 {
				r.status = args[0]
			}
			if len(args) > 1 {
				r.kind = args[1]
			}
			if len(args) > 2 {
				r.model = args[2]
			}

			switch annotationName {
			case "@Success":
				c.successes = append(c.successes, r)
			case "@Failure":
				c.failures = append(c.failures, r)
			}
		case "@Param":
			p := parameter{
				name: args[0],
				kind: args[1],
			}
			c.parameters = append(c.parameters, p)
		case "@Summary":
			c.summary = annotationArgs
		case "@Description":
			if c.description != "" {
				c.description += "\n"
			}
			c.description += strings.TrimSpace(annotationArgs)
		case "@x-apidocgen":
			var ext struct {
				Skip bool `json:"skip"`
			}
			// An unparsable value leaves skip false, so the route is
			// treated as published and still needs a @Description.
			if json.Unmarshal([]byte(annotationArgs), &ext) == nil {
				c.skip = ext.Skip
			}
		case "@ID":
			c.id = annotationArgs
		case "@Tags":
			c.tags = annotationArgs
		case "@Security":
			c.security = annotationArgs
		case "@Accept":
			c.accept = annotationArgs
		case "@Produce":
			c.produce = annotationArgs
		}
	}
	return c
}

// SwaggerOption configures VerifySwaggerDefinitions.
type SwaggerOption func(*swaggerOptions)

type swaggerOptions struct {
	routePrefix           string
	descriptionExemptions []string
}

// WithSwaggerRoutePrefix prepends the given prefix to every route walked from
// the chi router. Use this when calling VerifySwaggerDefinitions with a
// subrouter (for example api.APIHandler at /api/v2) so that routes line up
// with the absolute paths used in @Router annotations.
func WithSwaggerRoutePrefix(prefix string) SwaggerOption {
	return func(o *swaggerOptions) {
		o.routePrefix = prefix
	}
}

// WithSwaggerDescriptionExemptions adds routes, formatted as
// "<method> <route>" (for example "get /api/v2/users"), that may omit
// @Description because they predate the requirement. Use it for routes whose
// swagger comments live outside the AGPL packages, which
// routesWithoutDescription already covers.
func WithSwaggerDescriptionExemptions(routes []string) SwaggerOption {
	return func(o *swaggerOptions) {
		o.descriptionExemptions = append(o.descriptionExemptions, routes...)
	}
}

func isExperimentalEndpoint(route string) bool {
	return strings.HasPrefix(route, "/api/v2/workspaceagents/me/experimental/")
}

// isLegacyAIBridgeAlias returns true for /api/v2/aibridge routes that are
// backward-compatibility aliases of /api/v2/ai-gateway. The swagger
// annotations live on the canonical /ai-gateway paths, so the legacy
// routes have no matching annotation and must be skipped.
func isLegacyAIBridgeAlias(route string) bool {
	return strings.HasPrefix(route, aibridge.AIBridgeRootPath+"/")
}

func VerifySwaggerDefinitions(t *testing.T, router chi.Router, swaggerComments []SwaggerComment, opts ...SwaggerOption) {
	cfg := swaggerOptions{}
	for _, opt := range opts {
		opt(&cfg)
	}

	assertUniqueRoutes(t, swaggerComments)
	assertSingleAnnotations(t, swaggerComments)
	assertDescriptionsDefined(t, swaggerComments, slices.Concat(routesWithoutDescription, cfg.descriptionExemptions))

	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		method = strings.ToLower(method)
		if route != "/" && strings.HasSuffix(route, "/") {
			route = route[:len(route)-1]
		}

		// chi.Walk yields routes relative to the router that
		// VerifySwaggerDefinitions was called with. Prepend the configured
		// mount prefix so routes match the absolute paths used in @Router
		// annotations.
		if cfg.routePrefix != "" {
			if route == "/" {
				route = cfg.routePrefix + "/"
			} else {
				route = cfg.routePrefix + route
			}
		}

		t.Run(method+" "+route, func(t *testing.T) {
			t.Parallel()

			// Wildcard routes break the swaggo parser, so we do not document
			// them.
			if strings.HasSuffix(route, "/*") {
				return
			}
			if isExperimentalEndpoint(route) {
				return
			}
			if isLegacyAIBridgeAlias(route) {
				return
			}

			c := findSwaggerCommentByMethodAndRoute(swaggerComments, method, route)
			assert.NotNil(t, c, "Missing @Router annotation")
			if c == nil {
				return // do not fail next assertion for this route
			}

			assertConsistencyBetweenRouteIDAndSummary(t, *c)
			assertSuccessOrFailureDefined(t, *c)
			assertRequiredAnnotations(t, *c)
			assertGoCommentFirst(t, *c)
			assertPathParametersDefined(t, *c)
			assertSecurityDefined(t, *c)
			assertAccept(t, *c)
			assertProduce(t, *c)
		})
		return nil
	})
	require.NoError(t, err, "chi.Walk should not fail")
}

func assertUniqueRoutes(t *testing.T, comments []SwaggerComment) {
	m := map[string]struct{}{}

	for _, c := range comments {
		key := c.method + " " + c.router
		_, alreadyDefined := m[key]
		assert.False(t, alreadyDefined, "defined route must be unique (method: %s, route: %s)", c.method, c.router)
		if !alreadyDefined {
			m[key] = struct{}{}
		}
	}
}

// descriptionExemptionLists names where the @Description exemptions live, for
// failure messages.
const descriptionExemptionLists = "routesWithoutDescription in coderd/coderdtest/swaggerdescriptions.go, or enterpriseRoutesWithoutDescription in enterprise/coderd/coderdenttest/swagger_test.go"

// assertDescriptionsDefined requires a @Description on every route that the
// API reference publishes. Routes in exemptions predate the requirement. The
// exemptions may only shrink: a listed route that gains a @Description, is
// hidden with @x-apidocgen, or no longer exists fails until it is removed
// from the list.
func assertDescriptionsDefined(t *testing.T, comments []SwaggerComment, exemptions []string) {
	t.Helper()

	exempt := make(map[string]bool, len(exemptions))
	for _, route := range exemptions {
		assert.False(t, exempt[route], "%s is listed more than once in %s", route, descriptionExemptionLists)
		exempt[route] = true
	}

	commented := make(map[string]bool, len(comments))
	for _, c := range comments {
		key := c.method + " " + c.router
		commented[key] = true
		switch {
		case c.skip:
			assert.False(t, exempt[key], "%s is hidden with @x-apidocgen, so remove it from %s", key, descriptionExemptionLists)
		case exempt[key]:
			assert.Empty(t, c.description, "%s now has a @Description, so remove it from %s", key, descriptionExemptionLists)
		default:
			assert.NotEmpty(t, c.description, "%s needs a @Description that says what the route does and when to use it, or @x-apidocgen {\"skip\": true} if the route is not published", key)
		}
	}

	for route := range exempt {
		assert.True(t, commented[route], "%s has no swagger comment, so remove it from %s", route, descriptionExemptionLists)
	}
}

var uniqueAnnotations = []string{"@ID", "@Summary", "@Tags", "@Router"}

func assertSingleAnnotations(t *testing.T, comments []SwaggerComment) {
	for _, comment := range comments {
		counters := map[string]int{}

		for _, line := range comment.raw {
			splitN := strings.SplitN(strings.TrimSpace(line.Text), " ", 3)
			if len(splitN) < 2 {
				continue // comment prefix without any content
			}

			if !strings.HasPrefix(splitN[1], "@") {
				continue // not a swagger annotation
			}

			annotation := splitN[1]
			if _, ok := counters[annotation]; !ok {
				counters[annotation] = 0
			}
			counters[annotation]++
		}

		for _, annotation := range uniqueAnnotations {
			v := counters[annotation]
			assert.Equal(t, 1, v, "%s annotation for route %s must be defined only once", annotation, comment.router)
		}
	}
}

func findSwaggerCommentByMethodAndRoute(comments []SwaggerComment, method, route string) *SwaggerComment {
	for _, c := range comments {
		if c.method == method && c.router == route {
			return &c
		}
	}
	return nil
}

var nonAlphanumericRegex = regexp.MustCompile(`[^a-zA-Z0-9-]+`)

func assertConsistencyBetweenRouteIDAndSummary(t *testing.T, comment SwaggerComment) {
	exp := strings.ToLower(comment.summary)
	exp = strings.ReplaceAll(exp, " ", "-")
	exp = nonAlphanumericRegex.ReplaceAllString(exp, "")

	assert.Equal(t, exp, comment.id, "Router ID must match summary")
}

func assertSuccessOrFailureDefined(t *testing.T, comment SwaggerComment) {
	assert.True(t, len(comment.successes) > 0 || len(comment.failures) > 0, "At least one @Success or @Failure annotation must be defined")
}

func assertRequiredAnnotations(t *testing.T, comment SwaggerComment) {
	assert.NotEmpty(t, comment.id, "@ID must be defined")
	assert.NotEmpty(t, comment.summary, "@Summary must be defined")
	assert.NotEmpty(t, comment.tags, "@Tags must be defined")
	assert.NotEmpty(t, comment.router, "@Router must be defined")
}

func assertGoCommentFirst(t *testing.T, comment SwaggerComment) {
	var inSwaggerBlock bool

	for _, line := range comment.raw {
		text := strings.TrimSpace(line.Text)

		if inSwaggerBlock {
			if text != "//" && !strings.HasPrefix(text, "// @") && !strings.HasPrefix(text, "// nolint:") && !strings.HasPrefix(text, "//nolint:") {
				assert.Fail(t, "Go function comment must be placed before swagger comments")
				return
			}
		}
		if strings.HasPrefix(text, "// @Summary") {
			inSwaggerBlock = true
		}
	}
}

var urlParameterRegexp = regexp.MustCompile(`{[^{}]*}`)

func assertPathParametersDefined(t *testing.T, comment SwaggerComment) {
	matches := urlParameterRegexp.FindAllString(comment.router, -1)
	if matches == nil {
		return // router does not require any parameters
	}

	for _, m := range matches {
		var matched bool
		for _, p := range comment.parameters {
			if p.kind == "path" && "{"+p.name+"}" == m {
				matched = true
				break
			}
		}

		if !matched {
			assert.Failf(t, "Missing @Param annotation", "Path parameter: %s", m)
		}
	}
}

func assertSecurityDefined(t *testing.T, comment SwaggerComment) {
	authorizedSecurityTags := []string{
		"CoderSessionToken",
		"CoderProvisionerKey",
		"AIGatewayKey",
	}

	if comment.router == "/api/v2/updatecheck" ||
		comment.router == "/api/v2/buildinfo" ||
		comment.router == "/api/v2/" ||
		comment.router == "/api/v2/auth/scopes" ||
		comment.router == "/api/v2/users/login" ||
		comment.router == "/api/v2/users/otp/request" ||
		comment.router == "/api/v2/users/otp/change-password" ||
		comment.router == "/api/v2/init-script/{os}/{arch}" ||
		comment.router == "/api/v2/chats/files/{file}/download" ||
		comment.router == "/api/v2/csp/reports" ||
		comment.router == "/api/v2/derp-map" ||
		comment.router == "/api/v2/entitlements" ||
		comment.router == "/api/v2/users/authmethods" ||
		comment.router == "/api/v2/users/first" ||
		comment.router == "/api/v2/users/oauth2/github/callback" ||
		comment.router == "/api/v2/users/oauth2/github/device" ||
		comment.router == "/api/v2/users/oidc/callback" ||
		comment.router == "/api/v2/users/validate-password" ||
		comment.router == "/api/v2/workspaceagents/aws-instance-identity" ||
		comment.router == "/api/v2/workspaceagents/azure-instance-identity" ||
		comment.router == "/api/v2/workspaceagents/google-instance-identity" {
		// These routes don't take a session token, so they declare no @Security.
		assert.Emptyf(t, comment.security, "%s doesn't take a session token, so it must not declare @Security", comment.router)
		return
	}
	if comment.router == "/api/v2/ai-gateway/serve" {
		assert.Equal(t, "AIGatewayKey", comment.security, "@Security must be AIGatewayKey")
		return
	}

	assert.Containsf(t, authorizedSecurityTags, comment.security, "@Security must be either of these options: %v", authorizedSecurityTags)
}

func assertAccept(t *testing.T, comment SwaggerComment) {
	var hasRequestBody bool
	for _, c := range comment.parameters {
		if c.name == "request" && c.kind == "body" ||
			c.name == "file" && c.kind == "formData" {
			hasRequestBody = true
			break
		}
	}

	var hasAccept bool
	if comment.accept != "" {
		hasAccept = true
	}

	if comment.method == "get" {
		assert.Empty(t, comment.accept, "GET route does not require the @Accept annotation")
		assert.False(t, hasRequestBody, "GET route does not require the request body")
	} else {
		assert.False(t, hasRequestBody && !hasAccept, "Route with the request body requires the @Accept annotation")
		assert.False(t, !hasRequestBody && hasAccept, "Route with @Accept annotation requires the request body or file formData parameter")
	}
}

var allowedProduceTypes = []string{"json", "text/event-stream", "text/html", "text/plain"}

func assertProduce(t *testing.T, comment SwaggerComment) {
	var hasResponseModel bool
	for _, r := range comment.successes {
		if r.model != "" {
			hasResponseModel = true
			break
		}
	}

	if hasResponseModel {
		assert.True(t, comment.produce != "", "Route must have @Produce annotation as it responds with a model structure")
		assert.Contains(t, allowedProduceTypes, comment.produce, "@Produce value is limited to specific types: %s", strings.Join(allowedProduceTypes, ","))
	} else {
		if (comment.router == "/api/v2/workspaceagents/me/app-health" && comment.method == "post") ||
			(comment.router == "/api/v2/workspaceagents/me/startup" && comment.method == "post") ||
			(comment.router == "/api/v2/workspaceagents/me/startup/logs" && comment.method == "patch") ||
			(comment.router == "/api/v2/licenses/{id}" && comment.method == "delete") ||
			(comment.router == "/api/v2/debug/coordinator" && comment.method == "get") ||
			(comment.router == "/api/v2/debug/tailnet" && comment.method == "get") ||
			(comment.router == "/api/v2/workspaces/{workspace}/acl" && comment.method == "patch") ||
			(comment.router == "/api/v2/init-script/{os}/{arch}" && comment.method == "get") ||
			(comment.router == "/api/v2/organizations/{organization}/ai/spend/export" && comment.method == "get") ||
			(comment.router == "/api/v2/templatebuilder/compose" && comment.method == "post") ||
			(comment.router == "/api/v2/chats/files/{file}" && comment.method == "get") ||
			(comment.router == "/api/v2/chats/files/{file}/download" && comment.method == "get") {
			return // Exception: HTTP 200 is returned without a response model
		}

		assert.Truef(t, comment.produce == "", "Response model is undefined, so we can't predict the content type: %v", comment)
	}
}
