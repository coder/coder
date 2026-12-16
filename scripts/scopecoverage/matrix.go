package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/coderdtest/authzcov"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/scripts/scopecoverage/static"
)

// Scope support statuses of an operation.
const (
	ScopeCovered    = "covered"
	ScopePartial    = "partial"
	ScopeUncovered  = "uncovered"
	ScopeUnenforced = "unenforced"
	ScopeNA         = "n/a"
	ScopeUnknown    = "unknown"
)

// Method match statuses of an operation.
const (
	MethodMatch         = "match"
	MethodMismatch      = "mismatch"
	MethodCustom        = "custom"
	MethodReadOnlyWrite = "read-only-write"
	MethodNotApplicable = "n/a"
)

// Confidence says which sources the required pairs of an operation rest on.
const (
	ConfidenceBoth     = "both"
	ConfidenceRecorded = "recorded"
	ConfidenceStatic   = "static"
	ConfidenceNone     = "none"
)

const (
	sourceRecorded = "recorded"
	sourceStatic   = "static"
	sourceBoth     = "both"

	sessionTokenSecurity = "CoderSessionToken"
)

// Action classes used to compare an action with an HTTP method.
const (
	ClassRead   = "read"
	ClassCreate = "create"
	ClassUpdate = "update"
	ClassDelete = "delete"
	ClassCustom = "custom"
)

// actionClasses assigns every RBAC action to a class. A test fails when
// policy.RBACPermissions gains an action that is missing here.
var actionClasses = map[policy.Action]string{
	policy.ActionRead:         ClassRead,
	policy.ActionReadPersonal: ClassRead,
	policy.ActionReadSecret:   ClassRead,
	policy.ActionViewInsights: ClassRead,

	policy.ActionCreate:      ClassCreate,
	policy.ActionCreateAgent: ClassCreate,

	policy.ActionUpdate:         ClassUpdate,
	policy.ActionUpdatePersonal: ClassUpdate,
	policy.ActionUpdateAgent:    ClassUpdate,

	policy.ActionDelete:      ClassDelete,
	policy.ActionDeleteAgent: ClassDelete,

	policy.ActionUse:                ClassCustom,
	policy.ActionSSH:                ClassCustom,
	policy.ActionApplicationConnect: ClassCustom,
	policy.ActionWorkspaceStart:     ClassCustom,
	policy.ActionWorkspaceStop:      ClassCustom,
	policy.ActionAssign:             ClassCustom,
	policy.ActionUnassign:           ClassCustom,
	policy.ActionShare:              ClassCustom,
}

// methodClasses maps a mutating HTTP method to the action class it implies.
var methodClasses = map[string]string{
	"post":   ClassCreate,
	"put":    ClassUpdate,
	"patch":  ClassUpdate,
	"delete": ClassDelete,
}

// otherAuthPrefixes lists paths that swagger annotates with the session token
// scheme but that authenticate with another credential, which has no API key
// scope.
var otherAuthPrefixes = map[string]string{
	"/api/v2/workspaceagents/me/":                      "agent token",
	"/api/v2/workspaceagents/aws-instance-identity":    "instance identity",
	"/api/v2/workspaceagents/azure-instance-identity":  "instance identity",
	"/api/v2/workspaceagents/google-instance-identity": "instance identity",
	"/api/v2/workspaceproxies/me/":                     "workspace proxy token",
}

// Pair is one resource:action an operation requires.
type Pair struct {
	Resource string `json:"resource"`
	Action   string `json:"action"`
	Class    string `json:"class"`
	// External is true when an API key can request a scope granting the pair.
	External bool `json:"external"`
	// Source is recorded, static, or both.
	Source string `json:"source"`
	// Share is the fraction of successful recorded requests that made the
	// check. It is 1 for a pair known only from static analysis.
	Share float64 `json:"share"`
	// Conditional is true when only some successful requests made the check:
	// it depends on the data or is an optional probe.
	Conditional bool `json:"conditional,omitempty"`
	// Filter is true when the check is applied as a list filter, so a key
	// without the scope gets fewer results rather than an error.
	Filter bool `json:"filter,omitempty"`
}

// Name returns the pair in scope notation.
func (p Pair) Name() string { return p.Resource + ":" + p.Action }

// Operation is one row of the matrix.
type Operation struct {
	Tag         string `json:"tag"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	OperationID string `json:"operation_id"`
	Summary     string `json:"summary"`
	Security    string `json:"security"`
	// APIKey is true when the operation authenticates with an API key, so
	// scopes apply to it.
	APIKey bool `json:"api_key"`

	Required []Pair `json:"required"`
	// System lists checks made as a system subject. Scopes do not limit them.
	System []string `json:"system,omitempty"`
	// StaticOnly lists checks static analysis reaches that no recorded
	// request made: branches tests do not take, or analysis noise.
	StaticOnly []string `json:"static_only,omitempty"`
	// Denied lists checks that were refused in requests that still succeeded.
	Denied []string `json:"denied,omitempty"`

	MissingScopes []string `json:"missing_scopes,omitempty"`
	// Composites lists the composite scopes that grant every required pair.
	Composites []string `json:"composites,omitempty"`

	ScopeStatus  string `json:"scope_status"`
	MethodStatus string `json:"method_status"`
	Confidence   string `json:"confidence"`

	Handler    string   `json:"handler,omitempty"`
	OKRequests int      `json:"ok_requests"`
	Unresolved []string `json:"unresolved,omitempty"`
}

// CatalogResource is the scope catalog entry of one RBAC resource.
type CatalogResource struct {
	Resource string          `json:"resource"`
	Wildcard bool            `json:"wildcard"`
	Actions  []CatalogAction `json:"actions"`
}

// CatalogAction is one action of a resource and how a key can obtain it.
type CatalogAction struct {
	Action string `json:"action"`
	// Explicit is true when `resource:action` itself is requestable.
	Explicit bool `json:"explicit"`
	// External is true when the pair is requestable directly or through the
	// resource wildcard.
	External bool `json:"external"`
	// Composites lists the composite scopes that include the pair.
	Composites []string `json:"composites,omitempty"`
	// Operations counts the API key operations that require the pair.
	Operations int `json:"operations"`
}

// Matrix is the full report.
type Matrix struct {
	GeneratedAt string            `json:"generated_at"`
	Commit      string            `json:"commit"`
	Operations  []Operation       `json:"operations"`
	Catalog     []CatalogResource `json:"catalog"`
	// UnmatchedRoutes lists recorded routes with no swagger operation.
	UnmatchedRoutes []string `json:"unmatched_routes,omitempty"`
	// RecordedFiles is the number of recording files read.
	RecordedFiles int `json:"recorded_files"`
}

// swaggerOperation is the part of an OpenAPI 2.0 operation the matrix uses.
type swaggerOperation struct {
	Tags        []string              `json:"tags"`
	Summary     string                `json:"summary"`
	OperationID string                `json:"operationId"`
	Security    []map[string][]string `json:"security"`
}

type swaggerDoc struct {
	Paths map[string]map[string]json.RawMessage `json:"paths"`
}

var httpMethods = []string{"get", "head", "post", "put", "patch", "delete", "options"}

func loadSwagger(path string) ([]Operation, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, xerrors.Errorf("read swagger: %w", err)
	}
	var doc swaggerDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, xerrors.Errorf("parse swagger: %w", err)
	}
	var ops []Operation
	for route, methods := range doc.Paths {
		for method, body := range methods {
			if !slices.Contains(httpMethods, method) {
				continue
			}
			var op swaggerOperation
			if err := json.Unmarshal(body, &op); err != nil {
				return nil, xerrors.Errorf("parse %s %s: %w", method, route, err)
			}
			out := Operation{
				Tag:         "Untagged",
				Method:      method,
				Path:        route,
				OperationID: op.OperationID,
				Summary:     op.Summary,
				Security:    "none",
			}
			if len(op.Tags) > 0 {
				out.Tag = op.Tags[0]
			}
			for _, requirement := range op.Security {
				for scheme := range requirement {
					out.Security = scheme
				}
			}
			out.APIKey = out.Security == sessionTokenSecurity
			for prefix, auth := range otherAuthPrefixes {
				if strings.HasPrefix(route, prefix) {
					out.APIKey = false
					out.Security = auth
				}
			}
			ops = append(ops, out)
		}
	}
	sort.Slice(ops, func(i, j int) bool {
		if ops[i].Tag != ops[j].Tag {
			return ops[i].Tag < ops[j].Tag
		}
		if ops[i].Path != ops[j].Path {
			return ops[i].Path < ops[j].Path
		}
		return ops[i].Method < ops[j].Method
	})
	return ops, nil
}

var routeParamRE = regexp.MustCompile(`\{[^}]*\}`)

// routeKey identifies an operation across swagger and chi, whose parameter
// names and trailing slashes can differ.
func routeKey(method, route string) string {
	route = routeParamRE.ReplaceAllString(route, "{}")
	if len(route) > 1 {
		route = strings.TrimRight(route, "/")
	}
	return strings.ToLower(method) + " " + route
}

type pairKey struct {
	resource string
	action   string
}

func (k pairKey) String() string { return k.resource + ":" + k.action }

type recordedPair struct {
	requests int
	// direct counts requests that made the check with Authorize rather than
	// only preparing a filter.
	direct int
}

// recordedRoute is everything recorded for one operation.
type recordedRoute struct {
	route      string
	okRequests int
	user       map[pairKey]*recordedPair
	system     map[pairKey]struct{}
	denied     map[pairKey]struct{}
}

// loadRecorded reads every recording file in dir. A missing dir is not an
// error: the matrix then rests on static analysis alone.
func loadRecorded(dir string) (map[string]*recordedRoute, int, error) {
	routes := make(map[string]*recordedRoute)
	if dir == "" {
		return routes, 0, nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, 0, xerrors.Errorf("list recordings: %w", err)
	}
	for _, name := range files {
		if err := loadRecordedFile(name, routes); err != nil {
			return nil, 0, xerrors.Errorf("read %s: %w", name, err)
		}
	}
	return routes, len(files), nil
}

func loadRecordedFile(name string, routes map[string]*recordedRoute) error {
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<26)
	for scanner.Scan() {
		var record authzcov.Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return err
		}
		addRecord(routes, record)
	}
	return scanner.Err()
}

func addRecord(routes map[string]*recordedRoute, record authzcov.Record) {
	// A failed request stops at the first refusal or error, so it does not
	// show the full set of checks. Only successful requests count.
	if !record.OK {
		return
	}
	key := routeKey(record.Method, record.Route)
	route, ok := routes[key]
	if !ok {
		route = &recordedRoute{
			route:  record.Route,
			user:   make(map[pairKey]*recordedPair),
			system: make(map[pairKey]struct{}),
			denied: make(map[pairKey]struct{}),
		}
		routes[key] = route
	}
	route.okRequests += record.Requests

	// A pair can appear both as a direct and as a prepared check in the same
	// requests; count the requests once.
	type seen struct{ requests, direct int }
	perPair := make(map[pairKey]*seen)
	for _, check := range record.Checks {
		pair := pairKey{resource: check.Resource, action: check.Action}
		if check.SubjectType != string(rbac.SubjectTypeUser) {
			route.system[pair] = struct{}{}
			continue
		}
		if !check.Authorized {
			route.denied[pair] = struct{}{}
			continue
		}
		s, ok := perPair[pair]
		if !ok {
			s = &seen{}
			perPair[pair] = s
		}
		s.requests = max(s.requests, check.Requests)
		if !check.Prepared {
			s.direct = max(s.direct, check.Requests)
		}
	}
	for pair, s := range perPair {
		p, ok := route.user[pair]
		if !ok {
			p = &recordedPair{}
			route.user[pair] = p
		}
		p.requests += s.requests
		p.direct += s.direct
	}
}

// catalog answers which pairs an API key can request.
type catalog struct {
	external   map[string]struct{}
	composites map[string]map[pairKey]struct{}
}

func newCatalog() catalog {
	c := catalog{
		external:   make(map[string]struct{}),
		composites: make(map[string]map[pairKey]struct{}),
	}
	for _, name := range rbac.ExternalScopeNames() {
		c.external[name] = struct{}{}
	}
	for _, name := range rbac.CompositeScopeNames() {
		if !rbac.IsExternalScope(rbac.ScopeName(name)) {
			continue
		}
		perms, ok := rbac.CompositeSitePermissions(rbac.ScopeName(name))
		if !ok {
			continue
		}
		grants := make(map[pairKey]struct{}, len(perms))
		for _, perm := range perms {
			grants[pairKey{resource: perm.ResourceType, action: string(perm.Action)}] = struct{}{}
		}
		c.composites[name] = grants
	}
	return c
}

// explicit reports whether `resource:action` itself is requestable.
func (c catalog) explicit(pair pairKey) bool {
	_, ok := c.external[pair.String()]
	return ok
}

// wildcard reports whether `resource:*` is requestable.
func (c catalog) wildcard(resource string) bool {
	_, ok := c.external[resource+":"+policy.WildcardSymbol]
	return ok
}

// isExternal reports whether a low-level scope grants the pair.
func (c catalog) isExternal(pair pairKey) bool {
	return c.explicit(pair) || c.wildcard(pair.resource)
}

// compositesWith returns the composite scopes that include the pair.
func (c catalog) compositesWith(pair pairKey) []string {
	var names []string
	for name, grants := range c.composites {
		if grantsPair(grants, pair) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func grantsPair(grants map[pairKey]struct{}, pair pairKey) bool {
	for _, candidate := range []pairKey{
		pair,
		{resource: pair.resource, action: policy.WildcardSymbol},
		{resource: policy.WildcardSymbol, action: pair.action},
		{resource: policy.WildcardSymbol, action: policy.WildcardSymbol},
	} {
		if _, ok := grants[candidate]; ok {
			return true
		}
	}
	return false
}

// compositesCovering returns the composite scopes that grant every pair.
func (c catalog) compositesCovering(pairs []Pair) []string {
	if len(pairs) == 0 {
		return nil
	}
	var names []string
	for name, grants := range c.composites {
		all := true
		for _, pair := range pairs {
			if !grantsPair(grants, pairKey{resource: pair.Resource, action: pair.Action}) {
				all = false
				break
			}
		}
		if all {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func classOf(action string) string {
	if class, ok := actionClasses[policy.Action(action)]; ok {
		return class
	}
	return ClassCustom
}

// coreShare is the fraction of successful requests that must make a check
// for it to count as what the operation requires.
const coreShare = 0.5

// corePairs returns the pairs most recorded requests needed. A pair seen in a
// minority of requests is either data dependent (a dormant workspace, an
// optional field) or an optional probe ("may the caller also edit this"), so
// it does not decide a status unless nothing else is known.
func corePairs(required []Pair) []Pair {
	core := make([]Pair, 0, len(required))
	for _, pair := range required {
		if pair.Share >= coreShare {
			core = append(core, pair)
		}
	}
	if len(core) == 0 {
		return required
	}
	return core
}

// scopeStatus classifies how well the scope catalog covers an operation that
// authenticates with an API key. An operation with no required pair gets
// whenEmpty, because what that means depends on the source: recorded requests
// see every check, so none is a finding, while static analysis does not
// follow middleware, so none proves nothing.
func scopeStatus(required []Pair, whenEmpty string) string {
	if len(required) == 0 {
		return whenEmpty
	}
	core := corePairs(required)
	external := 0
	for _, pair := range core {
		if pair.External {
			external++
		}
	}
	switch external {
	case len(core):
		return ScopeCovered
	case 0:
		return ScopeUncovered
	default:
		return ScopePartial
	}
}

func classSet(pairs []Pair) map[string]bool {
	classes := make(map[string]bool)
	for _, pair := range pairs {
		classes[pair.Class] = true
	}
	return classes
}

// methodStatus compares the classes of the required actions with the HTTP
// method. A GET is judged on its core pairs, because a write that a minority
// of requests make is a probe or a side effect rather than what the GET is
// for. A mutating method is judged on every pair, because its write is often
// reached by only some requests.
func methodStatus(method string, required []Pair) string {
	if len(required) == 0 {
		return MethodNotApplicable
	}
	expected, mutating := methodClasses[strings.ToLower(method)]
	classes := classSet(required)
	if !mutating {
		classes = classSet(corePairs(required))
	}
	writes := classes[ClassCreate] || classes[ClassUpdate] || classes[ClassDelete]

	switch {
	case mutating && classes[expected]:
		return MethodMatch
	case writes:
		return MethodMismatch
	case classes[ClassCustom]:
		return MethodCustom
	case mutating:
		return MethodReadOnlyWrite
	default:
		return MethodMatch
	}
}

func sortedPairNames[V any](pairs map[pairKey]V) []string {
	names := make([]string, 0, len(pairs))
	for pair := range pairs {
		names = append(names, pair.String())
	}
	sort.Strings(names)
	return names
}

// buildMatrix joins the swagger operations with the recorded and static
// checks and classifies each one.
func buildMatrix(ops []Operation, recorded map[string]*recordedRoute, analysis *static.Result) *Matrix {
	cat := newCatalog()

	staticOps := make(map[string]static.Operation)
	if analysis != nil {
		for _, op := range analysis.Operations {
			staticOps[routeKey(op.Method, op.Path)] = op
		}
	}

	matched := make(map[string]struct{})
	usage := make(map[pairKey]int)
	for i := range ops {
		op := &ops[i]
		key := routeKey(op.Method, op.Path)

		staticUser := make(map[pairKey]struct{})
		staticSystem := make(map[pairKey]struct{})
		sop, analyzed := staticOps[key]
		if analyzed {
			op.Handler = sop.Handler
			op.Unresolved = sop.Unresolved
			for _, check := range sop.Checks {
				pair := pairKey{resource: check.Resource, action: check.Action}
				if check.System {
					staticSystem[pair] = struct{}{}
				} else {
					staticUser[pair] = struct{}{}
				}
			}
		}

		rec, isRecorded := recorded[key]
		if isRecorded {
			matched[key] = struct{}{}
		}
		isRecorded = isRecorded && rec.okRequests > 0

		system := make(map[pairKey]struct{})
		required := make(map[pairKey]Pair)
		switch {
		case isRecorded:
			op.OKRequests = rec.okRequests
			for pair, seen := range rec.user {
				source := sourceRecorded
				if _, ok := staticUser[pair]; ok {
					source = sourceBoth
				}
				required[pair] = Pair{
					Source:      source,
					Share:       float64(seen.requests) / float64(rec.okRequests),
					Conditional: seen.requests < rec.okRequests,
					Filter:      seen.direct == 0,
				}
			}
			for pair := range rec.system {
				system[pair] = struct{}{}
			}
			op.Denied = sortedPairNames(rec.denied)
			staticOnly := make(map[pairKey]struct{})
			for pair := range staticUser {
				if _, ok := required[pair]; !ok {
					staticOnly[pair] = struct{}{}
				}
			}
			op.StaticOnly = sortedPairNames(staticOnly)
			op.Confidence = ConfidenceRecorded
			if analyzed && sameWrites(rec.user, staticUser) {
				op.Confidence = ConfidenceBoth
			}
		case analyzed:
			for pair := range staticUser {
				required[pair] = Pair{Source: sourceStatic, Share: 1}
			}
			for pair := range staticSystem {
				system[pair] = struct{}{}
			}
			op.Confidence = ConfidenceStatic
		default:
			op.Confidence = ConfidenceNone
		}

		op.Required = make([]Pair, 0, len(required))
		for key, pair := range required {
			pair.Resource = key.resource
			pair.Action = key.action
			pair.Class = classOf(key.action)
			pair.External = cat.isExternal(key)
			op.Required = append(op.Required, pair)
		}
		sort.Slice(op.Required, func(i, j int) bool { return op.Required[i].Name() < op.Required[j].Name() })
		op.System = sortedPairNames(system)

		if !op.APIKey {
			// Scopes do not apply, so neither status means anything.
			op.ScopeStatus = ScopeNA
			op.MethodStatus = MethodNotApplicable
			continue
		}
		whenEmpty := ScopeUnknown
		if isRecorded {
			whenEmpty = ScopeUnenforced
		}
		op.ScopeStatus = scopeStatus(op.Required, whenEmpty)
		op.MethodStatus = methodStatus(op.Method, op.Required)
		for _, pair := range op.Required {
			usage[pairKey{resource: pair.Resource, action: pair.Action}]++
		}
		core := corePairs(op.Required)
		for _, pair := range core {
			if !pair.External {
				op.MissingScopes = append(op.MissingScopes, pair.Name())
			}
		}
		op.Composites = cat.compositesCovering(core)
	}

	m := &Matrix{Operations: ops, Catalog: buildCatalog(cat, usage)}
	for name := range recorded {
		if _, ok := matched[name]; !ok {
			m.UnmatchedRoutes = append(m.UnmatchedRoutes, name)
		}
	}
	sort.Strings(m.UnmatchedRoutes)
	return m
}

// sameWrites reports whether recorded and static analysis agree on every
// check that is not read class. Reads are left out because router middleware,
// which static analysis does not follow, mostly reads.
func sameWrites(recorded map[pairKey]*recordedPair, analyzed map[pairKey]struct{}) bool {
	writes := func(pair pairKey) bool { return classOf(pair.action) != ClassRead }
	for pair := range recorded {
		if !writes(pair) {
			continue
		}
		if _, ok := analyzed[pair]; !ok {
			return false
		}
	}
	for pair := range analyzed {
		if !writes(pair) {
			continue
		}
		if _, ok := recorded[pair]; !ok {
			return false
		}
	}
	return true
}

func buildCatalog(cat catalog, usage map[pairKey]int) []CatalogResource {
	resources := make([]CatalogResource, 0, len(policy.RBACPermissions))
	for resource, def := range policy.RBACPermissions {
		if resource == policy.WildcardSymbol {
			continue
		}
		entry := CatalogResource{Resource: resource, Wildcard: cat.wildcard(resource)}
		for action := range def.Actions {
			pair := pairKey{resource: resource, action: string(action)}
			entry.Actions = append(entry.Actions, CatalogAction{
				Action:     string(action),
				Explicit:   cat.explicit(pair),
				External:   cat.isExternal(pair),
				Composites: cat.compositesWith(pair),
				Operations: usage[pair],
			})
		}
		sort.Slice(entry.Actions, func(i, j int) bool { return entry.Actions[i].Action < entry.Actions[j].Action })
		resources = append(resources, entry)
	}
	sort.Slice(resources, func(i, j int) bool { return resources[i].Resource < resources[j].Resource })
	return resources
}
