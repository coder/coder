package rbac

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ammario/tlru"
	"github.com/google/uuid"
	"github.com/open-policy-agent/opa/ast"
	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/rbac/regosql"
	"github.com/coder/coder/v2/coderd/rbac/regosql/sqltypes"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/coderd/util/slice"
)

type AuthCall struct {
	Actor  Subject
	Action policy.Action
	Object Object
}

// hashCacheKey hashes builtInRolesVersion together with all supplied JSON
// values so that ReloadBuiltinRoles invalidates cached entries. Returns false
// if encoding fails so callers bypass the cache rather than colliding keys.
//
// Expanded roles are hashed with their permissions, in order, so a role must
// encode the same way every time it is built or its checks never hit.
func hashCacheKey(values ...any) ([32]byte, bool) {
	var hashOut [32]byte
	hash := sha256.New()

	var verBuf [8]byte
	binary.LittleEndian.PutUint64(verBuf[:], builtInRolesVersion.Load())
	if _, err := hash.Write(verBuf[:]); err != nil {
		return hashOut, false
	}

	// We use JSON for the forward security benefits if the rbac structs are
	// modified without consideration for the caching layer.
	enc := json.NewEncoder(hash)
	for _, v := range values {
		if err := enc.Encode(v); err != nil {
			return hashOut, false
		}
	}

	copy(hashOut[:], hash.Sum(nil))
	return hashOut, true
}

// hashAuthorizeCall guarantees a unique hash for a given auth call.
// If two hashes are equal, then the result of a given authorize() call
// will be the same.
func hashAuthorizeCall(actor Subject, action policy.Action, object Object) ([32]byte, bool) {
	return hashCacheKey(actor, action, object)
}

// hashAlwaysAllowedCall hashes an AlwaysAllowed call input together with the
// built-in roles version so that ReloadBuiltinRoles invalidates cached entries.
func hashAlwaysAllowedCall(actor Subject, action policy.Action, objectType string) ([32]byte, bool) {
	return hashCacheKey(actor, action, objectType)
}

// hasPositiveSitePermission reports whether any expanded role on subject grants
// a non-negated site-level permission matching action and objectType. In
// policy.rego, user, org, org-member, and ACL rules all inspect unknown object
// fields during partial evaluation and can never yield an empty residual, so a
// subject without a matching positive site permission can never be
// unconditionally allowed.
func hasPositiveSitePermission(subject Subject, action policy.Action, objectType string) (bool, error) {
	if subject.Roles == nil {
		return false, xerrors.Errorf("subject must have roles")
	}
	roles, err := subject.Roles.Expand()
	if err != nil {
		return false, xerrors.Errorf("expand roles: %w", err)
	}
	for _, role := range roles {
		for _, perm := range role.Site {
			if perm.Negate {
				continue
			}
			if (perm.ResourceType == policy.WildcardSymbol || perm.ResourceType == objectType) &&
				(perm.Action == policy.WildcardSymbol || perm.Action == action) {
				return true, nil
			}
		}
	}
	return false, nil
}

// SubjectType represents the type of subject in the RBAC system.
type SubjectType string

const (
	SubjectTypeUser                         SubjectType = "user"
	SubjectTypeProvisionerd                 SubjectType = "provisionerd"
	SubjectTypeAutostart                    SubjectType = "autostart"
	SubjectTypeConnectionLogger             SubjectType = "connection_logger"
	SubjectTypeJobReaper                    SubjectType = "job_reaper"
	SubjectTypeResourceMonitor              SubjectType = "resource_monitor"
	SubjectTypeCryptoKeyRotator             SubjectType = "crypto_key_rotator"
	SubjectTypeCryptoKeyReader              SubjectType = "crypto_key_reader"
	SubjectTypePrebuildsOrchestrator        SubjectType = "prebuilds_orchestrator"
	SubjectTypeSystemReadProvisionerDaemons SubjectType = "system_read_provisioner_daemons"
	SubjectTypeSystemRestricted             SubjectType = "system_restricted"
	SubjectTypeSystemOAuth                  SubjectType = "system_oauth"
	SubjectTypeAPIKeyRevoker                SubjectType = "api_key_revoker"   // #nosec G101, not a credential.
	SubjectTypeChatdKeyMinter               SubjectType = "chatd_key_minter"  // #nosec G101, not a credential.
	SubjectTypeChatdTokenOwner              SubjectType = "chatd_token_owner" // #nosec G101, not a credential.
	SubjectTypeChatAutomationCounter        SubjectType = "chat_automation_counter"
	SubjectTypeNotifier                     SubjectType = "notifier"
	SubjectTypeSubAgentAPI                  SubjectType = "sub_agent_api"
	SubjectTypeFileReader                   SubjectType = "file_reader"
	SubjectTypeUsagePublisher               SubjectType = "usage_publisher"
	SubjectAibridged                        SubjectType = "aibridged"
	SubjectTypeDBPurge                      SubjectType = "dbpurge"
	SubjectTypeBoundaryUsageTracker         SubjectType = "boundary_usage_tracker"
	SubjectTypeWorkspaceBuilder             SubjectType = "workspace_builder"
	SubjectTypeChatd                        SubjectType = "chatd"
	SubjectTypeAIProviderMetadataReader     SubjectType = "ai_provider_metadata_reader"
	SubjectTypeSCIMProvisioner              SubjectType = "scim_provisioner"
	SubjectTypeExternalAuthCoordinator      SubjectType = "external_auth_coordinator"
	SubjectTypeWorkspaceSecretManager       SubjectType = "workspace_secret_manager"
)

const (
	SubjectTypeFileReaderID = "acbf0be6-6fed-47b6-8c43-962cb5cab994"
)

// Subject is a struct that contains all the elements of a subject in an rbac
// authorize.
type Subject struct {
	// FriendlyName is entirely optional and is used for logging and debugging
	// It is not used in any functional way.
	// It is usually the "username" of the user, but it can be the name of the
	// external workspace proxy or other service type actor.
	FriendlyName string

	// Email is entirely optional and is used for logging and debugging
	// It is not used in any functional way.
	Email string

	// Type indicates what kind of subject this is (user, system, provisioner, etc.)
	// It is not used in any functional way, only for logging.
	Type SubjectType

	ID     string
	Roles  ExpandableRoles
	Groups []string
	Scope  ExpandableScope

	// cachedASTValue is the cached ast value for this subject.
	cachedASTValue ast.Value
}

// RegoValueOk is only used for unit testing. There is no easy way
// to get the error for the unexported method, and this is intentional.
// Failed rego values can default to the backup json marshal method,
// so errors are not fatal. Unit tests should be aware when the custom
// rego marshaller fails.
func (s Subject) RegoValueOk() error {
	tmp := s
	_, err := tmp.regoValue()
	return err
}

// WithCachedASTValue can be called if the subject is static. This will compute
// the ast value once and cache it for future calls.
func (s Subject) WithCachedASTValue() Subject {
	tmp := s
	v, err := tmp.regoValue()
	if err == nil {
		tmp.cachedASTValue = v
	}
	return tmp
}

func (s Subject) Equal(b Subject) bool {
	if s.ID != b.ID {
		return false
	}

	if !slice.SameElements(s.Groups, b.Groups) {
		return false
	}

	if !slice.SameElements(s.SafeRoleNames(), b.SafeRoleNames()) {
		return false
	}

	if s.SafeScopeName() != b.SafeScopeName() {
		return false
	}
	return true
}

// SafeScopeName prevent nil pointer dereference.
func (s Subject) SafeScopeName() string {
	if s.Scope == nil {
		return "no-scope"
	}
	return s.Scope.Name().String()
}

// SafeRoleNames prevent nil pointer dereference.
func (s Subject) SafeRoleNames() []RoleIdentifier {
	if s.Roles == nil {
		return []RoleIdentifier{}
	}
	return s.Roles.Names()
}

// HasOrganizationMembership reports whether the subject has explicit
// membership in organizationID through an org-scoped role. Site-wide roles
// alone do not count as organization membership.
func (s Subject) HasOrganizationMembership(organizationID uuid.UUID) (bool, error) {
	roles, err := s.Roles.Expand()
	if err != nil {
		return false, xerrors.Errorf("expand user authorization roles: %w", err)
	}

	organizationIDString := organizationID.String()
	for _, role := range roles {
		if _, ok := role.ByOrgID[organizationIDString]; ok {
			return true, nil
		}
	}

	return false, nil
}

type Authorizer interface {
	// Authorize will authorize the given subject to perform the given action
	// on the given object. Authorize is pure and deterministic with respect to
	// its arguments and the surrounding object.
	Authorize(ctx context.Context, subject Subject, action policy.Action, object Object) error
	Prepare(ctx context.Context, subject Subject, action policy.Action, objectType string) (PreparedAuthorized, error)
}

type PreparedAuthorized interface {
	Authorize(ctx context.Context, object Object) error
	CompileToSQL(ctx context.Context, cfg regosql.ConvertConfig) (string, error)
}

// UnconditionalAuthorizer is an optional capability implemented by Authorizer
// implementations that can prove a subject is allowed to perform action on any
// concrete object of objectType regardless of ID, owner, organization, or ACLs.
type UnconditionalAuthorizer interface {
	AlwaysAllowed(ctx context.Context, subject Subject, action policy.Action, objectType string) (bool, error)
}

// DefaultFilterThreshold is the object count at or above which Filter switches
// from a full evaluation per object to a single partial evaluation (Prepare)
// reused across the set. Benchmarks show Authorize is faster than the Prepare
// overhead below ~10 objects. Callers whose Prepare cost grows with the input
// size (for example a subject carrying one role per object) should pass a
// higher threshold.
const DefaultFilterThreshold = 10

// Filter takes in a list of objects, and will filter the list removing all
// the elements the subject does not have permission for. All objects must be
// of the same type.
//
// prepareThreshold is the object count at or above which Filter uses a single
// partial evaluation reused across the set instead of a full evaluation per
// object. Pass DefaultFilterThreshold unless the caller has a reason to tune
// it.
//
// Ideally the 'CompileToSQL' is used instead for large sets. This cost scales
// linearly with the number of objects passed in.
func Filter[O Objecter](ctx context.Context, auth Authorizer, subject Subject, action policy.Action, objects []O, prepareThreshold int) ([]O, error) {
	if prepareThreshold <= 0 {
		// A non-positive threshold would force the Prepare path for every
		// non-empty input, the opposite of what a caller passing 0 as a stand-in
		// for "default" expects. Fail loudly on an authorization function.
		return nil, xerrors.New("prepareThreshold must be positive; pass DefaultFilterThreshold")
	}
	if len(objects) == 0 {
		// Nothing to filter
		return objects, nil
	}
	objectType := objects[0].RBACObject().Type
	filtered := make([]O, 0)

	// Start the span after the object type is detected. If we are filtering 0
	// objects, then the span is not interesting. It would just add excessive
	// 0 time spans that provide no insight.
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	// For filtering, we are only measuring the total time for the entire set of
	// objects. This and the 'Prepare' span time is all that is required to
	// measure the performance of this function on a per-object basis.
	setRBACAttributes(span, subject, action, objectType,
		attribute.Int("num_objects", len(objects)))

	// Below the threshold, a full evaluation per object is faster than paying
	// the Prepare overhead once and reusing it.
	if len(objects) < prepareThreshold {
		for _, o := range objects {
			rbacObj := o.RBACObject()
			if rbacObj.Type != objectType {
				return nil, xerrors.Errorf("object types must be uniform across the set (%s), found %s", objectType, rbacObj.Type)
			}
			err := auth.Authorize(ctx, subject, action, o.RBACObject())
			if err == nil {
				filtered = append(filtered, o)
			} else if !IsUnauthorizedError(err) {
				// If the error is not the expected "Unauthorized" error, then
				// it is something unexpected.
				return nil, err
			}
		}
		return filtered, nil
	}

	prepared, err := auth.Prepare(ctx, subject, action, objectType)
	if err != nil {
		return nil, xerrors.Errorf("prepare: %w", err)
	}

	for _, object := range objects {
		rbacObj := object.RBACObject()
		if rbacObj.Type != objectType {
			return nil, xerrors.Errorf("object types must be uniform across the set (%s), found %s", objectType, object.RBACObject().Type)
		}
		err := prepared.Authorize(ctx, rbacObj)
		if err == nil {
			filtered = append(filtered, object)
		} else if !IsUnauthorizedError(err) {
			// If the error is not the expected "Unauthorized" error, then
			// it is something unexpected.
			return nil, err
		}
	}

	return filtered, nil
}

// RegoAuthorizer will use a prepared rego query for performing authorize()
type RegoAuthorizer struct {
	query        rego.PreparedEvalQuery
	partialQuery rego.PreparedPartialQuery

	authorizeHist *prometheus.HistogramVec
	prepareHist   prometheus.Histogram

	// strict checking also verifies the inputs to the authorizer. Making sure
	// the action make sense for the input object.
	strict bool
}

var (
	_ Authorizer              = (*RegoAuthorizer)(nil)
	_ UnconditionalAuthorizer = (*RegoAuthorizer)(nil)
)

var (
	// Load the policy from policy.rego in this directory.
	//
	//go:embed policy.rego
	regoPolicy   string
	queryOnce    sync.Once
	query        rego.PreparedEvalQuery
	partialQuery rego.PreparedPartialQuery
)

// NewCachingAuthorizer returns a new RegoAuthorizer that supports context based
// caching. To utilize the caching, the context passed to Authorize() must be
// created with 'WithCacheCtx(ctx)'.
func NewCachingAuthorizer(registry prometheus.Registerer) Authorizer {
	return Cacher(NewAuthorizer(registry))
}

// NewStrictCachingAuthorizer is mainly just for testing.
func NewStrictCachingAuthorizer(registry prometheus.Registerer) Authorizer {
	auth := NewAuthorizer(registry)
	auth.strict = true
	return Cacher(auth)
}

// NewStrictAuthorizer is for testing only. It skips the caching layer,
// which is useful when every authorize call is unique (0% cache hit
// rate) and the cache overhead dominates.
func NewStrictAuthorizer(registry prometheus.Registerer) Authorizer {
	auth := NewAuthorizer(registry)
	auth.strict = true
	return auth
}

func NewAuthorizer(registry prometheus.Registerer) *RegoAuthorizer {
	queryOnce.Do(func() {
		var err error
		query, err = rego.New(
			rego.Query("data.authz.allow"),
			rego.Module("policy.rego", regoPolicy),
		).PrepareForEval(context.Background())
		if err != nil {
			panic(xerrors.Errorf("compile rego: %w", err))
		}

		partialQuery, err = rego.New(
			rego.Unknowns([]string{
				"input.object.id",
				"input.object.owner",
				"input.object.org_owner",
				"input.object.acl_user_list",
				"input.object.acl_group_list",
			}),
			rego.Query("data.authz.allow = true"),
			rego.Module("policy.rego", regoPolicy),
		).PrepareForPartial(context.Background())
		if err != nil {
			panic(xerrors.Errorf("compile partial rego: %w", err))
		}
	})

	// Register metrics to prometheus.
	// These bucket values are based on the average time it takes to run authz
	// being around 1ms. Anything under ~2ms is OK and does not need to be
	// analyzed any further.
	buckets := []float64{
		0.0005, // 0.5ms
		0.001,  // 1ms
		0.002,  // 2ms
		0.003,
		0.005,
		0.01, // 10ms
		0.02,
		0.035, // 35ms
		0.05,
		0.075,
		0.1,  // 100ms
		0.25, // 250ms
		0.75, // 750ms
		1,    // 1s
	}

	factory := promauto.With(registry)
	authorizeHistogram := factory.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "coderd",
		Subsystem: "authz",
		Name:      "authorize_duration_seconds",
		Help:      "Duration of the 'Authorize' call in seconds. Only counts calls that succeed.",
		Buckets:   buckets,
	}, []string{"allowed"})

	prepareHistogram := factory.NewHistogram(prometheus.HistogramOpts{
		Namespace: "coderd",
		Subsystem: "authz",
		Name:      "prepare_authorize_duration_seconds",
		Help:      "Duration of the 'PrepareAuthorize' call in seconds.",
		Buckets:   buckets,
	})

	return &RegoAuthorizer{
		query:        query,
		partialQuery: partialQuery,

		authorizeHist: authorizeHistogram,
		prepareHist:   prepareHistogram,
	}
}

type authSubject struct {
	ID     string   `json:"id"`
	Roles  []Role   `json:"roles"`
	Groups []string `json:"groups"`
	Scope  Scope    `json:"scope"`
}

// Authorize is the intended function to be used outside this package.
// It returns `nil` if the subject is authorized to perform the action on
// the object.
// If an error is returned, the authorization is denied.
func (a RegoAuthorizer) Authorize(ctx context.Context, subject Subject, action policy.Action, object Object) error {
	if a.strict {
		if err := object.ValidAction(action); err != nil {
			return xerrors.Errorf("strict authz check: %w", err)
		}
	}

	start := time.Now()
	ctx, span := tracing.StartSpan(ctx,
		trace.WithTimestamp(start), // Reuse the time.Now for metric and trace
	)
	defer span.End()
	// For authorizing a single object, this data is useful to know how complex
	// our objects are getting.
	setRBACAttributes(span, subject, action, object.Type,
		attribute.Int("object_num_groups", len(object.ACLGroupList)),
		attribute.Int("object_num_users", len(object.ACLUserList)))

	err := a.authorize(ctx, subject, action, object)
	authorized := err == nil
	span.SetAttributes(attribute.Bool("authorized", authorized))

	dur := time.Since(start)
	if !authorized {
		a.authorizeHist.WithLabelValues("false").Observe(dur.Seconds())
		return err
	}

	a.authorizeHist.WithLabelValues("true").Observe(dur.Seconds())
	return nil
}

// authorize is the internal function that does the actual authorization.
// It is a different function so the exported one can add tracing + metrics.
// That code tends to clutter up the actual logic, so it's separated out.
// nolint:revive
func (a RegoAuthorizer) authorize(ctx context.Context, subject Subject, action policy.Action, object Object) error {
	if subject.Roles == nil {
		return xerrors.Errorf("subject must have roles")
	}
	if subject.Scope == nil {
		return xerrors.Errorf("subject must have a scope")
	}

	// The caller should use either 1 or the other (or none).
	// Using "AnyOrgOwner" and an OrgID is a contradiction.
	// An empty uuid or a nil uuid means "no org owner".
	if object.AnyOrgOwner && object.OrgID != "" && object.OrgID != "00000000-0000-0000-0000-000000000000" {
		return xerrors.Errorf("object cannot have 'any_org' and an 'org_id' specified, values are mutually exclusive")
	}

	astV, err := regoInputValue(subject, action, object)
	if err != nil {
		return xerrors.Errorf("convert input to value: %w", err)
	}

	results, err := a.query.Eval(ctx, rego.EvalParsedInput(astV))
	if err != nil {
		err = correctCancelError(err)
		return xerrors.Errorf("evaluate rego: %w", err)
	}

	if !results.Allowed() {
		return ForbiddenWithInternal(xerrors.Errorf("policy disallows request"), subject, action, object, results)
	}
	return nil
}

// Prepare will partially execute the rego policy leaving the object fields unknown (except for the type).
// This will vastly speed up performance if batch authorization on the same type of objects is needed.
func (a RegoAuthorizer) Prepare(ctx context.Context, subject Subject, action policy.Action, objectType string) (PreparedAuthorized, error) {
	start := time.Now()
	ctx, span := tracing.StartSpan(ctx,
		trace.WithTimestamp(start),
	)
	defer span.End()
	setRBACAttributes(span, subject, action, objectType)

	prepared, err := a.newPartialAuthorizer(ctx, subject, action, objectType)
	if err != nil {
		err = correctCancelError(err)
		return nil, xerrors.Errorf("new partial authorizer: %w", err)
	}

	// Add attributes of the Prepare results. This will help understand the
	// complexity of the roles and how it affects the time taken.
	span.SetAttributes(
		attribute.Int("num_queries", len(prepared.preparedQueries)),
		attribute.Bool("always_true", prepared.alwaysTrue),
	)

	a.prepareHist.Observe(time.Since(start).Seconds())
	return prepared, nil
}

// AlwaysAllowed reports whether partial evaluation proves subject may perform
// action on any concrete object of objectType regardless of object ID, owner,
// organization, or ACLs. It inspects only the partial-evaluation queries
// without compiling or retaining residual ASTs.
func (a RegoAuthorizer) AlwaysAllowed(ctx context.Context, subject Subject, action policy.Action, objectType string) (bool, error) {
	if subject.Scope == nil {
		return false, xerrors.Errorf("subject must have a scope")
	}
	hasSite, err := hasPositiveSitePermission(subject, action, objectType)
	if err != nil || !hasSite {
		return false, err
	}

	input, err := regoPartialInputValue(subject, action, objectType)
	if err != nil {
		return false, xerrors.Errorf("prepare input: %w", err)
	}

	partialQueries, err := a.partialQuery.Partial(ctx, rego.EvalParsedInput(input))
	if err != nil {
		return false, xerrors.Errorf("prepare: %w", correctCancelError(err))
	}

	for _, q := range partialQueries.Queries {
		if q.String() == "" {
			return true, nil
		}
	}
	return false, nil
}

// PartialAuthorizer is a prepared authorizer with the subject, action, and
// resource type fields already filled in. This speeds up authorization
// when authorizing the same type of object numerous times.
// See rbac.Filter for example usage.
type PartialAuthorizer struct {
	// partialQueries is mainly used for unit testing to assert our rego policy
	// can always be compressed into a set of queries.
	partialQueries *rego.PartialQueries

	// input is used purely for debugging and logging.
	subjectInput        Subject
	subjectAction       policy.Action
	subjectResourceType Object

	// preparedQueries are the compiled set of queries after partial evaluation.
	// Cache these prepared queries to avoid re-compiling the queries.
	// If alwaysTrue is true, then ignore these.
	preparedQueries []rego.PreparedEvalQuery
	// alwaysTrue is if the subject can always perform the action on the
	// resource type, regardless of the unknown fields.
	alwaysTrue bool
}

var _ PreparedAuthorized = (*PartialAuthorizer)(nil)

// CompileToSQL converts the remaining rego queries into SQL WHERE clauses.
func (pa *PartialAuthorizer) CompileToSQL(ctx context.Context, cfg regosql.ConvertConfig) (string, error) {
	_, span := tracing.StartSpan(ctx, trace.WithAttributes(
		// Query count is a rough indicator of the complexity of the query
		// that needs to be converted into SQL.
		attribute.Int("query_count", len(pa.preparedQueries)),
		attribute.Bool("always_true", pa.alwaysTrue),
	))
	defer span.End()

	filter, err := Compile(cfg, pa)
	if err != nil {
		return "", xerrors.Errorf("compile: %w", err)
	}
	return filter.SQLString(), nil
}

func (pa *PartialAuthorizer) Authorize(ctx context.Context, object Object) error {
	if pa.alwaysTrue {
		return nil
	}

	// If we have no queries, then no queries can return 'true'.
	// So the result is always 'false'.
	if len(pa.preparedQueries) == 0 {
		return ForbiddenWithInternal(xerrors.Errorf("policy disallows request"),
			pa.subjectInput, pa.subjectAction, pa.subjectResourceType, nil)
	}

	parsed, err := ast.InterfaceToValue(map[string]interface{}{
		"object": object,
	})
	if err != nil {
		return xerrors.Errorf("parse object: %w", err)
	}

	// How to interpret the results of the partial queries.
	// We have a list of queries that are along the lines of:
	// 	`input.object.org_owner = ""; "me" = input.object.owner`
	//	`input.object.org_owner in {"feda2e52-8bf1-42ce-ad75-6c5595cb297a"} `
	// All these queries are joined by an 'OR'. So we need to run through each
	// query, and evaluate it.
	//
	// In each query, we have a list of the expressions, which should be
	// all boolean expressions. In the above 1st example, there are 2.
	// These expressions within a single query are `AND` together by rego.
EachQueryLoop:
	for _, q := range pa.preparedQueries {
		// We need to eval each query with the newly known fields.
		results, err := q.Eval(ctx, rego.EvalParsedInput(parsed))
		if err != nil {
			err = correctCancelError(err)
			return xerrors.Errorf("eval error: %w", err)
		}

		// If there are no results, then the query is false. This is because rego
		// treats false queries as "undefined". So if any expression is false, the
		// result is an empty list.
		if len(results) == 0 {
			continue EachQueryLoop
		}

		// If there is more than 1 result, that means there is more than 1 rule.
		// This should not happen, because our query should always be an expression.
		// If this every occurs, it is likely the original query was not an expression.
		if len(results) > 1 {
			continue EachQueryLoop
		}

		// Our queries should be simple, and should not yield any bindings.
		// A binding is something like 'x := 1'. This binding as an expression is
		// 'true', but in our case is unhelpful. We are not analyzing this ast to
		// map bindings. So just error out. Similar to above, our queries should
		// always be boolean expressions.
		if len(results[0].Bindings) > 0 {
			continue EachQueryLoop
		}

		// We have a valid set of boolean expressions! All expressions are 'AND'd
		// together. This is automatic by rego, so we should not actually need to
		// inspect this any further. But just in case, we will verify each expression
		// did resolve to 'true'. This is purely defensive programming.
		for _, exp := range results[0].Expressions {
			if v, ok := exp.Value.(bool); !ok || !v {
				continue EachQueryLoop
			}
		}

		return nil
	}

	return ForbiddenWithInternal(xerrors.Errorf("policy disallows request"),
		pa.subjectInput, pa.subjectAction, pa.subjectResourceType, nil)
}

func (a RegoAuthorizer) newPartialAuthorizer(ctx context.Context, subject Subject, action policy.Action, objectType string) (*PartialAuthorizer, error) {
	if subject.Roles == nil {
		return nil, xerrors.Errorf("subject must have roles")
	}
	if subject.Scope == nil {
		return nil, xerrors.Errorf("subject must have a scope")
	}

	input, err := regoPartialInputValue(subject, action, objectType)
	if err != nil {
		return nil, xerrors.Errorf("prepare input: %w", err)
	}

	partialQueries, err := a.partialQuery.Partial(ctx, rego.EvalParsedInput(input))
	if err != nil {
		return nil, xerrors.Errorf("prepare: %w", err)
	}

	pAuth := &PartialAuthorizer{
		partialQueries:  partialQueries,
		preparedQueries: []rego.PreparedEvalQuery{},
		subjectInput:    subject,
		subjectResourceType: Object{
			Type: objectType,
			ID:   "prepared-object",
		},
		subjectAction: action,
	}

	// Prepare each query to optimize the runtime when we iterate over the objects.
	preparedQueries := make([]rego.PreparedEvalQuery, 0, len(partialQueries.Queries))
	for _, q := range partialQueries.Queries {
		if q.String() == "" {
			// No more work needed. An empty query is the same as
			//	'WHERE true'
			// This is likely an admin. We don't even need to use rego going
			// forward.
			pAuth.alwaysTrue = true
			preparedQueries = []rego.PreparedEvalQuery{}
			break
		}
		results, err := rego.New(
			rego.ParsedQuery(q),
		).PrepareForEval(ctx)
		if err != nil {
			return nil, xerrors.Errorf("prepare query %s: %w", q.String(), err)
		}
		preparedQueries = append(preparedQueries, results)
	}
	pAuth.preparedQueries = preparedQueries

	return pAuth, nil
}

// AuthorizeFilter is a compiled partial query that can be converted to SQL.
// This allows enforcing the policy on the database side in a WHERE clause.
type AuthorizeFilter interface {
	SQLString() string
}

type authorizedSQLFilter struct {
	sqlString string
	auth      *PartialAuthorizer
}

// ConfigWithACL is the basic configuration for converting rego to SQL when
// the object has group and user ACL fields.
func ConfigWithACL() regosql.ConvertConfig {
	return regosql.ConvertConfig{
		VariableConverter: regosql.DefaultVariableConverter(),
	}
}

// ConfigChats uses a resource converter so SQL filters qualify chat
// ACL columns consistently with GetChats.
func ConfigChats() regosql.ConvertConfig {
	converter := regosql.ChatConverter()
	if ChatACLDisabled() {
		converter = regosql.ChatNoACLConverter()
	}
	return regosql.ConvertConfig{
		VariableConverter: converter,
	}
}

func ConfigWorkspaces() regosql.ConvertConfig {
	return regosql.ConvertConfig{
		VariableConverter: regosql.WorkspaceConverter(),
	}
}

// ConfigChatModelConfigs uses a resource converter so SQL filters qualify
// chat model config columns consistently with GetChatModelConfigs.
func ConfigChatModelConfigs() regosql.ConvertConfig {
	return regosql.ConvertConfig{
		VariableConverter: regosql.ChatModelConfigConverter(),
	}
}

func Compile(cfg regosql.ConvertConfig, pa *PartialAuthorizer) (AuthorizeFilter, error) {
	root, err := regosql.ConvertRegoAst(cfg, pa.partialQueries)
	if err != nil {
		return nil, xerrors.Errorf("convert rego ast: %w", err)
	}

	// Generate the SQL
	gen := sqltypes.NewSQLGenerator()
	sqlString := root.SQLString(gen)
	if len(gen.Errors()) > 0 {
		var errStrings []string
		for _, err := range gen.Errors() {
			errStrings = append(errStrings, err.Error())
		}
		return nil, xerrors.Errorf("sql generation errors: %v", strings.Join(errStrings, ", "))
	}

	return &authorizedSQLFilter{
		sqlString: sqlString,
		auth:      pa,
	}, nil
}

func (a *authorizedSQLFilter) SQLString() string {
	return a.sqlString
}

type authCache struct {
	// cache is a cache of hashed Authorize inputs to the result of the Authorize
	// call.
	// deterministic function.
	cache *tlru.Cache[[32]byte, error]

	// alwaysAllowedCache caches boolean unconditional-permission proofs keyed by
	// subject, action, objectType, and built-in role version so repeated checks
	// avoid re-running Rego partial evaluation without retaining residual ASTs.
	alwaysAllowedCache *tlru.Cache[[32]byte, bool]

	authz Authorizer
}

var _ UnconditionalAuthorizer = (*authCache)(nil)

// Cacher returns an Authorizer that can use a cache to short circuit duplicate
// calls to the Authorizer. This is useful when multiple calls are made to the
// Authorizer for the same subject, action, and object.
// This is a GLOBAL cache shared between all requests.
// If no cache is found on the context, the Authorizer is called as normal.
//
// Cacher is safe for multiple actors.
func Cacher(authz Authorizer) Authorizer {
	return &authCache{
		authz: authz,
		// In practice, this cache should never come close to filling since the
		// authorization calls are kept for a minute at most.
		cache:              tlru.New[[32]byte](tlru.ConstantCost[error], 64*1024),
		alwaysAllowedCache: tlru.New[[32]byte](tlru.ConstantCost[bool], 4*1024),
	}
}

func (c *authCache) Authorize(ctx context.Context, subject Subject, action policy.Action, object Object) error {
	authorizeCacheKey, ok := hashAuthorizeCall(subject, action, object)
	if !ok {
		return c.authz.Authorize(ctx, subject, action, object)
	}

	err, _, hit := c.cache.Get(authorizeCacheKey)
	if !hit {
		err = c.authz.Authorize(ctx, subject, action, object)
		// If there is a transient error such as a context cancellation, do not
		// cache it.
		if !errors.Is(err, context.Canceled) {
			// In case there is a caching bug, bound the TTL to 1 minute.
			c.cache.Set(authorizeCacheKey, err, time.Minute)
		}
	}

	return err
}

// Prepare returns the underlying PreparedAuthorized. The cache does not apply
// to prepared authorizations. These should be using a SQL filter, and
// therefore the cache is not needed.
func (c *authCache) Prepare(ctx context.Context, subject Subject, action policy.Action, objectType string) (PreparedAuthorized, error) {
	return c.authz.Prepare(ctx, subject, action, objectType)
}

func (c *authCache) AlwaysAllowed(ctx context.Context, subject Subject, action policy.Action, objectType string) (bool, error) {
	uncond, ok := c.authz.(UnconditionalAuthorizer)
	if !ok {
		return false, nil
	}
	if subject.Scope == nil {
		return false, xerrors.Errorf("subject must have a scope")
	}
	hasSite, err := hasPositiveSitePermission(subject, action, objectType)
	if err != nil || !hasSite {
		return false, err
	}

	key, cacheable := hashAlwaysAllowedCall(subject, action, objectType)
	if cacheable {
		if allowed, _, hit := c.alwaysAllowedCache.Get(key); hit {
			return allowed, nil
		}
	}

	allowed, err := uncond.AlwaysAllowed(ctx, subject, action, objectType)
	if err != nil {
		return false, err
	}
	if cacheable {
		c.alwaysAllowedCache.Set(key, allowed, time.Minute)
	}
	return allowed, nil
}

// setRBACAttributes attaches the attributes added to all spans created by the
// rbac package, to help debug slow spans. It only does the work when the span
// is recording: materializing the subject's role names allocates one string
// per role, so untraced calls (benchmarks, unsampled spans) skip the O(roles)
// cost entirely.
func setRBACAttributes(span trace.Span, actor Subject, action policy.Action, objectType string, extra ...attribute.KeyValue) {
	if !span.IsRecording() {
		return
	}
	uniqueRoleNames := actor.SafeRoleNames()
	roleStrings := make([]string, 0, len(uniqueRoleNames))
	for _, roleName := range uniqueRoleNames {
		roleStrings = append(roleStrings, roleName.String())
	}
	span.SetAttributes(
		append(extra,
			attribute.StringSlice("subject_roles", roleStrings),
			attribute.Int("num_subject_roles", len(uniqueRoleNames)),
			attribute.Int("num_groups", len(actor.Groups)),
			attribute.String("scope", actor.SafeScopeName()),
			attribute.String("action", string(action)),
			attribute.String("object_type", objectType),
		)...)
}

type authRecorder struct {
	authz Authorizer
}

// Recorder returns an Authorizer that records any authorization checks made
// on the Context provided for the authorization check.
//
// Requires using the RecordAuthzChecks middleware.
func Recorder(authz Authorizer) Authorizer {
	return &authRecorder{authz: authz}
}

func (c *authRecorder) Authorize(ctx context.Context, subject Subject, action policy.Action, object Object) error {
	err := c.authz.Authorize(ctx, subject, action, object)
	authorized := err == nil
	recordAuthzCheck(ctx, action, object, authorized)
	return err
}

func (c *authRecorder) Prepare(ctx context.Context, subject Subject, action policy.Action, objectType string) (PreparedAuthorized, error) {
	return c.authz.Prepare(ctx, subject, action, objectType)
}

func (c *authRecorder) AlwaysAllowed(ctx context.Context, subject Subject, action policy.Action, objectType string) (bool, error) {
	uncond, ok := c.authz.(UnconditionalAuthorizer)
	if !ok {
		return false, nil
	}
	allowed, err := uncond.AlwaysAllowed(ctx, subject, action, objectType)
	if err == nil && allowed {
		recordAuthzCheck(ctx, action, Object{Type: objectType}, true)
	}
	return allowed, err
}

type authzCheckRecorderKey struct{}

type AuthzCheckRecorder struct {
	// lock guards checks
	lock sync.Mutex
	// checks is a list preformatted authz check IDs and their result
	checks []recordedCheck
}

type recordedCheck struct {
	name string
	// true => authorized, false => not authorized
	result bool
}

func WithAuthzCheckRecorder(ctx context.Context) context.Context {
	return context.WithValue(ctx, authzCheckRecorderKey{}, &AuthzCheckRecorder{})
}

func recordAuthzCheck(ctx context.Context, action policy.Action, object Object, authorized bool) {
	r, ok := ctx.Value(authzCheckRecorderKey{}).(*AuthzCheckRecorder)
	if !ok {
		return
	}

	// We serialize the check using the following syntax
	var b strings.Builder
	if object.OrgID != "" {
		_, err := fmt.Fprintf(&b, "organization:%v::", object.OrgID)
		if err != nil {
			return
		}
	}
	if object.AnyOrgOwner {
		_, err := fmt.Fprint(&b, "organization:any::")
		if err != nil {
			return
		}
	}
	if object.Owner != "" {
		_, err := fmt.Fprintf(&b, "owner:%v::", object.Owner)
		if err != nil {
			return
		}
	}
	if object.ID != "" {
		_, err := fmt.Fprintf(&b, "id:%v::", object.ID)
		if err != nil {
			return
		}
	}
	_, err := fmt.Fprintf(&b, "%v.%v", object.RBACObject().Type, action)
	if err != nil {
		return
	}

	r.lock.Lock()
	defer r.lock.Unlock()
	r.checks = append(r.checks, recordedCheck{name: b.String(), result: authorized})
}

func GetAuthzCheckRecorder(ctx context.Context) (*AuthzCheckRecorder, bool) {
	checks, ok := ctx.Value(authzCheckRecorderKey{}).(*AuthzCheckRecorder)
	if !ok {
		return nil, false
	}

	return checks, true
}

// String serializes all of the checks recorded, using the following syntax:
func (r *AuthzCheckRecorder) String() string {
	r.lock.Lock()
	defer r.lock.Unlock()

	if len(r.checks) == 0 {
		return "nil"
	}

	checks := make([]string, 0, len(r.checks))
	for _, check := range r.checks {
		checks = append(checks, fmt.Sprintf("%v=%v", check.name, check.result))
	}
	return strings.Join(checks, "; ")
}
