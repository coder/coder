package rbac

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ammario/tlru"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/rbac/regosql"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/coderd/util/slice"
)

type AuthCall struct {
	Actor  Subject
	Action policy.Action
	Object Object
}

// hashAuthorizeCall guarantees a unique hash for a given auth call.
// If two hashes are equal, then the result of a given authorize() call
// will be the same.
//
// Expanded roles are hashed with their permissions, in order, so a role must
// encode the same way every time it is built or its checks never hit.
func hashAuthorizeCall(actor Subject, action policy.Action, object Object) [32]byte {
	var hashOut [32]byte
	hash := sha256.New()

	// We use JSON for the forward security benefits if the rbac structs are
	// modified without consideration for the caching layer.
	enc := json.NewEncoder(hash)
	_ = enc.Encode(actor)
	_ = enc.Encode(action)
	_ = enc.Encode(object)

	// We might be able to avoid this extra copy?
	// sha256.Sum256() returns a [32]byte. We need to return
	// an array vs a slice so we can use it as a key in the cache.
	image := hash.Sum(nil)
	copy(hashOut[:], image)
	return hashOut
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

	cached *authSubject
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

// PolicyAuthorizer evaluates effective permissions without a decision cache.
type PolicyAuthorizer struct {
	authorizeHist *prometheus.HistogramVec
	prepareHist   prometheus.Histogram

	// strict checking also verifies the inputs to the authorizer. Making sure
	// the action make sense for the input object.
	strict bool
}

// NewCachingAuthorizer is retained for compatibility. Evaluating the policy
// directly costs less than encoding and hashing the decision cache key.
func NewCachingAuthorizer(registry prometheus.Registerer) Authorizer { return NewAuthorizer(registry) }

// NewStrictCachingAuthorizer is the strict counterpart of NewCachingAuthorizer.
func NewStrictCachingAuthorizer(registry prometheus.Registerer) Authorizer {
	return NewStrictAuthorizer(registry)
}

// NewStrictAuthorizer validates resource actions in tests.
func NewStrictAuthorizer(registry prometheus.Registerer) Authorizer {
	auth := NewAuthorizer(registry)
	auth.strict = true
	return auth
}

// NewAuthorizer creates a policy evaluator and registers authorization metrics.
func NewAuthorizer(registry prometheus.Registerer) *PolicyAuthorizer {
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

	return &PolicyAuthorizer{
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
func (a PolicyAuthorizer) Authorize(ctx context.Context, subject Subject, action policy.Action, object Object) error {
	if a.strict {
		if err := object.ValidAction(action); err != nil {
			return xerrors.Errorf("strict authz check: %w", err)
		}
	}

	start := time.Now()
	ctx, span := tracing.StartSpanWithName(ctx, "rbac.PolicyAuthorizer.Authorize",
		trace.WithTimestamp(start),
	)
	defer span.End()
	// For authorizing a single object, this data is useful to know how complex
	// our objects are getting.
	setRBACAttributes(span, subject, action, object.Type,
		attribute.Int("object_num_groups", len(object.ACLGroupList)),
		attribute.Int("object_num_users", len(object.ACLUserList)))

	err := checkObject(ctx, subject, action, object)
	authorized := err == nil
	if span.IsRecording() {
		span.SetAttributes(attribute.Bool("authorized", authorized))
	}

	dur := time.Since(start)
	if !authorized {
		a.authorizeHist.WithLabelValues("false").Observe(dur.Seconds())
		return err
	}

	a.authorizeHist.WithLabelValues("true").Observe(dur.Seconds())
	return nil
}

func checkObject(ctx context.Context, subject Subject, action policy.Action, object Object) error {
	// The caller should use either 1 or the other (or none).
	// Using "AnyOrgOwner" and an OrgID is a contradiction.
	// An empty uuid or a nil uuid means "no org owner".
	if object.AnyOrgOwner && object.OrgID != "" && object.OrgID != "00000000-0000-0000-0000-000000000000" {
		return xerrors.Errorf("object cannot have 'any_org' and an 'org_id' specified, values are mutually exclusive")
	}

	p, err := evaluate(ctx, subject, action, object.Type, &object)
	if err != nil {
		return err
	}
	return p.Authorize(ctx, object)
}

// Prepare resolves all decisions except the object ID, ownership and ACLs.
func (a PolicyAuthorizer) Prepare(ctx context.Context, subject Subject, action policy.Action, objectType string) (PreparedAuthorized, error) {
	start := time.Now()
	ctx, span := tracing.StartSpanWithName(ctx, "rbac.PolicyAuthorizer.Prepare", trace.WithTimestamp(start))
	defer span.End()
	setRBACAttributes(span, subject, action, objectType)

	p, err := evaluate(ctx, subject, action, objectType, nil)
	if err != nil {
		return nil, xerrors.Errorf("new partial authorizer: %w", err)
	}
	if span.IsRecording() {
		span.SetAttributes(attribute.Int("num_orgs", len(p.orgs)), attribute.Bool("always_true", p.all && p.allIDs))
	}
	a.prepareHist.Observe(time.Since(start).Seconds())
	return &p, nil
}

// ConfigWithACL is the basic configuration for generating SQL when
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

type authCache struct {
	// cache is a cache of hashed Authorize inputs to the result of the Authorize
	// call.
	// deterministic function.
	cache *tlru.Cache[[32]byte, error]

	authz Authorizer
}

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
		cache: tlru.New[[32]byte](tlru.ConstantCost[error], 64*1024),
	}
}

func (c *authCache) Authorize(ctx context.Context, subject Subject, action policy.Action, object Object) error {
	authorizeCacheKey := hashAuthorizeCall(subject, action, object)

	var err error
	err, _, ok := c.cache.Get(authorizeCacheKey)
	if !ok {
		err = c.authz.Authorize(ctx, subject, action, object)
		// If there is a transient error such as a context cancellation, do not
		// cache it.
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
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
