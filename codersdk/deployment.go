package codersdk

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"golang.org/x/mod/semver"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/coderd/agentmetrics"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/serpent"
)

// Entitlement represents whether a feature is licensed.
type Entitlement string

const (
	EntitlementEntitled    Entitlement = "entitled"
	EntitlementGracePeriod Entitlement = "grace_period"
	EntitlementNotEntitled Entitlement = "not_entitled"
)

// Entitled returns if the entitlement can be used. So this is true if it
// is entitled or still in it's grace period.
func (e Entitlement) Entitled() bool {
	return e == EntitlementEntitled || e == EntitlementGracePeriod
}

// Weight converts the enum types to a numerical value for easier
// comparisons. Easier than sets of if statements.
func (e Entitlement) Weight() int {
	switch e {
	case EntitlementEntitled:
		return 2
	case EntitlementGracePeriod:
		return 1
	case EntitlementNotEntitled:
		return -1
	default:
		return -2
	}
}

// Addon represents a grouping of features used for additional license SKUs.
// It is complementary to FeatureSet and similar in implementation, allowing
// features to be grouped together dynamically. Unlike FeatureSet, licenses
// can have multiple addons. This also means that entitlements don't require
// reissuing when new features are added to an addon.
type Addon string

const (
	AddonAIGovernance Addon = "ai_governance"
)

var (
	// AddonsNames must be kept in-sync with the Addon enum above.
	AddonsNames = []Addon{
		AddonAIGovernance,
	}

	// AddonsMap is a map of all addon names for quick lookups.
	AddonsMap = func() map[Addon]struct{} {
		addonsMap := make(map[Addon]struct{}, len(AddonsNames))
		for _, addon := range AddonsNames {
			addonsMap[addon] = struct{}{}
		}
		return addonsMap
	}()
)

// Features returns all the features that are part of the addon.
func (a Addon) Features() []FeatureName {
	switch a {
	case AddonAIGovernance:
		// Return all AI Governance features.
		var features []FeatureName
		for _, featureName := range FeatureNames {
			if featureName.IsAIGovernanceAddon() {
				features = append(features, featureName)
			}
		}
		return features
	default:
		return nil
	}
}

// ValidateDependencies validates the dependencies of the addon
// and returns a list of errors for the missing dependencies.
func (a Addon) ValidateDependencies(features map[FeatureName]Feature) []string {
	errors := []string{}

	// Candidate for a switch statement once we have more addons.
	if a == AddonAIGovernance {
		requiredFeatures := []FeatureName{
			FeatureAIGovernanceUserLimit,
		}

		for _, featureName := range requiredFeatures {
			feature, ok := features[featureName]
			if !ok {
				errors = append(errors,
					fmt.Sprintf(
						"Feature %s must be set when using the %s addon.",
						featureName.Humanize(),
						a.Humanize(),
					),
				)
				continue
			}
			// For limit features, check if the Limit is set (not nil).
			// For usage period features, check if the Limit is set.
			if featureName.UsesLimit() || featureName.UsesUsagePeriod() {
				if feature.Limit == nil {
					errors = append(errors,
						fmt.Sprintf(
							"Feature %s must be set when using the %s addon.",
							featureName.Humanize(),
							a.Humanize(),
						),
					)
				}
			} else if feature.Entitlement == EntitlementNotEntitled {
				// For non-limit features, check if the feature is entitled.
				errors = append(errors,
					fmt.Sprintf(
						"Feature %s must be set when using the %s addon.",
						featureName.Humanize(),
						a.Humanize(),
					),
				)
			}
		}
	}

	return errors
}

// Humanize returns the addon name in a human-readable format.
func (a Addon) Humanize() string {
	switch a {
	case AddonAIGovernance:
		return "AI Governance"
	default:
		return strings.Title(strings.ReplaceAll(string(a), "_", " "))
	}
}

// FeatureName represents the internal name of a feature.
// To add a new feature, add it to this set of enums as well as the FeatureNames
// array below.
type FeatureName string

const (
	FeatureUserLimit                  FeatureName = "user_limit"
	FeatureAuditLog                   FeatureName = "audit_log"
	FeatureConnectionLog              FeatureName = "connection_log"
	FeatureBrowserOnly                FeatureName = "browser_only"
	FeatureSCIM                       FeatureName = "scim"
	FeatureTemplateRBAC               FeatureName = "template_rbac"
	FeatureUserRoleManagement         FeatureName = "user_role_management"
	FeatureHighAvailability           FeatureName = "high_availability"
	FeatureMultipleExternalAuth       FeatureName = "multiple_external_auth"
	FeatureExternalProvisionerDaemons FeatureName = "external_provisioner_daemons"
	FeatureAppearance                 FeatureName = "appearance"
	FeatureAdvancedTemplateScheduling FeatureName = "advanced_template_scheduling"
	FeatureWorkspaceProxy             FeatureName = "workspace_proxy"
	FeatureExternalTokenEncryption    FeatureName = "external_token_encryption"
	FeatureWorkspaceBatchActions      FeatureName = "workspace_batch_actions"
	FeatureAccessControl              FeatureName = "access_control"
	FeatureControlSharedPorts         FeatureName = "control_shared_ports"
	FeatureCustomRoles                FeatureName = "custom_roles"
	FeatureMultipleOrganizations      FeatureName = "multiple_organizations"
	FeatureWorkspacePrebuilds         FeatureName = "workspace_prebuilds"
	// ManagedAgentLimit is a usage period feature, so the value in the license
	// contains both a soft and hard limit. Refer to
	// enterprise/coderd/license/license.go for the license format.
	FeatureManagedAgentLimit      FeatureName = "managed_agent_limit"
	FeatureWorkspaceExternalAgent FeatureName = "workspace_external_agent"
	FeatureAIBridge               FeatureName = "aibridge"
	FeatureBoundary               FeatureName = "boundary"
	FeatureServiceAccounts        FeatureName = "service_accounts"
	FeatureAIGovernanceUserLimit  FeatureName = "ai_governance_user_limit"
	// FeatureAgentRuntimeHours is a usage period feature. It is never a
	// license claim itself. It is populated from the
	// agent_runtime_hours_allocation, agent_runtime_hours_limit_soft and
	// agent_runtime_hours_limit_hard claims. Refer to
	// enterprise/coderd/license/license.go for the license format.
	FeatureAgentRuntimeHours FeatureName = "agent_runtime_hours"
)

var (
	// FeatureNames must be kept in-sync with the Feature enum above.
	FeatureNames = []FeatureName{
		FeatureUserLimit,
		FeatureAuditLog,
		FeatureConnectionLog,
		FeatureBrowserOnly,
		FeatureSCIM,
		FeatureTemplateRBAC,
		FeatureHighAvailability,
		FeatureMultipleExternalAuth,
		FeatureExternalProvisionerDaemons,
		FeatureAppearance,
		FeatureAdvancedTemplateScheduling,
		FeatureWorkspaceProxy,
		FeatureUserRoleManagement,
		FeatureExternalTokenEncryption,
		FeatureWorkspaceBatchActions,
		FeatureAccessControl,
		FeatureControlSharedPorts,
		FeatureCustomRoles,
		FeatureMultipleOrganizations,
		FeatureWorkspacePrebuilds,
		FeatureManagedAgentLimit,
		FeatureWorkspaceExternalAgent,
		FeatureAIBridge,
		FeatureBoundary,
		FeatureServiceAccounts,
		FeatureAIGovernanceUserLimit,
		FeatureAgentRuntimeHours,
	}

	// FeatureNamesMap is a map of all feature names for quick lookups.
	FeatureNamesMap = func() map[FeatureName]struct{} {
		featureNamesMap := make(map[FeatureName]struct{}, len(FeatureNames))
		for _, featureName := range FeatureNames {
			featureNamesMap[featureName] = struct{}{}
		}
		return featureNamesMap
	}()
)

// Humanize returns the feature name in a human-readable format.
func (n FeatureName) Humanize() string {
	switch n {
	case FeatureTemplateRBAC:
		return "Template RBAC"
	case FeatureSCIM:
		return "SCIM"
	case FeatureAIBridge:
		return "AI Gateway"
	case FeatureAIGovernanceUserLimit:
		return "AI Governance User Limit"
	default:
		return strings.Title(strings.ReplaceAll(string(n), "_", " "))
	}
}

// AlwaysEnable returns if the feature is always enabled if entitled.
// This is required because some features are only enabled if they are entitled
// and not required.
// E.g: "multiple-organizations" is disabled by default in AGPL and enterprise
// deployments. This feature should only be enabled for premium deployments
// when it is entitled.
func (n FeatureName) AlwaysEnable() bool {
	return map[FeatureName]bool{
		FeatureMultipleExternalAuth:       true,
		FeatureExternalProvisionerDaemons: true,
		FeatureAppearance:                 true,
		FeatureWorkspaceBatchActions:      true,
		FeatureHighAvailability:           true,
		FeatureCustomRoles:                true,
		FeatureMultipleOrganizations:      true,
		FeatureWorkspacePrebuilds:         true,
		FeatureWorkspaceExternalAgent:     true,
		FeatureBoundary:                   true,
		FeatureServiceAccounts:            true,
	}[n]
}

// Enterprise returns true if the feature is an enterprise feature.
func (n FeatureName) Enterprise() bool {
	switch n {
	// Add all features that should be excluded in the Enterprise feature set.
	case FeatureMultipleOrganizations, FeatureCustomRoles, FeatureServiceAccounts:
		return false
	default:
		return true
	}
}

// UsesLimit returns true if the feature uses a limit, and therefore should not
// be included in any feature sets (as they are not boolean features).
func (n FeatureName) UsesLimit() bool {
	return map[FeatureName]bool{
		FeatureUserLimit:             true,
		FeatureManagedAgentLimit:     true,
		FeatureAIGovernanceUserLimit: true,
		FeatureAgentRuntimeHours:     true,
	}[n]
}

// UsesUsagePeriod returns true if the feature uses period-based usage limits.
func (n FeatureName) UsesUsagePeriod() bool {
	return map[FeatureName]bool{
		FeatureManagedAgentLimit: true,
		FeatureAgentRuntimeHours: true,
	}[n]
}

// IsAIGovernanceAddon returns true if the feature is an AI Governance addon feature.
func (n FeatureName) IsAIGovernanceAddon() bool {
	return n == FeatureAIBridge || n == FeatureBoundary
}

// IsAddon returns true if the feature is an addon feature.
func (n FeatureName) IsAddonFeature() bool {
	features := []FeatureName{}
	for addon := range AddonsMap {
		features = append(features, addon.Features()...)
	}
	return slices.Contains(features, n)
}

// FeatureSet represents a grouping of features. Rather than manually
// assigning features al-la-carte when making a license, a set can be specified.
// Sets are dynamic in the sense a feature can be added to a set, granting the
// feature to existing licenses out in the wild.
// If features were granted al-la-carte, we would need to reissue the existing
// old licenses to include the new feature.
type FeatureSet string

const (
	FeatureSetNone       FeatureSet = ""
	FeatureSetEnterprise FeatureSet = "enterprise"
	FeatureSetPremium    FeatureSet = "premium"
)

func (set FeatureSet) Features() []FeatureName {
	switch FeatureSet(strings.ToLower(string(set))) {
	case FeatureSetEnterprise:
		// Enterprise is the set 'AllFeatures' minus some select features.

		// Copy the list of all features
		enterpriseFeatures := make([]FeatureName, len(FeatureNames))
		copy(enterpriseFeatures, FeatureNames)
		// Remove the selection
		enterpriseFeatures = slices.DeleteFunc(enterpriseFeatures, func(f FeatureName) bool {
			// TODO: In future release, restore the f.IsAddonFeature() check.
			return !f.Enterprise() || f.UsesLimit()
		})

		return enterpriseFeatures
	case FeatureSetPremium:
		premiumFeatures := make([]FeatureName, len(FeatureNames))
		copy(premiumFeatures, FeatureNames)
		// Remove the selection
		premiumFeatures = slices.DeleteFunc(premiumFeatures, func(f FeatureName) bool {
			// TODO: In future release, restore the f.IsAddonFeature() check.
			return f.UsesLimit()
		})
		// FeatureSetPremium is just all features.
		return premiumFeatures
	}
	// By default, return an empty set.
	return []FeatureName{}
}

type Feature struct {
	Entitlement Entitlement `json:"entitlement"`
	Enabled     bool        `json:"enabled"`
	// The maximum value the license grants for the feature, in the feature's own
	// unit. For FeatureAgentRuntimeHours, an enabled feature with `limit` omitted
	// means the license grants unlimited runtime hours.
	Limit *int64 `json:"limit,omitempty"`
	// The advisory warning threshold that accompanies `limit` for features whose
	// license carries it. For these features, `limit` carries the purchased
	// allocation. An unlimited allocation has no thresholds, so this field is
	// omitted alongside the omitted `limit`. Only FeatureAgentRuntimeHours sets
	// this field.
	SoftLimit *int64 `json:"soft_limit,omitempty"`
	// The enforcement threshold that accompanies `limit` for features whose
	// license carries it. See `soft_limit` for the set of features that use these
	// thresholds.
	HardLimit *int64 `json:"hard_limit,omitempty"`
	// The usage measured against `limit`, when known: a point-in-time count for
	// most features, or usage accumulated over `usage_period` for features that
	// set one. Its unit matches that of `limit`. FeatureAgentRuntimeHours reports
	// whole hours floored from the recorded milliseconds, with the precise value
	// available in `actual_ms`. FeatureAgentRuntimeHours usage can trail by
	// roughly one hour because the current hour is not emitted, plus the
	// entitlement refresh interval.
	Actual *int64 `json:"actual,omitempty"`
	// The precise usage backing `actual`, in milliseconds, for features measured
	// in time. It has the same freshness as `actual`. Only
	// FeatureAgentRuntimeHours sets this field.
	ActualMs *int64 `json:"actual_ms,omitempty"`

	// Below is only for features that use usage periods.

	// Denotes that the usage is a counter that accumulates over this period (and
	// most likely resets with the issuance of the next license). These dates are
	// determined from the license that this entitlement comes from, see
	// enterprise/coderd/license/license.go. Only FeatureManagedAgentLimit and
	// FeatureAgentRuntimeHours set this field.
	UsagePeriod *UsagePeriod `json:"usage_period,omitempty"`
}

type UsagePeriod struct {
	IssuedAt time.Time `json:"issued_at" format:"date-time"`
	Start    time.Time `json:"start" format:"date-time"`
	End      time.Time `json:"end" format:"date-time"`
}

// Compare compares two features and returns an integer representing
// if the first feature (f) is greater than, equal to, or less than the second
// feature (b). "Greater than" means the first feature has more functionality
// than the second feature. It is assumed the features are for the same FeatureName.
//
// A feature is considered greater than another feature if:
// 1. The usage period has a greater issued at date (note: only certain features use usage periods)
// 2. The usage period has a greater end date (note: only certain features use usage periods)
// 3. Graceful & capable > Entitled & not capable (only if both have "Actual" values)
// 4. The entitlement is greater
// 5. The limit is greater (except a nil limit on a usage period feature means unlimited, outranking any set limit)
// 6. Enabled is greater than disabled
// 7. The actual is greater
//
// SoftLimit and HardLimit are not comparison inputs.
func (f Feature) Compare(b Feature) int {
	// For features with usage period constraints only, check the issued at and
	// end dates.
	bothHaveUsagePeriod := f.UsagePeriod != nil && b.UsagePeriod != nil
	if bothHaveUsagePeriod {
		issuedAtCmp := f.UsagePeriod.IssuedAt.Compare(b.UsagePeriod.IssuedAt)
		if issuedAtCmp != 0 {
			return issuedAtCmp
		}
		endCmp := f.UsagePeriod.End.Compare(b.UsagePeriod.End)
		if endCmp != 0 {
			return endCmp
		}
	}

	// Only perform capability comparisons if both features have actual values.
	if f.Actual != nil && b.Actual != nil && (!f.Capable() || !b.Capable()) {
		// If either is incapable, then it is possible a grace period
		// feature can be "greater" than an entitled.
		// If either is "NotEntitled" then we can defer to a strict entitlement
		// check.
		if f.Entitlement.Weight() >= 0 && b.Entitlement.Weight() >= 0 {
			if f.Capable() && !b.Capable() {
				return 1
			}
			if b.Capable() && !f.Capable() {
				return -1
			}
		}
	}

	// Strict entitlement check. Higher is better. We don't apply this check for
	// usage period features as we always want the issued at date to be the main
	// decision maker.
	entitlementDifference := f.Entitlement.Weight() - b.Entitlement.Weight()
	if entitlementDifference != 0 {
		return entitlementDifference
	}

	// If the entitlement is the same, then we can compare the limits. A nil
	// limit on a usage period feature means unlimited, so it outranks any set
	// limit; on other features a nil limit loses to a set one.
	if f.Limit == nil && b.Limit != nil {
		if bothHaveUsagePeriod {
			return 1
		}
		return -1
	}
	if f.Limit != nil && b.Limit == nil {
		if bothHaveUsagePeriod {
			return -1
		}
		return 1
	}
	if f.Limit != nil && b.Limit != nil {
		difference := *f.Limit - *b.Limit
		if difference != 0 {
			return int(difference)
		}
	}

	// Enabled is better than disabled.
	if f.Enabled && !b.Enabled {
		return 1
	}
	if !f.Enabled && b.Enabled {
		return -1
	}

	// Higher actual is better
	if f.Actual == nil && b.Actual != nil {
		return -1
	}
	if f.Actual != nil && b.Actual == nil {
		return 1
	}
	if f.Actual != nil && b.Actual != nil {
		difference := *f.Actual - *b.Actual
		if difference != 0 {
			return int(difference)
		}
	}

	return 0
}

// Capable is a helper function that returns if a given feature has a limit
// that is greater than or equal to the actual.
// If this condition is not true, then the feature is not capable of being used
// since the limit is not high enough.
func (f Feature) Capable() bool {
	if f.Limit != nil && f.Actual != nil {
		return *f.Limit >= *f.Actual
	}
	return true
}

type Entitlements struct {
	Features         map[FeatureName]Feature `json:"features"`
	Warnings         []string                `json:"warnings"`
	Errors           []string                `json:"errors"`
	HasLicense       bool                    `json:"has_license"`
	Trial            bool                    `json:"trial"`
	RequireTelemetry bool                    `json:"require_telemetry"`
	RefreshedAt      time.Time               `json:"refreshed_at" format:"date-time"`
}

// AddFeature will add the feature to the entitlements iff it expands
// the set of features granted by the entitlements. If it does not, it will
// be ignored and the existing feature with the same name will remain.
//
// Features that abide by usage period constraints should have the following
// fields set or they will be ignored. Other features will have these fields
// cleared.
// - UsagePeriodIssuedAt
// - UsagePeriodStart
// - UsagePeriodEnd
//
// All features should be added as atomic items, and not merged in any way.
// Merging entitlements could lead to unexpected behavior, like a larger user
// limit in grace period merging with a smaller one in an "entitled" state. This
// could lead to the larger limit being extended as "entitled", which is not correct.
func (e *Entitlements) AddFeature(name FeatureName, add Feature) {
	existing, ok := e.Features[name]
	if !ok {
		e.Features[name] = add
		return
	}

	// If we're trying to add a feature that uses a usage period and it's not
	// set, then we should not add it.
	if name.UsesUsagePeriod() {
		if add.UsagePeriod == nil || add.UsagePeriod.IssuedAt.IsZero() || add.UsagePeriod.Start.IsZero() || add.UsagePeriod.End.IsZero() {
			return
		}
	} else {
		add.UsagePeriod = nil
	}

	// Compare the features, keep the one that is "better"
	comparison := add.Compare(existing)
	if comparison > 0 {
		e.Features[name] = add
		return
	}
}

func (c *Client) Entitlements(ctx context.Context) (Entitlements, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/entitlements", nil)
	if err != nil {
		return Entitlements{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Entitlements{}, ReadBodyAsError(res)
	}
	var ent Entitlements
	return ent, ReadBodyAsJSON(res, &ent)
}

type PostgresAuth string

const (
	PostgresAuthPassword  PostgresAuth = "password"
	PostgresAuthAWSIAMRDS PostgresAuth = "awsiamrds"
)

var PostgresAuthDrivers = []string{
	string(PostgresAuthPassword),
	string(PostgresAuthAWSIAMRDS),
}

// PostgresConnMaxIdleAuto is the value for auto-computing max idle connections
// based on max open connections.
const PostgresConnMaxIdleAuto = "auto"

// AIStructuredLoggingSource selects which process emits AI Gateway
// interception records when structured logging is enabled. Both processes
// produce the same format; the gateway cannot resolve thread_parent_id and
// thread_root_id, which are looked up in the database by coderd.
type AIStructuredLoggingSource string

const (
	// AIStructuredLoggingSourceCoderd emits from coderd, as records arrive
	// over DRPC. Records the gateway does not send are not reported.
	AIStructuredLoggingSourceCoderd AIStructuredLoggingSource = "coderd"
	// AIStructuredLoggingSourceGateway emits from the AI Gateway, where the
	// records originate, so that records which are never persisted are still
	// reported. A standalone gateway must be configured to emit them, and its
	// logs shipped, rather than coderd's.
	AIStructuredLoggingSourceGateway AIStructuredLoggingSource = "gateway"
	// AIStructuredLoggingSourceBoth emits from both, for verifying a move
	// from one to the other. Records that reach coderd are reported twice.
	AIStructuredLoggingSourceBoth AIStructuredLoggingSource = "both"
)

var AIStructuredLoggingSources = []string{
	string(AIStructuredLoggingSourceCoderd),
	string(AIStructuredLoggingSourceGateway),
	string(AIStructuredLoggingSourceBoth),
}

// NewAIStructuredLoggingSourceFromString converts s to an
// AIStructuredLoggingSource, falling back to AIStructuredLoggingSourceCoderd
// when s is empty or not a recognized source.
func NewAIStructuredLoggingSourceFromString(s string) AIStructuredLoggingSource {
	if slices.Contains(AIStructuredLoggingSources, s) {
		return AIStructuredLoggingSource(s)
	}
	return AIStructuredLoggingSourceCoderd
}

// AIBudgetPolicy determines how the effective group is selected when a user
// belongs to multiple groups with AI budgets configured.
type AIBudgetPolicy string

const (
	// AIBudgetPolicyHighest selects the group with the highest spend limit.
	AIBudgetPolicyHighest AIBudgetPolicy = "highest"
)

// AIBudgetPolicies lists the supported AIBudgetPolicy values.
var AIBudgetPolicies = []string{
	string(AIBudgetPolicyHighest),
}

// NewAIBudgetPolicyFromString converts s to an AIBudgetPolicy, falling back to
// AIBudgetPolicyHighest when s is empty or not a recognized policy.
func NewAIBudgetPolicyFromString(s string) AIBudgetPolicy {
	if slices.Contains(AIBudgetPolicies, s) {
		return AIBudgetPolicy(s)
	}
	return AIBudgetPolicyHighest
}

// AIBudgetPeriod determines when accumulated AI spend resets to zero,
// aligned to UTC calendar boundaries.
type AIBudgetPeriod string

const (
	// AIBudgetPeriodMonth resets spend at the start of each UTC calendar month.
	AIBudgetPeriodMonth AIBudgetPeriod = "month"
)

// AIBudgetPeriods lists the supported AIBudgetPeriod values.
var AIBudgetPeriods = []string{
	string(AIBudgetPeriodMonth),
}

// Adjective renders the period as the adjective used in user-facing text (e.g. "monthly").
func (p AIBudgetPeriod) Adjective() string {
	switch p {
	case "day":
		return "daily"
	case "week":
		return "weekly"
	case AIBudgetPeriodMonth:
		return "monthly"
	case "year":
		return "yearly"
	default:
		return string(p)
	}
}

// NewAIBudgetPeriodFromString converts s to an AIBudgetPeriod, falling back to
// AIBudgetPeriodMonth when s is empty or not a recognized period.
func NewAIBudgetPeriodFromString(s string) AIBudgetPeriod {
	if slices.Contains(AIBudgetPeriods, s) {
		return AIBudgetPeriod(s)
	}
	return AIBudgetPeriodMonth
}

// DeploymentValues is the central configuration values the coder server.
type DeploymentValues struct {
	Verbose             serpent.Bool   `json:"verbose,omitempty"`
	AccessURL           serpent.URL    `json:"access_url,omitempty"`
	WildcardAccessURL   serpent.String `json:"wildcard_access_url,omitempty"`
	DocsURL             serpent.URL    `json:"docs_url,omitempty"`
	RedirectToAccessURL serpent.Bool   `json:"redirect_to_access_url,omitempty"`
	// A string because it may be set to zero to disable.
	HTTPAddress                             serpent.String                       `json:"http_address,omitempty" typescript:",notnull"`
	AutobuildPollInterval                   serpent.Duration                     `json:"autobuild_poll_interval,omitempty"`
	JobReaperDetectorInterval               serpent.Duration                     `json:"job_hang_detector_interval,omitempty"`
	ShutdownDrainPeriod                     serpent.Duration                     `json:"shutdown_drain_period,omitempty"`
	Cluster                                 ClusterConfig                        `json:"cluster,omitempty" typescript:",notnull"`
	DERP                                    DERP                                 `json:"derp,omitempty" typescript:",notnull"`
	Prometheus                              PrometheusConfig                     `json:"prometheus,omitempty" typescript:",notnull"`
	Pprof                                   PprofConfig                          `json:"pprof,omitempty" typescript:",notnull"`
	ProxyTrustedHeaders                     serpent.StringArray                  `json:"proxy_trusted_headers,omitempty" typescript:",notnull"`
	ProxyTrustedOrigins                     serpent.StringArray                  `json:"proxy_trusted_origins,omitempty" typescript:",notnull"`
	CacheDir                                serpent.String                       `json:"cache_directory,omitempty" typescript:",notnull"`
	EphemeralDeployment                     serpent.Bool                         `json:"ephemeral_deployment,omitempty" typescript:",notnull"`
	PostgresURL                             serpent.String                       `json:"pg_connection_url,omitempty" typescript:",notnull"`
	PostgresAuth                            string                               `json:"pg_auth,omitempty" typescript:",notnull"`
	PostgresConnMaxOpen                     serpent.Int64                        `json:"pg_conn_max_open,omitempty" typescript:",notnull"`
	PostgresConnMaxIdle                     serpent.String                       `json:"pg_conn_max_idle,omitempty" typescript:",notnull"`
	WorkspaceQuotaSerializableCommits       serpent.Bool                         `json:"workspace_quota_serializable_commits,omitempty" typescript:",notnull"`
	OAuth2                                  OAuth2Config                         `json:"oauth2,omitempty" typescript:",notnull"`
	OIDC                                    OIDCConfig                           `json:"oidc,omitempty" typescript:",notnull"`
	Telemetry                               TelemetryConfig                      `json:"telemetry,omitempty" typescript:",notnull"`
	TLS                                     TLSConfig                            `json:"tls,omitempty" typescript:",notnull"`
	Trace                                   TraceConfig                          `json:"trace,omitempty" typescript:",notnull"`
	HTTPCookies                             HTTPCookieConfig                     `json:"http_cookies,omitempty" typescript:",notnull"`
	StrictTransportSecurity                 serpent.Int64                        `json:"strict_transport_security,omitempty" typescript:",notnull"`
	StrictTransportSecurityOptions          serpent.StringArray                  `json:"strict_transport_security_options,omitempty" typescript:",notnull"`
	SSHKeygenAlgorithm                      serpent.String                       `json:"ssh_keygen_algorithm,omitempty" typescript:",notnull"`
	MetricsCacheRefreshInterval             serpent.Duration                     `json:"metrics_cache_refresh_interval,omitempty" typescript:",notnull"`
	AgentStatRefreshInterval                serpent.Duration                     `json:"agent_stat_refresh_interval,omitempty" typescript:",notnull"`
	AgentFallbackTroubleshootingURL         serpent.URL                          `json:"agent_fallback_troubleshooting_url,omitempty" typescript:",notnull"`
	BrowserOnly                             serpent.Bool                         `json:"browser_only,omitempty" typescript:",notnull"`
	SCIMAPIKey                              serpent.String                       `json:"scim_api_key,omitempty" typescript:",notnull"`
	UseLegacySCIM                           serpent.Bool                         `json:"scim_use_legacy,omitempty" typescript:",notnull"`
	ExternalTokenEncryptionKeys             serpent.StringArray                  `json:"external_token_encryption_keys,omitempty" typescript:",notnull"`
	Provisioner                             ProvisionerConfig                    `json:"provisioner,omitempty" typescript:",notnull"`
	RateLimit                               RateLimitConfig                      `json:"rate_limit,omitempty" typescript:",notnull"`
	Experiments                             serpent.StringArray                  `json:"experiments,omitempty" typescript:",notnull"`
	UpdateCheck                             serpent.Bool                         `json:"update_check,omitempty" typescript:",notnull"`
	Swagger                                 SwaggerConfig                        `json:"swagger,omitempty" typescript:",notnull"`
	Logging                                 LoggingConfig                        `json:"logging,omitempty" typescript:",notnull"`
	Dangerous                               DangerousConfig                      `json:"dangerous,omitempty" typescript:",notnull"`
	DisablePathApps                         serpent.Bool                         `json:"disable_path_apps,omitempty" typescript:",notnull"`
	Sessions                                SessionLifetime                      `json:"session_lifetime,omitempty" typescript:",notnull"`
	DisablePasswordAuth                     serpent.Bool                         `json:"disable_password_auth,omitempty" typescript:",notnull"`
	Support                                 SupportConfig                        `json:"support,omitempty" typescript:",notnull"`
	EnableAuthzRecording                    serpent.Bool                         `json:"enable_authz_recording,omitempty" typescript:",notnull"`
	ExternalAuthConfigs                     serpent.Struct[[]ExternalAuthConfig] `json:"external_auth,omitempty" typescript:",notnull"`
	ExternalAuthGithubDefaultProviderEnable serpent.Bool                         `json:"external_auth_github_default_provider_enable,omitempty" typescript:",notnull"`
	SSHConfig                               SSHConfig                            `json:"config_ssh,omitempty" typescript:",notnull"`
	WgtunnelHost                            serpent.String                       `json:"wgtunnel_host,omitempty" typescript:",notnull"`
	SetupToken                              serpent.String                       `json:"setup_token,omitempty" typescript:",notnull"`
	DisableOwnerWorkspaceExec               serpent.Bool                         `json:"disable_owner_workspace_exec,omitempty" typescript:",notnull"`
	DisableWorkspaceSharing                 serpent.Bool                         `json:"disable_workspace_sharing,omitempty" typescript:",notnull"`
	DisableChatSharing                      serpent.Bool                         `json:"disable_chat_sharing,omitempty" typescript:",notnull"`
	DisableChatCallerSuppliedTools          serpent.Bool                         `json:"disable_chat_caller_supplied_tools,omitempty" typescript:",notnull"`
	DisableWorkspaceAgentContextSync        serpent.Bool                         `json:"disable_workspace_agent_context_sync,omitempty" typescript:",notnull"`
	DisableUserSecretFilePath               serpent.Bool                         `json:"disable_user_secret_file_path,omitempty" typescript:",notnull"`
	ProxyHealthStatusInterval               serpent.Duration                     `json:"proxy_health_status_interval,omitempty" typescript:",notnull"`
	EnableTerraformDebugMode                serpent.Bool                         `json:"enable_terraform_debug_mode,omitempty" typescript:",notnull"`
	DynamicParametersFullEvaluation         serpent.Bool                         `json:"dynamic_parameters_full_evaluation,omitempty" typescript:",notnull"`
	UserQuietHoursSchedule                  UserQuietHoursScheduleConfig         `json:"user_quiet_hours_schedule,omitempty" typescript:",notnull"`
	WebTerminalRenderer                     serpent.String                       `json:"web_terminal_renderer,omitempty" typescript:",notnull"`
	// Deprecated: Use the per-template allow_workspace_renames setting instead.
	AllowWorkspaceRenames   serpent.Bool          `json:"allow_workspace_renames,omitempty" typescript:",notnull"`
	Healthcheck             HealthcheckConfig     `json:"healthcheck,omitempty" typescript:",notnull"`
	Retention               RetentionConfig       `json:"retention,omitempty" typescript:",notnull"`
	CLIUpgradeMessage       serpent.String        `json:"cli_upgrade_message,omitempty" typescript:",notnull"`
	TermsOfServiceURL       serpent.String        `json:"terms_of_service_url,omitempty" typescript:",notnull"`
	Notifications           NotificationsConfig   `json:"notifications,omitempty" typescript:",notnull"`
	AdditionalCSPPolicy     serpent.StringArray   `json:"additional_csp_policy,omitempty" typescript:",notnull"`
	WorkspaceHostnameSuffix serpent.String        `json:"workspace_hostname_suffix,omitempty" typescript:",notnull"`
	Prebuilds               PrebuildsConfig       `json:"workspace_prebuilds,omitempty" typescript:",notnull"`
	MCPAllowedPrivateCIDRs  serpent.StringArray   `json:"mcp_allowed_private_cidrs,omitempty" typescript:",notnull"`
	AI                      AIConfig              `json:"ai,omitempty"`
	StatsCollection         StatsCollectionConfig `json:"stats_collection,omitempty" typescript:",notnull"`
	TemplateBuilder         TemplateBuilderConfig `json:"template_builder,omitempty"`

	Config      serpent.YAMLConfigPath `json:"config,omitempty" typescript:",notnull"`
	WriteConfig serpent.Bool           `json:"write_config,omitempty" typescript:",notnull"`

	// Deprecated: Use HTTPAddress or TLS.Address instead.
	Address serpent.HostPort `json:"address,omitempty" typescript:",notnull"`
}

// SSHConfig is configuration the cli & vscode extension use for configuring
// ssh connections.
type SSHConfig struct {
	// DeploymentName is the config-ssh Hostname prefix
	DeploymentName serpent.String
	// SSHConfigOptions are additional options to add to the ssh config file.
	// This will override defaults.
	SSHConfigOptions serpent.StringArray
}

func (c SSHConfig) ParseOptions() (map[string]string, error) {
	m := make(map[string]string)
	for _, opt := range c.SSHConfigOptions {
		key, value, err := ParseSSHConfigOption(opt)
		if err != nil {
			return nil, err
		}
		m[key] = value
	}
	return m, nil
}

// ParseSSHConfigOption parses a single ssh config option into its key/value pair.
func ParseSSHConfigOption(opt string) (key string, value string, err error) {
	if strings.ContainsAny(opt, "\r\n\x00") {
		return "", "", xerrors.Errorf("config-ssh option %q must not contain carriage return, newline, or NUL characters", opt)
	}

	// An equal sign or a space is the separator between the key and value.
	idx := strings.IndexFunc(opt, func(r rune) bool {
		return r == ' ' || r == '='
	})
	if idx == -1 {
		return "", "", xerrors.Errorf("config-ssh option %q is missing a key/value separator ('=' or ' ')", opt)
	}
	return opt[:idx], opt[idx+1:], nil
}

// isSingleHostPatternToken reports whether s is safe to write as a single SSH
// host pattern token. Whitespace or control characters could break out into
// additional SSH config directives.
func isSingleHostPatternToken(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

var hostnameCharacters = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.-]*$`)

// ValidateWorkspaceHostnameCharacters checks that a non-empty hostname prefix
// or suffix is literal both in SSH config patterns and in the shell that runs
// ProxyCommand. Servers only warn about a violation so that existing
// deployments still start. Clients must reject the value.
func ValidateWorkspaceHostnameCharacters(value string) error {
	if value != "" && !hostnameCharacters.MatchString(value) {
		return xerrors.Errorf("workspace hostname prefix or suffix %q must contain only ASCII letters, digits, '.', '-' and '_', and must not start with '-'", value)
	}
	return nil
}

// ValidateWorkspaceHostnameSuffix validates a deployment-provided SSH hostname
// suffix before it is made available to clients.
func ValidateWorkspaceHostnameSuffix(suffix string) error {
	// The suffix is implicitly prefixed with a dot when matching, so a leading
	// dot is a config error: it forces the suffix to be a separate DNS label
	// rather than an ordinary string suffix. E.g. "coder" matches "en.coder"
	// but not "encoder".
	if strings.HasPrefix(suffix, ".") {
		return xerrors.Errorf("workspace hostname suffix %q must not start with a leading dot", suffix)
	}
	if strings.ContainsAny(suffix, "*?") {
		return xerrors.Errorf("workspace hostname suffix %q must not contain glob characters", suffix)
	}
	if !isSingleHostPatternToken(suffix) {
		return xerrors.Errorf("workspace hostname suffix %q must not contain whitespace or control characters", suffix)
	}
	return nil
}

// ValidateWorkspaceHostnamePrefix validates a deployment-provided SSH hostname
// prefix before it is made available to clients. Unlike the suffix, a prefix
// may legitimately contain a trailing dot (the default is "coder."), so the
// leading-dot rule does not apply. Glob characters are rejected because the
// prefix is written as "Host <prefix>*": a prefix of "*" would produce
// "Host **" and apply Coder's SSH options to every host the user connects to.
func ValidateWorkspaceHostnamePrefix(prefix string) error {
	if !isSingleHostPatternToken(prefix) {
		return xerrors.Errorf("workspace hostname prefix %q must not contain whitespace or control characters", prefix)
	}
	if strings.ContainsAny(prefix, "*?") {
		return xerrors.Errorf("workspace hostname prefix %q must not contain glob characters", prefix)
	}
	return nil
}

// AllowedSSHConfigOption is a lowercase SSH option a deployment may write into
// users' SSH configs. FilterSSHConfigOptions drops every other option.
type AllowedSSHConfigOption string

const (
	AllowedSSHConfigOptionAddressFamily                    AllowedSSHConfigOption = "addressfamily"
	AllowedSSHConfigOptionBatchMode                        AllowedSSHConfigOption = "batchmode"
	AllowedSSHConfigOptionBindAddress                      AllowedSSHConfigOption = "bindaddress"
	AllowedSSHConfigOptionBindInterface                    AllowedSSHConfigOption = "bindinterface"
	AllowedSSHConfigOptionCASignatureAlgorithms            AllowedSSHConfigOption = "casignaturealgorithms"
	AllowedSSHConfigOptionChallengeResponseAuthentication  AllowedSSHConfigOption = "challengeresponseauthentication"
	AllowedSSHConfigOptionChannelTimeout                   AllowedSSHConfigOption = "channeltimeout"
	AllowedSSHConfigOptionCheckHostIP                      AllowedSSHConfigOption = "checkhostip"
	AllowedSSHConfigOptionCiphers                          AllowedSSHConfigOption = "ciphers"
	AllowedSSHConfigOptionClearAllForwardings              AllowedSSHConfigOption = "clearallforwardings"
	AllowedSSHConfigOptionCompression                      AllowedSSHConfigOption = "compression"
	AllowedSSHConfigOptionConnectionAttempts               AllowedSSHConfigOption = "connectionattempts"
	AllowedSSHConfigOptionConnectTimeout                   AllowedSSHConfigOption = "connecttimeout"
	AllowedSSHConfigOptionControlMaster                    AllowedSSHConfigOption = "controlmaster"
	AllowedSSHConfigOptionControlPersist                   AllowedSSHConfigOption = "controlpersist"
	AllowedSSHConfigOptionEscapeChar                       AllowedSSHConfigOption = "escapechar"
	AllowedSSHConfigOptionExitOnForwardFailure             AllowedSSHConfigOption = "exitonforwardfailure"
	AllowedSSHConfigOptionFingerprintHash                  AllowedSSHConfigOption = "fingerprinthash"
	AllowedSSHConfigOptionHashKnownHosts                   AllowedSSHConfigOption = "hashknownhosts"
	AllowedSSHConfigOptionHostbasedAcceptedAlgorithms      AllowedSSHConfigOption = "hostbasedacceptedalgorithms"
	AllowedSSHConfigOptionHostKeyAlgorithms                AllowedSSHConfigOption = "hostkeyalgorithms"
	AllowedSSHConfigOptionIdentitiesOnly                   AllowedSSHConfigOption = "identitiesonly"
	AllowedSSHConfigOptionIPQoS                            AllowedSSHConfigOption = "ipqos"
	AllowedSSHConfigOptionKbdInteractiveAuthentication     AllowedSSHConfigOption = "kbdinteractiveauthentication"
	AllowedSSHConfigOptionKbdInteractiveDevices            AllowedSSHConfigOption = "kbdinteractivedevices"
	AllowedSSHConfigOptionKexAlgorithms                    AllowedSSHConfigOption = "kexalgorithms"
	AllowedSSHConfigOptionLogLevel                         AllowedSSHConfigOption = "loglevel"
	AllowedSSHConfigOptionLogVerbose                       AllowedSSHConfigOption = "logverbose"
	AllowedSSHConfigOptionMACs                             AllowedSSHConfigOption = "macs"
	AllowedSSHConfigOptionNoHostAuthenticationForLocalhost AllowedSSHConfigOption = "nohostauthenticationforlocalhost"
	AllowedSSHConfigOptionNumberOfPasswordPrompts          AllowedSSHConfigOption = "numberofpasswordprompts"
	AllowedSSHConfigOptionObscureKeystrokeTiming           AllowedSSHConfigOption = "obscurekeystroketiming"
	AllowedSSHConfigOptionPasswordAuthentication           AllowedSSHConfigOption = "passwordauthentication"
	AllowedSSHConfigOptionPort                             AllowedSSHConfigOption = "port"
	AllowedSSHConfigOptionPreferredAuthentications         AllowedSSHConfigOption = "preferredauthentications"
	AllowedSSHConfigOptionPubkeyAcceptedAlgorithms         AllowedSSHConfigOption = "pubkeyacceptedalgorithms"
	AllowedSSHConfigOptionPubkeyAcceptedKeyTypes           AllowedSSHConfigOption = "pubkeyacceptedkeytypes"
	AllowedSSHConfigOptionPubkeyAuthentication             AllowedSSHConfigOption = "pubkeyauthentication"
	AllowedSSHConfigOptionRekeyLimit                       AllowedSSHConfigOption = "rekeylimit"
	AllowedSSHConfigOptionRequestTTY                       AllowedSSHConfigOption = "requesttty"
	AllowedSSHConfigOptionRequiredRSASize                  AllowedSSHConfigOption = "requiredrsasize"
	AllowedSSHConfigOptionServerAliveCountMax              AllowedSSHConfigOption = "serveralivecountmax"
	AllowedSSHConfigOptionServerAliveInterval              AllowedSSHConfigOption = "serveraliveinterval"
	AllowedSSHConfigOptionSyslogFacility                   AllowedSSHConfigOption = "syslogfacility"
	AllowedSSHConfigOptionTCPKeepAlive                     AllowedSSHConfigOption = "tcpkeepalive"
	AllowedSSHConfigOptionVerifyHostKeyDNS                 AllowedSSHConfigOption = "verifyhostkeydns"
	AllowedSSHConfigOptionVisualHostKey                    AllowedSSHConfigOption = "visualhostkey"
)

// allowedSSHConfigOptions lists every AllowedSSHConfigOption constant.
var allowedSSHConfigOptions = []AllowedSSHConfigOption{
	AllowedSSHConfigOptionAddressFamily,
	AllowedSSHConfigOptionBatchMode,
	AllowedSSHConfigOptionBindAddress,
	AllowedSSHConfigOptionBindInterface,
	AllowedSSHConfigOptionCASignatureAlgorithms,
	AllowedSSHConfigOptionChallengeResponseAuthentication,
	AllowedSSHConfigOptionChannelTimeout,
	AllowedSSHConfigOptionCheckHostIP,
	AllowedSSHConfigOptionCiphers,
	AllowedSSHConfigOptionClearAllForwardings,
	AllowedSSHConfigOptionCompression,
	AllowedSSHConfigOptionConnectionAttempts,
	AllowedSSHConfigOptionConnectTimeout,
	AllowedSSHConfigOptionControlMaster,
	AllowedSSHConfigOptionControlPersist,
	AllowedSSHConfigOptionEscapeChar,
	AllowedSSHConfigOptionExitOnForwardFailure,
	AllowedSSHConfigOptionFingerprintHash,
	AllowedSSHConfigOptionHashKnownHosts,
	AllowedSSHConfigOptionHostbasedAcceptedAlgorithms,
	AllowedSSHConfigOptionHostKeyAlgorithms,
	AllowedSSHConfigOptionIdentitiesOnly,
	AllowedSSHConfigOptionIPQoS,
	AllowedSSHConfigOptionKbdInteractiveAuthentication,
	AllowedSSHConfigOptionKbdInteractiveDevices,
	AllowedSSHConfigOptionKexAlgorithms,
	AllowedSSHConfigOptionLogLevel,
	AllowedSSHConfigOptionLogVerbose,
	AllowedSSHConfigOptionMACs,
	AllowedSSHConfigOptionNoHostAuthenticationForLocalhost,
	AllowedSSHConfigOptionNumberOfPasswordPrompts,
	AllowedSSHConfigOptionObscureKeystrokeTiming,
	AllowedSSHConfigOptionPasswordAuthentication,
	AllowedSSHConfigOptionPort,
	AllowedSSHConfigOptionPreferredAuthentications,
	AllowedSSHConfigOptionPubkeyAcceptedAlgorithms,
	AllowedSSHConfigOptionPubkeyAcceptedKeyTypes,
	AllowedSSHConfigOptionPubkeyAuthentication,
	AllowedSSHConfigOptionRekeyLimit,
	AllowedSSHConfigOptionRequestTTY,
	AllowedSSHConfigOptionRequiredRSASize,
	AllowedSSHConfigOptionServerAliveCountMax,
	AllowedSSHConfigOptionServerAliveInterval,
	AllowedSSHConfigOptionSyslogFacility,
	AllowedSSHConfigOptionTCPKeepAlive,
	AllowedSSHConfigOptionVerifyHostKeyDNS,
	AllowedSSHConfigOptionVisualHostKey,
}

// CheckedSSHConfigOption is a lowercase SSH option clients write only with an
// accepted value.
type CheckedSSHConfigOption string

const (
	// CheckedSSHConfigOptionForwardAgent accepts "yes" or "no"; other values
	// name a local socket to forward.
	CheckedSSHConfigOptionForwardAgent CheckedSSHConfigOption = "forwardagent"
	// CheckedSSHConfigOptionSetEnv accepts space-separated NAME=value pairs.
	CheckedSSHConfigOptionSetEnv CheckedSSHConfigOption = "setenv"
)

// isAcceptedCheckedSSHConfigOptionValue reports whether a deployment may write
// the lowercase checked option with this value.
func isAcceptedCheckedSSHConfigOptionValue(option, value string) bool {
	switch CheckedSSHConfigOption(option) {
	case CheckedSSHConfigOptionForwardAgent:
		return strings.EqualFold(value, "yes") || strings.EqualFold(value, "no")
	case CheckedSSHConfigOptionSetEnv:
		// Quotes, backslashes and "#" change how ssh parses the value, and
		// OpenSSH 10.0+ expands "$" and "%" locally. TODO: support quotes.
		for _, pair := range strings.Split(value, " ") {
			if strings.Index(pair, "=") < 1 || strings.ContainsAny(pair, `"'\#$%`) || strings.ContainsFunc(pair, unicode.IsControl) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// rejectedSSHConfigOptions are lowercase options ValidateSSHConfigOption
// rejects: in a user's SSH config they can run code, load libraries, or
// override Coder's managed settings.
var rejectedSSHConfigOptions = []string{
	// Structural directives that escape Coder's managed block.
	"host", "match", "include",
	// Directives that run an attacker-supplied command string.
	"proxycommand", "localcommand", "permitlocalcommand", "remotecommand", "knownhostscommand",
	// Directives that dlopen an attacker-controlled shared library.
	"pkcs11provider", "securitykeyprovider", "smartcarddevice",
	// Directives that execute a command for X11 authentication.
	"xauthlocation",
	// Conflicts with Coder's managed ProxyCommand.
	"proxyjump",
}

// ValidateSSHConfigOptions checks that deployment SSH options are well formed
// and not rejected. FilterSSHConfigOptions decides which ones clients write.
func ValidateSSHConfigOptions(options map[string]string) error {
	// Sort the keys so that, when several options are invalid, the surfaced
	// error is deterministic across restarts rather than dependent on map
	// iteration order.
	keys := make([]string, 0, len(options))
	for key := range options {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if err := ValidateSSHConfigOption(key, options[key]); err != nil {
			return err
		}
	}
	return nil
}

// ValidateSSHConfigOption checks that one deployment SSH option is well formed
// and not rejected.
func ValidateSSHConfigOption(key, value string) error {
	if key == "" {
		return xerrors.New("ssh config option key must not be empty")
	}
	if strings.ContainsAny(key, "=\r\n\x00") || strings.ContainsFunc(key, unicode.IsSpace) {
		return xerrors.Errorf("ssh config option key %q is invalid", key)
	}
	if slices.Contains(rejectedSSHConfigOptions, strings.ToLower(key)) {
		return xerrors.Errorf("ssh config option %q is not allowed: it can execute code, load shared libraries, or override Coder's managed SSH settings on client machines", key)
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return xerrors.Errorf("ssh config option %q must not contain carriage return, newline, or NUL characters", key)
	}
	return nil
}

// FilterSSHConfigOptions splits options into the ones a deployment may write
// into users' SSH configs and the sorted keys of the rest: keys outside the
// allowed and checked lists, checked keys with values that are not accepted,
// and keys set more than once in different cases.
func FilterSSHConfigOptions(options map[string]string) (allowed map[string]string, dropped []string) {
	count := make(map[string]int, len(options))
	for key := range options {
		count[strings.ToLower(key)]++
	}
	allowed = make(map[string]string, len(options))
	for key, value := range options {
		name := strings.ToLower(key)
		accepted := slices.Contains(allowedSSHConfigOptions, AllowedSSHConfigOption(name)) ||
			isAcceptedCheckedSSHConfigOptionValue(name, value)
		setInSeveralCases := count[name] > 1
		if !accepted || setInSeveralCases {
			dropped = append(dropped, key)
			continue
		}
		allowed[key] = value
	}
	slices.Sort(dropped)
	return allowed, dropped
}

// SessionLifetime refers to "sessions" authenticating into Coderd. Coder has
// multiple different session types: api keys, tokens, workspace app tokens,
// agent tokens, etc. This configuration struct should be used to group all
// settings referring to any of these session lifetime controls.
// TODO: These config options were created back when coder only had api keys.
// Today, the config is ambigously used for all of them. For example:
// - cli based api keys ignore all settings
// - login uses the default lifetime, not the MaximumTokenDuration
// - Tokens use the Default & MaximumTokenDuration
// - ... etc ...
// The rational behind each decision is undocumented. The naming behind these
// config options is also confusing without any clear documentation.
// 'CreateAPIKey' is used to make all sessions, and it's parameters are just
// 'LifetimeSeconds' and 'DefaultLifetime'. Which does not directly correlate to
// the config options here.
type SessionLifetime struct {
	// Turns off automatically refreshing api keys when they are used from the api.
	// This means the api key lifetime at creation is the lifetime of the api key.
	DisableExpiryRefresh serpent.Bool `json:"disable_expiry_refresh,omitempty" typescript:",notnull"`

	// Only for browser, workspace app and oauth sessions.
	DefaultDuration serpent.Duration `json:"default_duration" typescript:",notnull"`

	// The default lifetime for OAuth2 refresh tokens. This should generally be
	// longer than access token lifetimes to allow refreshing after access token
	// expiry.
	RefreshDefaultDuration serpent.Duration `json:"refresh_default_duration,omitempty" typescript:",notnull"`

	DefaultTokenDuration serpent.Duration `json:"default_token_lifetime,omitempty" typescript:",notnull"`

	MaximumTokenDuration serpent.Duration `json:"max_token_lifetime,omitempty" typescript:",notnull"`

	MaximumAdminTokenDuration serpent.Duration `json:"max_admin_token_lifetime,omitempty" typescript:",notnull"`
}

type DERP struct {
	Server DERPServerConfig `json:"server" typescript:",notnull"`
	Config DERPConfig       `json:"config" typescript:",notnull"`
}

type DERPServerConfig struct {
	Enable        serpent.Bool        `json:"enable" typescript:",notnull"`
	RegionID      serpent.Int64       `json:"region_id" typescript:",notnull"`
	RegionCode    serpent.String      `json:"region_code" typescript:",notnull"`
	RegionName    serpent.String      `json:"region_name" typescript:",notnull"`
	STUNAddresses serpent.StringArray `json:"stun_addresses" typescript:",notnull"`
	RelayURL      serpent.URL         `json:"relay_url" typescript:",notnull"`
}

type DERPConfig struct {
	BlockDirect     serpent.Bool   `json:"block_direct" typescript:",notnull"`
	ForceWebSockets serpent.Bool   `json:"force_websockets" typescript:",notnull"`
	URL             serpent.String `json:"url" typescript:",notnull"`
	Path            serpent.String `json:"path" typescript:",notnull"`
}

type ClusterConfig struct {
	Host serpent.String `json:"host" typescript:",notnull"`
}

type UsageStatsConfig struct {
	Enable serpent.Bool `json:"enable" typescript:",notnull"`
}

type StatsCollectionConfig struct {
	UsageStats UsageStatsConfig `json:"usage_stats" tyescript:",notnull"`
}

type PrometheusConfig struct {
	Enable                serpent.Bool        `json:"enable" typescript:",notnull"`
	Address               serpent.HostPort    `json:"address" typescript:",notnull"`
	CollectAgentStats     serpent.Bool        `json:"collect_agent_stats" typescript:",notnull"`
	CollectDBMetrics      serpent.Bool        `json:"collect_db_metrics" typescript:",notnull"`
	AggregateAgentStatsBy serpent.StringArray `json:"aggregate_agent_stats_by" typescript:",notnull"`
	CollectWorkspaceStats serpent.Bool        `json:"collect_workspace_stats" typescript:",notnull"`
}

type PprofConfig struct {
	Enable  serpent.Bool     `json:"enable" typescript:",notnull"`
	Address serpent.HostPort `json:"address" typescript:",notnull"`
}

type OAuth2Config struct {
	Github   OAuth2GithubConfig   `json:"github" typescript:",notnull"`
	Provider OAuth2ProviderConfig `json:"provider" typescript:",notnull"`
}

// OAuth2ProviderConfig configures Coder's own OAuth 2.1 authorization server.
// This is separate from the GitHub login integration. It is also distinct
// from OAuth2ProviderSettings: this struct decides whether the server is on
// at all, while OAuth2ProviderSettings holds runtime behavior such as
// dynamic client registration that admins change while it runs.
type OAuth2ProviderConfig struct {
	Enable serpent.Bool `json:"enable" typescript:",notnull"`
}

type OAuth2GithubConfig struct {
	ClientID              serpent.String      `json:"client_id" typescript:",notnull"`
	ClientSecret          serpent.String      `json:"client_secret" typescript:",notnull"`
	DeviceFlow            serpent.Bool        `json:"device_flow" typescript:",notnull"`
	DefaultProviderEnable serpent.Bool        `json:"default_provider_enable" typescript:",notnull"`
	AllowedOrgs           serpent.StringArray `json:"allowed_orgs" typescript:",notnull"`
	AllowedTeams          serpent.StringArray `json:"allowed_teams" typescript:",notnull"`
	AllowSignups          serpent.Bool        `json:"allow_signups" typescript:",notnull"`
	AllowEveryone         serpent.Bool        `json:"allow_everyone" typescript:",notnull"`
	EnterpriseBaseURL     serpent.String      `json:"enterprise_base_url" typescript:",notnull"`
}

type OIDCConfig struct {
	AllowSignups serpent.Bool   `json:"allow_signups" typescript:",notnull"`
	ClientID     serpent.String `json:"client_id" typescript:",notnull"`
	ClientSecret serpent.String `json:"client_secret" typescript:",notnull"`
	// Along with `client_cert_file`, used in place of `client_secret` for PKI
	// auth.
	ClientKeyFile       serpent.String                    `json:"client_key_file" typescript:",notnull"`
	ClientCertFile      serpent.String                    `json:"client_cert_file" typescript:",notnull"`
	EmailDomain         serpent.StringArray               `json:"email_domain" typescript:",notnull"`
	IssuerURL           serpent.String                    `json:"issuer_url" typescript:",notnull"`
	Scopes              serpent.StringArray               `json:"scopes" typescript:",notnull"`
	IgnoreEmailVerified serpent.Bool                      `json:"ignore_email_verified" typescript:",notnull"`
	UsernameField       serpent.String                    `json:"username_field" typescript:",notnull"`
	NameField           serpent.String                    `json:"name_field" typescript:",notnull"`
	EmailField          serpent.String                    `json:"email_field" typescript:",notnull"`
	AuthURLParams       serpent.Struct[map[string]string] `json:"auth_url_params" typescript:",notnull"`
	// Mutually exclusive with `source_user_info_from_access_token`. Only 1 can be
	// set to true. Ideally this would be an enum with 3 states, ['none',
	// 'userinfo', 'access_token']. However, for backward compatibility,
	// `ignore_user_info` must remain. And `access_token` is a niche, non-spec
	// compliant edge case. So its use is rare, and should not be advised.
	IgnoreUserInfo serpent.Bool `json:"ignore_user_info" typescript:",notnull"`
	// An edge case, as described for `ignore_user_info`. This allows sourcing the
	// user_info from the access token itself instead of a user_info endpoint. This
	// assumes the access token is a valid JWT with a set of claims to be merged
	// with the id_token.
	UserInfoFromAccessToken   serpent.Bool                           `json:"source_user_info_from_access_token" typescript:",notnull"`
	OrganizationField         serpent.String                         `json:"organization_field" typescript:",notnull"`
	OrganizationMapping       serpent.Struct[map[string][]uuid.UUID] `json:"organization_mapping" typescript:",notnull"`
	OrganizationAssignDefault serpent.Bool                           `json:"organization_assign_default" typescript:",notnull"`
	GroupAutoCreate           serpent.Bool                           `json:"group_auto_create" typescript:",notnull"`
	GroupRegexFilter          serpent.Regexp                         `json:"group_regex_filter" typescript:",notnull"`
	GroupAllowList            serpent.StringArray                    `json:"group_allow_list" typescript:",notnull"`
	GroupField                serpent.String                         `json:"groups_field" typescript:",notnull"`
	GroupMapping              serpent.Struct[map[string]string]      `json:"group_mapping" typescript:",notnull"`
	UserRoleField             serpent.String                         `json:"user_role_field" typescript:",notnull"`
	UserRoleMapping           serpent.Struct[map[string][]string]    `json:"user_role_mapping" typescript:",notnull"`
	UserRolesDefault          serpent.StringArray                    `json:"user_roles_default" typescript:",notnull"`
	SignInText                serpent.String                         `json:"sign_in_text" typescript:",notnull"`
	IconURL                   serpent.URL                            `json:"icon_url" typescript:",notnull"`
	SignupsDisabledText       serpent.String                         `json:"signups_disabled_text" typescript:",notnull"`
	SkipIssuerChecks          serpent.Bool                           `json:"skip_issuer_checks" typescript:",notnull"`

	// Optional, defaulting to 'ACCESS_URL'. Only useful in niche situations where
	// the OIDC callback domain is different from the ACCESS_URL domain. The path
	// component is ignored.
	RedirectURL serpent.URL `json:"redirect_url" typescript:",notnull"`

	AutoRepairLinks serpent.Bool `json:"auto_repair_links" typescript:",notnull"`

	// Allows OIDC logins to fall back to email-based matching when the `linked_id`
	// (issuer+subject) does not match an existing user link. INSECURE: weakens the
	// linked_id check. It exists for IdP brokers that do not issue a stable `sub`
	// for the same user across connections.
	EmailFallback serpent.Bool `json:"email_fallback" typescript:",notnull"`

	// An allowlist of hostnames that may be used as the host of the OIDC
	// redirect_uri. When non-empty, the redirect_uri is constructed from the
	// incoming request's Host header (validated against this list) instead of from
	// AccessURL. Every listed host must also be registered as a valid redirect URI
	// in the OIDC provider. This setting is mutually exclusive with
	// `redirect_url`: if `redirect_url` is set, this allowlist is ignored.
	RedirectAllowedHosts serpent.StringArray `json:"redirect_allowed_hosts" typescript:",notnull"`
}

type TelemetryConfig struct {
	Enable serpent.Bool `json:"enable" typescript:",notnull"`
	Trace  serpent.Bool `json:"trace" typescript:",notnull"`
	URL    serpent.URL  `json:"url" typescript:",notnull"`
}

type TLSConfig struct {
	Enable               serpent.Bool        `json:"enable" typescript:",notnull"`
	Address              serpent.HostPort    `json:"address" typescript:",notnull"`
	RedirectHTTP         serpent.Bool        `json:"redirect_http" typescript:",notnull"`
	CertFiles            serpent.StringArray `json:"cert_file" typescript:",notnull"`
	ClientAuth           serpent.String      `json:"client_auth" typescript:",notnull"`
	ClientCAFile         serpent.String      `json:"client_ca_file" typescript:",notnull"`
	KeyFiles             serpent.StringArray `json:"key_file" typescript:",notnull"`
	MinVersion           serpent.String      `json:"min_version" typescript:",notnull"`
	ClientCertFile       serpent.String      `json:"client_cert_file" typescript:",notnull"`
	ClientKeyFile        serpent.String      `json:"client_key_file" typescript:",notnull"`
	SupportedCiphers     serpent.StringArray `json:"supported_ciphers" typescript:",notnull"`
	AllowInsecureCiphers serpent.Bool        `json:"allow_insecure_ciphers" typescript:",notnull"`
}

type TraceConfig struct {
	Enable          serpent.Bool   `json:"enable" typescript:",notnull"`
	HoneycombAPIKey serpent.String `json:"honeycomb_api_key" typescript:",notnull"`
	CaptureLogs     serpent.Bool   `json:"capture_logs" typescript:",notnull"`
	DataDog         serpent.Bool   `json:"data_dog" typescript:",notnull"`
}

const cookieHostPrefix = "__Host-"

type HTTPCookieConfig struct {
	Secure           serpent.Bool `json:"secure_auth_cookie,omitempty" typescript:",notnull"`
	SameSite         string       `json:"same_site,omitempty" typescript:",notnull"`
	EnableHostPrefix bool         `json:"host_prefix,omitempty" typescript:",notnull"`
}

// cookiesToPrefix names the cookies that get the host prefix when EnableHostPrefix is true. It is read-only after init.
var cookiesToPrefix = func() map[string]struct{} {
	m := map[string]struct{}{
		SessionTokenCookie: {},
		OAuthConvertCookie: {},
	}
	for _, name := range OAuth2FlowCookies() {
		m[name] = struct{}{}
	}
	return m
}()

// Middleware handles some cookie mutation the requests.
//
// For performance of this, see 'BenchmarkHTTPCookieConfigMiddleware'
// This code is executed on every request, so efficiency is important.
// If making changes, please consider the performance implications and run benchmarks.
func (cfg *HTTPCookieConfig) Middleware(next http.Handler) http.Handler {
	prefixed := make(map[string]struct{})
	for name := range cookiesToPrefix {
		prefixed[cookieHostPrefix+name] = struct{}{}
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !cfg.EnableHostPrefix {
			// If a deployment has this config on, then turned it off. Then some old __Host-
			// cookies could exist on the browsers of the clients. These cookies have no
			// impact, so we are going to ignore them if they exist (niche scenario)
			next.ServeHTTP(rw, r)
			return
		}

		// When 'EnableHostPrefix', some cookies are set with a `__Host-` prefix. This
		// middleware will strip any prefixes, so the backend is unaware of this security
		// feature.
		//
		// This code also handles any unprefixed cookies that are now invalid.
		cookies := r.Cookies()
		for i, c := range cookies {
			// If any cookies that should be prefixed are found without the prefix, remove
			// them from the client and the request. This is usually from a migration where
			// the prefix was just turned on. In any case, these cookies MUST be dropped
			if _, ok := cookiesToPrefix[c.Name]; ok {
				// Remove the cookie from the client to prevent any future requests from sending it.
				http.SetCookie(rw, &http.Cookie{
					MaxAge: -1, // Delete
					Name:   c.Name,
					Path:   "/",
				})
				// And remove it from the request so the rest of the code doesn't see it.
				cookies[i] = nil
			}

			// Only strip prefix's from the cookies we care about. Let other `__Host-` cookies be
			if _, ok := prefixed[c.Name]; ok {
				c.Name = strings.TrimPrefix(c.Name, cookieHostPrefix)
			}
		}

		// r.Cookies() returns copies, so we need to rebuild the header.
		r.Header.Del("Cookie")
		for _, c := range cookies {
			if c != nil {
				r.AddCookie(c)
			}
		}

		next.ServeHTTP(rw, r)
	})
}

func (cfg *HTTPCookieConfig) Apply(c *http.Cookie) *http.Cookie {
	c.Secure = cfg.Secure.Value()
	c.SameSite = cfg.HTTPSameSite()
	if cfg.EnableHostPrefix {
		// Only prefix the cookies we want to be prefixed.
		if _, ok := cookiesToPrefix[c.Name]; ok {
			c.Name = cookieHostPrefix + c.Name
		}
	}
	return c
}

func (cfg HTTPCookieConfig) HTTPSameSite() http.SameSite {
	switch strings.ToLower(cfg.SameSite) {
	case "lax":
		return http.SameSiteLaxMode
	case "strict":
		return http.SameSiteStrictMode
	case "none":
		return http.SameSiteNoneMode
	default:
		return http.SameSiteDefaultMode
	}
}

type ExternalAuthConfig struct {
	// The type of external auth config.
	Type         string `json:"type" yaml:"type"`
	ClientID     string `json:"client_id" yaml:"client_id"`
	ClientSecret string `json:"-" yaml:"client_secret"`
	// A unique identifier for the auth config. It defaults to `type` when not
	// provided.
	ID          string `json:"id" yaml:"id"`
	AuthURL     string `json:"auth_url" yaml:"auth_url"`
	TokenURL    string `json:"token_url" yaml:"token_url"`
	ValidateURL string `json:"validate_url" yaml:"validate_url"`
	// Optional, defaulting to 'ACCESS_URL'. Only useful in niche situations where
	// the OAuth callback domain is different from the ACCESS_URL domain. The path
	// component is ignored.
	RedirectURL         string   `json:"redirect_url" yaml:"redirect_url"`
	RevokeURL           string   `json:"revoke_url" yaml:"revoke_url"`
	AppInstallURL       string   `json:"app_install_url" yaml:"app_install_url"`
	AppInstallationsURL string   `json:"app_installations_url" yaml:"app_installations_url"`
	NoRefresh           bool     `json:"no_refresh" yaml:"no_refresh"`
	Scopes              []string `json:"scopes" yaml:"scopes"`
	ExtraTokenKeys      []string `json:"-" yaml:"extra_token_keys"`
	DeviceFlow          bool     `json:"device_flow" yaml:"device_flow"`
	DeviceCodeURL       string   `json:"device_code_url" yaml:"device_code_url"`
	// Deprecated: Injected MCP in AI Bridge is deprecated and will be removed in a future release.
	MCPURL string `json:"mcp_url" yaml:"mcp_url"`
	// Deprecated: Injected MCP in AI Bridge is deprecated and will be removed in a future release.
	MCPToolAllowRegex string `json:"mcp_tool_allow_regex" yaml:"mcp_tool_allow_regex"`
	// Deprecated: Injected MCP in AI Bridge is deprecated and will be removed in a future release.
	MCPToolDenyRegex string `json:"mcp_tool_deny_regex" yaml:"mcp_tool_deny_regex"`
	// Allows API requesters to match an auth config by a string (e.g. coder.com)
	// instead of by its type. Git clone makes use of this by parsing the URL from:
	// 'Username for "https://github.com":' And sending it to the control plane to
	// match against the `regex`.
	//
	// Git clone makes use of this by parsing the URL from:
	// 'Username for "https://github.com":'
	// And sending it to the control plane to match against the Regex.
	Regex string `json:"regex" yaml:"regex"`
	// The base URL for provider REST API calls (e.g., "https://api.github.com" for
	// GitHub). Derived from defaults when not explicitly configured.
	APIBaseURL string `json:"api_base_url" yaml:"api_base_url"`
	// Shown in the UI to identify the auth config.
	DisplayName string `json:"display_name" yaml:"display_name"`
	// A URL to an icon to display in the UI.
	DisplayIcon string `json:"display_icon" yaml:"display_icon"`
	// Lists the PKCE code challenge methods. The only one supported by Coder is
	// "S256".
	CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported" yaml:"code_challenge_methods_supported"`
}

type ProvisionerConfig struct {
	// The number of built-in terraform provisioners.
	Daemons             serpent.Int64       `json:"daemons" typescript:",notnull"`
	DaemonTypes         serpent.StringArray `json:"daemon_types" typescript:",notnull"`
	DaemonPollInterval  serpent.Duration    `json:"daemon_poll_interval" typescript:",notnull"`
	DaemonPollJitter    serpent.Duration    `json:"daemon_poll_jitter" typescript:",notnull"`
	ForceCancelInterval serpent.Duration    `json:"force_cancel_interval" typescript:",notnull"`
	DaemonPSK           serpent.String      `json:"daemon_psk" typescript:",notnull"`
	// Turns off the reuse of Terraform modules cached at template import for every
	// template in the deployment. Templates cannot opt back in.
	DisableModuleCache serpent.Bool `json:"disable_module_cache" typescript:",notnull"`
}

type RateLimitConfig struct {
	DisableAll serpent.Bool  `json:"disable_all" typescript:",notnull"`
	API        serpent.Int64 `json:"api" typescript:",notnull"`
}

type SwaggerConfig struct {
	Enable serpent.Bool `json:"enable" typescript:",notnull"`
}

type LoggingConfig struct {
	Filter      serpent.StringArray `json:"log_filter" typescript:",notnull"`
	Human       serpent.String      `json:"human" typescript:",notnull"`
	JSON        serpent.String      `json:"json" typescript:",notnull"`
	Stackdriver serpent.String      `json:"stackdriver" typescript:",notnull"`
}

type DangerousConfig struct {
	AllowPathAppSharing         serpent.Bool `json:"allow_path_app_sharing" typescript:",notnull"`
	AllowPathAppSiteOwnerAccess serpent.Bool `json:"allow_path_app_site_owner_access" typescript:",notnull"`
	AllowAllCors                serpent.Bool `json:"allow_all_cors" typescript:",notnull"`
	AllowTemplateAdminStatePull serpent.Bool `json:"allow_template_admin_state_pull" typescript:",notnull"`
	AllowCrossOriginAppRequests serpent.Bool `json:"allow_cross_origin_app_requests" typescript:",notnull"`
}

type UserQuietHoursScheduleConfig struct {
	DefaultSchedule serpent.String `json:"default_schedule" typescript:",notnull"`
	AllowUserCustom serpent.Bool   `json:"allow_user_custom" typescript:",notnull"`
	// TODO: add WindowDuration and the ability to postpone max_deadline by this
	// amount
	// WindowDuration  serpent.Duration `json:"window_duration" typescript:",notnull"`
}

// HealthcheckConfig contains configuration for healthchecks.
type HealthcheckConfig struct {
	Refresh           serpent.Duration `json:"refresh" typescript:",notnull"`
	ThresholdDatabase serpent.Duration `json:"threshold_database" typescript:",notnull"`
}

// RetentionConfig contains configuration for data retention policies.
// These settings control how long various types of data are retained in the database
// before being automatically purged. Setting a value to 0 disables retention for that
// data type (data is kept indefinitely).
type RetentionConfig struct {
	// Controls how long audit log entries are retained. Set to 0 to disable (keep
	// indefinitely).
	AuditLogs serpent.Duration `json:"audit_logs" typescript:",notnull"`
	// Controls how long connection log entries are retained. Set to 0 to disable
	// (keep indefinitely).
	ConnectionLogs serpent.Duration `json:"connection_logs" typescript:",notnull"`
	// Controls how long expired API keys are retained before being deleted. Keys
	// are only deleted if they have been expired for at least this duration.
	// Defaults to 7 days to preserve existing behavior.
	APIKeys serpent.Duration `json:"api_keys" typescript:",notnull"`
	// Controls how long workspace agent logs are retained. Logs are deleted if the
	// agent hasn't connected within this period. Logs from the latest build are
	// always retained regardless of age. Defaults to 7 days to preserve existing
	// behavior.
	WorkspaceAgentLogs serpent.Duration `json:"workspace_agent_logs" typescript:",notnull"`
	// Controls how long boundary audit log entries are retained. Boundary logs
	// record every HTTP request processed by a Boundary confinement proxy. Set to
	// 0 to disable automatic deletion (keep indefinitely). Adjust to match your
	// organization's regulatory requirements.
	BoundaryLogs serpent.Duration `json:"boundary_logs" typescript:",notnull"`
}

type NotificationsConfig struct {
	// The upper limit of attempts to send a notification.
	MaxSendAttempts serpent.Int64 `json:"max_send_attempts" typescript:",notnull"`
	// The minimum time between retries.
	RetryInterval serpent.Duration `json:"retry_interval" typescript:",notnull"`

	// The notifications system buffers message updates in memory to ease pressure on the database.
	// This option controls how often it synchronizes its state with the database. The shorter this value the
	// lower the change of state inconsistency in a non-graceful shutdown - but it also increases load on the
	// database. It is recommended to keep this option at its default value.
	StoreSyncInterval serpent.Duration `json:"sync_interval" typescript:",notnull"`
	// The notifications system buffers message updates in memory to ease pressure on the database.
	// This option controls how many updates are kept in memory. The lower this value the
	// lower the change of state inconsistency in a non-graceful shutdown - but it also increases load on the
	// database. It is recommended to keep this option at its default value.
	StoreSyncBufferSize serpent.Int64 `json:"sync_buffer_size" typescript:",notnull"`

	// How long a notifier should lease a message. This is effectively how long a notification is 'owned'
	// by a notifier, and once this period expires it will be available for lease by another notifier. Leasing
	// is important in order for multiple running notifiers to not pick the same messages to deliver concurrently.
	// This lease period will only expire if a notifier shuts down ungracefully; a dispatch of the notification
	// releases the lease.
	LeasePeriod serpent.Duration `json:"lease_period"`
	// How many notifications a notifier should lease per fetch interval.
	LeaseCount serpent.Int64 `json:"lease_count"`
	// How often to query the database for queued notifications.
	FetchInterval serpent.Duration `json:"fetch_interval"`

	// Which delivery method to use (available options: 'smtp', 'webhook').
	Method serpent.String `json:"method"`
	// How long to wait while a notification is being sent before giving up.
	DispatchTimeout serpent.Duration `json:"dispatch_timeout"`
	// The `email` settings.
	SMTP NotificationsEmailConfig `json:"email" typescript:",notnull"`
	// The webhook settings.
	Webhook NotificationsWebhookConfig `json:"webhook" typescript:",notnull"`
	// The inbox settings.
	Inbox NotificationsInboxConfig `json:"inbox" typescript:",notnull"`
}

// Are either of the notification methods enabled?
func (n *NotificationsConfig) Enabled() bool {
	return n.SMTP.Smarthost != "" || n.Webhook.Endpoint != serpent.URL{}
}

type NotificationsInboxConfig struct {
	Enabled serpent.Bool `json:"enabled" typescript:",notnull"`
}

type NotificationsEmailConfig struct {
	// The sender's address.
	From serpent.String `json:"from" typescript:",notnull"`
	// The intermediary SMTP host through which emails are sent (host:port).
	Smarthost serpent.String `json:"smarthost" typescript:",notnull"`
	// The hostname identifying the SMTP server.
	Hello serpent.String `json:"hello" typescript:",notnull"`

	// Authentication details.
	Auth NotificationsEmailAuthConfig `json:"auth" typescript:",notnull"`
	// The `tls` details.
	TLS NotificationsEmailTLSConfig `json:"tls" typescript:",notnull"`
	// Causes a `tls` connection to be attempted.
	ForceTLS serpent.Bool `json:"force_tls" typescript:",notnull"`
}

type NotificationsEmailAuthConfig struct {
	// The identity for PLAIN auth.
	Identity serpent.String `json:"identity" typescript:",notnull"`
	// The username for LOGIN/PLAIN auth.
	Username serpent.String `json:"username" typescript:",notnull"`
	// The password for LOGIN/PLAIN auth.
	Password serpent.String `json:"password" typescript:",notnull"`
	// File from which to load the password for LOGIN/PLAIN auth.
	PasswordFile serpent.String `json:"password_file" typescript:",notnull"`
}

func (c *NotificationsEmailAuthConfig) Empty() bool {
	return reflect.ValueOf(*c).IsZero()
}

type NotificationsEmailTLSConfig struct {
	// Attempts to upgrade plain connections to TLS.
	StartTLS serpent.Bool `json:"start_tls" typescript:",notnull"`
	// The server name to verify the hostname for the targets.
	ServerName serpent.String `json:"server_name" typescript:",notnull"`
	// Skips target certificate validation.
	InsecureSkipVerify serpent.Bool `json:"insecure_skip_verify" typescript:",notnull"`
	// Specifies the location of the CA certificate to use.
	CAFile serpent.String `json:"ca_file" typescript:",notnull"`
	// Specifies the location of the certificate to use.
	CertFile serpent.String `json:"cert_file" typescript:",notnull"`
	// Specifies the location of the key to use.
	KeyFile serpent.String `json:"key_file" typescript:",notnull"`
}

func (c *NotificationsEmailTLSConfig) Empty() bool {
	return reflect.ValueOf(*c).IsZero()
}

type NotificationsWebhookConfig struct {
	// The URL to which the payload will be sent with an HTTP POST request.
	Endpoint serpent.URL `json:"endpoint" typescript:",notnull"`
}

type PrebuildsConfig struct {
	// Defines how often the workspace prebuilds state should be reconciled.
	ReconciliationInterval serpent.Duration `json:"reconciliation_interval" typescript:",notnull"`

	// Specifies the amount of time to increase the backoff interval when errors
	// occur during reconciliation.
	ReconciliationBackoffInterval serpent.Duration `json:"reconciliation_backoff_interval" typescript:",notnull"`

	// Determines the time window to look back when calculating the number of
	// failed prebuilds, which influences the backoff strategy.
	ReconciliationBackoffLookback serpent.Duration `json:"reconciliation_backoff_lookback" typescript:",notnull"`

	// Defines the maximum number of consecutive failed prebuild attempts allowed
	// before a preset is considered to be in a hard limit state. When a preset
	// hits this limit, no new prebuilds will be created until the limit is reset.
	// The limit is disabled when set to zero.
	FailureHardLimit serpent.Int64 `json:"failure_hard_limit" typescript:"failure_hard_limit"`
}

const (
	annotationFormatDuration = "format_duration"
	annotationEnterpriseKey  = "enterprise"
	annotationSecretKey      = "secret"
	// annotationExternalProxies is used to mark options that are used by workspace
	// proxies. This is used to filter out options that are not relevant.
	annotationExternalProxies = "external_workspace_proxies"
)

// IsWorkspaceProxies returns true if the cli option is used by workspace proxies.
func IsWorkspaceProxies(opt serpent.Option) bool {
	// If it is a bool, use the bool value.
	b, _ := strconv.ParseBool(opt.Annotations[annotationExternalProxies])
	return b
}

func IsSecretDeploymentOption(opt serpent.Option) bool {
	return opt.Annotations.IsSet(annotationSecretKey)
}

func DefaultCacheDir() string {
	defaultCacheDir, err := os.UserCacheDir()
	if err != nil {
		defaultCacheDir = os.TempDir()
	}
	if dir := os.Getenv("CACHE_DIRECTORY"); dir != "" {
		// For compatibility with systemd.
		defaultCacheDir = dir
	}
	if dir := os.Getenv("CLIDOCGEN_CACHE_DIRECTORY"); dir != "" {
		defaultCacheDir = dir
	}
	return filepath.Join(defaultCacheDir, "coder")
}

func DefaultSupportLinks(docsURL string) []LinkConfig {
	version := buildinfo.Version()
	buildInfo := fmt.Sprintf("Version: [`%s`](%s)", version, buildinfo.ExternalURL())

	return []LinkConfig{
		{
			Name:   "Documentation",
			Target: docsURL,
			Icon:   "docs",
		},
		{
			Name:   "Report a bug",
			Target: "https://github.com/coder/coder/issues/new?labels=needs+triage&body=" + buildInfo,
			Icon:   "bug",
		},
		{
			Name:   "Join the Coder Discord",
			Target: "https://discord.gg/coder",
			Icon:   "chat",
		},
		{
			Name:   "Star the Repo",
			Target: "https://github.com/coder/coder",
			Icon:   "star",
		},
	}
}

func removeTrailingVersionInfo(v string) string {
	// Strip build metadata (everything after '+').
	v, _, _ = strings.Cut(v, "+")
	// Strip '-devel' suffix if present.
	v = strings.TrimSuffix(v, "-devel")
	return v
}

func DefaultDocsURL() string {
	version := removeTrailingVersionInfo(buildinfo.Version())
	if version == "v0.0.0" {
		return "https://coder.com/docs"
	}
	return "https://coder.com/docs/@" + version
}

// DeploymentConfig contains both the deployment values and how they're set.
type DeploymentConfig struct {
	Values  *DeploymentValues `json:"config,omitempty"`
	Options serpent.OptionSet `json:"options,omitempty"`
}

func (c *DeploymentValues) Options() serpent.OptionSet {
	// The deploymentGroup variables are used to organize the myriad server options.
	var (
		deploymentGroupNetworking = serpent.Group{
			Name: "Networking",
			YAML: "networking",
		}
		deploymentGroupNetworkingTLS = serpent.Group{
			Parent: &deploymentGroupNetworking,
			Name:   "TLS",
			Description: `Configure TLS / HTTPS for your Coder deployment. If you're running
 Coder behind a TLS-terminating reverse proxy or are accessing Coder over a
 secure link, you can safely ignore these settings.`,
			YAML: "tls",
		}
		deploymentGroupNetworkingHTTP = serpent.Group{
			Parent: &deploymentGroupNetworking,
			Name:   "HTTP",
			YAML:   "http",
		}
		deploymentGroupNetworkingDERP = serpent.Group{
			Parent: &deploymentGroupNetworking,
			Name:   "DERP",
			Description: `Most Coder deployments never have to think about DERP because all connections
 between workspaces and users are peer-to-peer. However, when Coder cannot establish
 a peer to peer connection, Coder uses a distributed relay network backed by
 Tailscale and WireGuard.`,
			YAML: "derp",
		}
		deploymentGroupNetworkingCluster = serpent.Group{
			Parent: &deploymentGroupNetworking,
			Name:   "Cluster",
			Description: `Configure network clustering. Coder Servers in the primary region form a cluster by
communicating directly.`,
			YAML: "cluster",
		}
		deploymentGroupMCP = serpent.Group{
			Name: "MCP",
			YAML: "mcp",
		}
		deploymentGroupIntrospection = serpent.Group{
			Name:        "Introspection",
			Description: `Configure logging, tracing, stat collection, and metrics exporting.`,
			YAML:        "introspection",
		}
		deploymentGroupIntrospectionPPROF = serpent.Group{
			Parent: &deploymentGroupIntrospection,
			Name:   "pprof",
			YAML:   "pprof",
		}
		deploymentGroupIntrospectionStatsCollection = serpent.Group{
			Parent: &deploymentGroupIntrospection,
			Name:   "Stats Collection",
			YAML:   "statsCollection",
		}
		deploymentGroupIntrospectionStatsCollectionUsageStats = serpent.Group{
			Parent: &deploymentGroupIntrospectionStatsCollection,
			Name:   "Usage Stats",
			YAML:   "usageStats",
		}
		deploymentGroupIntrospectionPrometheus = serpent.Group{
			Parent: &deploymentGroupIntrospection,
			Name:   "Prometheus",
			YAML:   "prometheus",
		}
		deploymentGroupIntrospectionTracing = serpent.Group{
			Parent: &deploymentGroupIntrospection,
			Name:   "Tracing",
			YAML:   "tracing",
		}
		deploymentGroupIntrospectionLogging = serpent.Group{
			Parent: &deploymentGroupIntrospection,
			Name:   "Logging",
			YAML:   "logging",
		}
		deploymentGroupIntrospectionHealthcheck = serpent.Group{
			Parent: &deploymentGroupIntrospection,
			Name:   "Health Check",
			YAML:   "healthcheck",
		}
		deploymentGroupOAuth2 = serpent.Group{
			Name:        "OAuth2",
			Description: `Configure OAuth2: GitHub login and user-provisioning, and Coder's own OAuth 2.1 authorization server.`,
			YAML:        "oauth2",
		}
		deploymentGroupOAuth2GitHub = serpent.Group{
			Parent: &deploymentGroupOAuth2,
			Name:   "GitHub",
			YAML:   "github",
		}
		deploymentGroupOAuth2Provider = serpent.Group{
			Parent: &deploymentGroupOAuth2,
			Name:   "Provider",
			YAML:   "provider",
		}
		deploymentGroupOIDC = serpent.Group{
			Name: "OIDC",
			YAML: "oidc",
		}
		deploymentGroupTelemetry = serpent.Group{
			Name: "Telemetry",
			YAML: "telemetry",
			Description: `Telemetry is critical to our ability to improve Coder. We strip all personal
 information before sending data to our servers. Only disable telemetry
 when required by your organization's security policy.`,
		}
		deploymentGroupProvisioning = serpent.Group{
			Name:        "Provisioning",
			Description: `Tune the behavior of the provisioner, which is responsible for creating, updating, and deleting workspace resources.`,
			YAML:        "provisioning",
		}
		deploymentGroupUserQuietHoursSchedule = serpent.Group{
			Name:        "User Quiet Hours Schedule",
			Description: "Allow users to set quiet hours schedules each day for workspaces to avoid workspaces stopping during the day due to template scheduling.",
			YAML:        "userQuietHoursSchedule",
		}
		deploymentGroupDangerous = serpent.Group{
			Name: "⚠️ Dangerous",
			YAML: "dangerous",
		}
		deploymentGroupClient = serpent.Group{
			Name: "Client",
			Description: "These options change the behavior of how clients interact with the Coder. " +
				"Clients include the Coder CLI, Coder Desktop, IDE extensions, and the web UI.",
			YAML: "client",
		}
		deploymentGroupConfig = serpent.Group{
			Name:        "Config",
			Description: `Use a YAML configuration file when your server launch become unwieldy.`,
		}
		deploymentGroupEmail = serpent.Group{
			Name:        "Email",
			Description: "Configure how emails are sent.",
			YAML:        "email",
		}
		deploymentGroupEmailAuth = serpent.Group{
			Name:        "Email Authentication",
			Parent:      &deploymentGroupEmail,
			Description: "Configure SMTP authentication options.",
			YAML:        "emailAuth",
		}
		deploymentGroupEmailTLS = serpent.Group{
			Name:        "Email TLS",
			Parent:      &deploymentGroupEmail,
			Description: "Configure TLS for your SMTP server target.",
			YAML:        "emailTLS",
		}
		deploymentGroupNotifications = serpent.Group{
			Name:        "Notifications",
			YAML:        "notifications",
			Description: "Configure how notifications are processed and delivered.",
		}
		deploymentGroupNotificationsEmail = serpent.Group{
			Name:        "Email",
			Parent:      &deploymentGroupNotifications,
			Description: "Configure how email notifications are sent.",
			YAML:        "email",
		}
		deploymentGroupNotificationsEmailAuth = serpent.Group{
			Name:        "Email Authentication",
			Parent:      &deploymentGroupNotificationsEmail,
			Description: "Configure SMTP authentication options.",
			YAML:        "emailAuth",
		}
		deploymentGroupNotificationsEmailTLS = serpent.Group{
			Name:        "Email TLS",
			Parent:      &deploymentGroupNotificationsEmail,
			Description: "Configure TLS for your SMTP server target.",
			YAML:        "emailTLS",
		}
		deploymentGroupNotificationsWebhook = serpent.Group{
			Name:   "Webhook",
			Parent: &deploymentGroupNotifications,
			YAML:   "webhook",
		}
		deploymentGroupPrebuilds = serpent.Group{
			Name:        "Workspace Prebuilds",
			YAML:        "workspace_prebuilds",
			Description: "Configure how workspace prebuilds behave.",
		}
		deploymentGroupInbox = serpent.Group{
			Name:   "Inbox",
			Parent: &deploymentGroupNotifications,
			YAML:   "inbox",
		}
		deploymentGroupChat = serpent.Group{
			Name:        "Chat",
			YAML:        "chat",
			Description: "Configure the background chat processing daemon.",
		}
		deploymentGroupAIGateway = serpent.Group{
			Name: "AI Gateway",
			YAML: "ai_gateway",
		}
		deploymentGroupAIGatewayProxy = serpent.Group{
			Name: "AI Gateway Proxy",
			YAML: "ai_gateway_proxy",
		}
		deploymentGroupAIBridge = serpent.Group{
			Name: "AI Bridge (Deprecated)",
			YAML: "aibridge",
		}
		deploymentGroupAIBridgeProxy = serpent.Group{
			Name: "AI Bridge Proxy (Deprecated)",
			YAML: "aibridgeproxy",
		}
		deploymentGroupRetention = serpent.Group{
			Name:        "Retention",
			Description: "Configure data retention policies for various database tables. Retention policies automatically purge old data to reduce database size and improve performance. Setting a retention duration to 0 disables automatic purging for that data type.",
			YAML:        "retention",
		}
		deploymentGroupTemplateBuilder = serpent.Group{
			Name: "Template Builder",
			YAML: "templateBuilder",
		}
	)

	httpAddress := serpent.Option{
		Name:        "HTTP Address",
		Description: "HTTP bind address of the server. Unset to disable the HTTP endpoint.",
		Flag:        "http-address",
		Env:         "CODER_HTTP_ADDRESS",
		Default:     "127.0.0.1:3000",
		Value:       &c.HTTPAddress,
		Group:       &deploymentGroupNetworkingHTTP,
		YAML:        "httpAddress",
		Annotations: serpent.Annotations{}.
			Mark(annotationExternalProxies, "true"),
	}
	tlsBindAddress := serpent.Option{
		Name:        "TLS Address",
		Description: "HTTPS bind address of the server.",
		Flag:        "tls-address",
		Env:         "CODER_TLS_ADDRESS",
		Default:     "127.0.0.1:3443",
		Value:       &c.TLS.Address,
		Group:       &deploymentGroupNetworkingTLS,
		YAML:        "address",
		Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
	}
	redirectToAccessURL := serpent.Option{
		Name:        "Redirect to Access URL",
		Description: "Specifies whether to redirect requests that do not match the access URL host.",
		Flag:        "redirect-to-access-url",
		Env:         "CODER_REDIRECT_TO_ACCESS_URL",
		Value:       &c.RedirectToAccessURL,
		Group:       &deploymentGroupNetworking,
		YAML:        "redirectToAccessURL",
	}
	logFilter := serpent.Option{
		Name:          "Log Filter",
		Description:   "Filter debug logs by matching against a given regex. Use .* to match all debug logs.",
		Flag:          "log-filter",
		FlagShorthand: "l",
		Env:           "CODER_LOG_FILTER",
		Value:         &c.Logging.Filter,
		Group:         &deploymentGroupIntrospectionLogging,
		YAML:          "filter",
	}
	emailFrom := serpent.Option{
		Name:        "Email: From Address",
		Description: "The sender's address to use.",
		Flag:        "email-from",
		Env:         "CODER_EMAIL_FROM",
		Value:       &c.Notifications.SMTP.From,
		Group:       &deploymentGroupEmail,
		YAML:        "from",
	}
	emailSmarthost := serpent.Option{
		Name:        "Email: Smarthost",
		Description: "The intermediary SMTP host through which emails are sent.",
		Flag:        "email-smarthost",
		Env:         "CODER_EMAIL_SMARTHOST",
		Value:       &c.Notifications.SMTP.Smarthost,
		Group:       &deploymentGroupEmail,
		YAML:        "smarthost",
	}
	emailHello := serpent.Option{
		Name:        "Email: Hello",
		Description: "The hostname identifying the SMTP server.",
		Flag:        "email-hello",
		Env:         "CODER_EMAIL_HELLO",
		Default:     "localhost",
		Value:       &c.Notifications.SMTP.Hello,
		Group:       &deploymentGroupEmail,
		YAML:        "hello",
	}
	emailForceTLS := serpent.Option{
		Name:        "Email: Force TLS",
		Description: "Force a TLS connection to the configured SMTP smarthost.",
		Flag:        "email-force-tls",
		Env:         "CODER_EMAIL_FORCE_TLS",
		Default:     "false",
		Value:       &c.Notifications.SMTP.ForceTLS,
		Group:       &deploymentGroupEmail,
		YAML:        "forceTLS",
	}
	emailAuthIdentity := serpent.Option{
		Name:        "Email Auth: Identity",
		Description: "Identity to use with PLAIN authentication.",
		Flag:        "email-auth-identity",
		Env:         "CODER_EMAIL_AUTH_IDENTITY",
		Value:       &c.Notifications.SMTP.Auth.Identity,
		Group:       &deploymentGroupEmailAuth,
		YAML:        "identity",
	}
	emailAuthUsername := serpent.Option{
		Name:        "Email Auth: Username",
		Description: "Username to use with PLAIN/LOGIN authentication.",
		Flag:        "email-auth-username",
		Env:         "CODER_EMAIL_AUTH_USERNAME",
		Value:       &c.Notifications.SMTP.Auth.Username,
		Group:       &deploymentGroupEmailAuth,
		YAML:        "username",
	}
	emailAuthPassword := serpent.Option{
		Name:        "Email Auth: Password",
		Description: "Password to use with PLAIN/LOGIN authentication.",
		Flag:        "email-auth-password",
		Env:         "CODER_EMAIL_AUTH_PASSWORD",
		Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
		Value:       &c.Notifications.SMTP.Auth.Password,
		Group:       &deploymentGroupEmailAuth,
	}
	emailAuthPasswordFile := serpent.Option{
		Name:        "Email Auth: Password File",
		Description: "File from which to load password for use with PLAIN/LOGIN authentication.",
		Flag:        "email-auth-password-file",
		Env:         "CODER_EMAIL_AUTH_PASSWORD_FILE",
		Value:       &c.Notifications.SMTP.Auth.PasswordFile,
		Group:       &deploymentGroupEmailAuth,
		YAML:        "passwordFile",
	}
	emailTLSStartTLS := serpent.Option{
		Name:        "Email TLS: StartTLS",
		Description: "Enable STARTTLS to upgrade insecure SMTP connections using TLS.",
		Flag:        "email-tls-starttls",
		Env:         "CODER_EMAIL_TLS_STARTTLS",
		Value:       &c.Notifications.SMTP.TLS.StartTLS,
		Group:       &deploymentGroupEmailTLS,
		YAML:        "startTLS",
	}
	emailTLSServerName := serpent.Option{
		Name:        "Email TLS: Server Name",
		Description: "Server name to verify against the target certificate.",
		Flag:        "email-tls-server-name",
		Env:         "CODER_EMAIL_TLS_SERVERNAME",
		Value:       &c.Notifications.SMTP.TLS.ServerName,
		Group:       &deploymentGroupEmailTLS,
		YAML:        "serverName",
	}
	emailTLSSkipCertVerify := serpent.Option{
		Name:        "Email TLS: Skip Certificate Verification (Insecure)",
		Description: "Skip verification of the target server's certificate (insecure).",
		Flag:        "email-tls-skip-verify",
		Env:         "CODER_EMAIL_TLS_SKIPVERIFY",
		Value:       &c.Notifications.SMTP.TLS.InsecureSkipVerify,
		Group:       &deploymentGroupEmailTLS,
		YAML:        "insecureSkipVerify",
	}
	emailTLSCertAuthorityFile := serpent.Option{
		Name:        "Email TLS: Certificate Authority File",
		Description: "CA certificate file to use.",
		Flag:        "email-tls-ca-cert-file",
		Env:         "CODER_EMAIL_TLS_CACERTFILE",
		Value:       &c.Notifications.SMTP.TLS.CAFile,
		Group:       &deploymentGroupEmailTLS,
		YAML:        "caCertFile",
	}
	emailTLSCertFile := serpent.Option{
		Name:        "Email TLS: Certificate File",
		Description: "Certificate file to use.",
		Flag:        "email-tls-cert-file",
		Env:         "CODER_EMAIL_TLS_CERTFILE",
		Value:       &c.Notifications.SMTP.TLS.CertFile,
		Group:       &deploymentGroupEmailTLS,
		YAML:        "certFile",
	}
	emailTLSCertKeyFile := serpent.Option{
		Name:        "Email TLS: Certificate Key File",
		Description: "Certificate key file to use.",
		Flag:        "email-tls-cert-key-file",
		Env:         "CODER_EMAIL_TLS_CERTKEYFILE",
		Value:       &c.Notifications.SMTP.TLS.KeyFile,
		Group:       &deploymentGroupEmailTLS,
		YAML:        "certKeyFile",
	}
	telemetryEnable := serpent.Option{
		Name:        "Telemetry Enable",
		Description: "Whether telemetry is enabled or not. Coder collects anonymized usage data to help improve our product.",
		Flag:        "telemetry",
		Env:         "CODER_TELEMETRY_ENABLE",
		Default:     strconv.FormatBool(flag.Lookup("test.v") == nil || os.Getenv("CODER_TEST_TELEMETRY_DEFAULT_ENABLE") == "true"),
		Value:       &c.Telemetry.Enable,
		Group:       &deploymentGroupTelemetry,
		YAML:        "enable",
	}
	workspaceHostnameSuffix := serpent.Option{
		Name:        "Workspace Hostname Suffix",
		Description: "Workspace hostnames use this suffix in SSH config and Coder Connect on Coder Desktop. By default it is coder, resulting in names like myworkspace.coder. The suffix must not start with a dot, and must not contain spaces, newlines, or glob characters (* and ?).",
		Flag:        "workspace-hostname-suffix",
		Env:         "CODER_WORKSPACE_HOSTNAME_SUFFIX",
		YAML:        "workspaceHostnameSuffix",
		Group:       &deploymentGroupClient,
		Value:       &c.WorkspaceHostnameSuffix,
		Hidden:      false,
		Default:     "coder",
	}

	// AI Gateway options
	aiGatewayEnabled := serpent.Option{
		Name:        "AI Gateway Enabled",
		Description: "Whether to enable AI Gateway. Use --ai-gateway-embedded-enabled to control whether coderd also starts an in-memory AI Gateway instance.",
		Flag:        "ai-gateway-enabled",
		Env:         "CODER_AI_GATEWAY_ENABLED",
		Value:       &c.AI.BridgeConfig.Enabled,
		Default:     "true",
		Group:       &deploymentGroupAIGateway,
		YAML:        "enabled",
	}
	aiGatewayEmbeddedEnabled := serpent.Option{
		Name:        "AI Gateway Embedded Enabled",
		Description: "Whether to start an in-memory AI Gateway instance inside coderd. Has no effect unless --ai-gateway-enabled is true. Set to false when all AI Gateway traffic is served by standalone AI Gateway instances. Coder Agents requires this option to be set to true.",
		Flag:        "ai-gateway-embedded-enabled",
		Env:         "CODER_AI_GATEWAY_EMBEDDED_ENABLED",
		Value:       &c.AI.BridgeConfig.EmbeddedEnabled,
		Default:     "true",
		Group:       &deploymentGroupAIGateway,
		YAML:        "embedded_enabled",
	}
	aiGatewayInjectCoderMCPTools := serpent.Option{
		Name:        "AI Gateway Inject Coder MCP tools",
		Description: "Deprecated: Injected MCP in AI Gateway is deprecated and will be removed in a future release. Whether to inject Coder's MCP tools into intercepted AI Gateway requests (requires CODER_OAUTH2_PROVIDER_ENABLE and the \"mcp-server-http\" experiment to be enabled).",
		Flag:        "ai-gateway-inject-coder-mcp-tools",
		Env:         "CODER_AI_GATEWAY_INJECT_CODER_MCP_TOOLS",
		Value:       &c.AI.BridgeConfig.InjectCoderMCPTools,
		Default:     "false",
		Group:       &deploymentGroupAIGateway,
		YAML:        "inject_coder_mcp_tools",
		Hidden:      true,
	}
	aiGatewayRetention := serpent.Option{
		Name:        "AI Gateway Data Retention Duration",
		Description: "Length of time to retain data such as interceptions and all related records (token, prompt, tool use).",
		Flag:        "ai-gateway-retention",
		Env:         "CODER_AI_GATEWAY_RETENTION",
		Value:       &c.AI.BridgeConfig.Retention,
		Default:     "60d",
		Group:       &deploymentGroupAIGateway,
		YAML:        "retention",
		Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
	}
	aiGatewayMaxConcurrency := serpent.Option{
		Name:        "AI Gateway Max Concurrency",
		Description: "Maximum number of concurrent AI Gateway requests per replica. Set to 0 to disable (unlimited).",
		Flag:        "ai-gateway-max-concurrency",
		Env:         "CODER_AI_GATEWAY_MAX_CONCURRENCY",
		Value:       &c.AI.BridgeConfig.MaxConcurrency,
		Default:     "0",
		Group:       &deploymentGroupAIGateway,
		YAML:        "max_concurrency",
	}
	aiGatewayRateLimit := serpent.Option{
		Name:        "AI Gateway Rate Limit",
		Description: "Maximum number of AI Gateway requests per second per replica. Set to 0 to disable (unlimited).",
		Flag:        "ai-gateway-rate-limit",
		Env:         "CODER_AI_GATEWAY_RATE_LIMIT",
		Value:       &c.AI.BridgeConfig.RateLimit,
		Default:     "0",
		Group:       &deploymentGroupAIGateway,
		YAML:        "rate_limit",
	}
	aiGatewayStructuredLogging := serpent.Option{
		Name:        "AI Gateway Structured Logging",
		Description: "Emit structured logs for AI Gateway interception records. Use this for exporting these records to external SIEM or observability systems.",
		Flag:        "ai-gateway-structured-logging",
		Env:         "CODER_AI_GATEWAY_STRUCTURED_LOGGING",
		Value:       &c.AI.BridgeConfig.StructuredLogging,
		Default:     "false",
		Group:       &deploymentGroupAIGateway,
		YAML:        "structured_logging",
	}
	aiGatewayStructuredLoggingSource := serpent.Option{
		Name:        "AI Gateway Structured Logging Source",
		Description: "Which process emits AI Gateway interception records when structured logging is enabled: coderd, the gateway, or both. The gateway emits records that are never persisted, such as those dropped by --ai-gateway-disable-content-recording, but cannot report thread_parent_id or thread_root_id. Use both to verify a move from one to the other; records reaching coderd are then reported twice. A standalone gateway must be configured to emit its own records, and its logs shipped rather than coderd's.",
		Flag:        "ai-gateway-structured-logging-source",
		Env:         "CODER_AI_GATEWAY_STRUCTURED_LOGGING_SOURCE",
		Value:       serpent.EnumOf(&c.AI.BridgeConfig.StructuredLoggingSource, AIStructuredLoggingSources...),
		Default:     string(AIStructuredLoggingSourceCoderd),
		Group:       &deploymentGroupAIGateway,
		YAML:        "structured_logging_source",
	}
	aiGatewayDisableContentRecording := serpent.Option{
		Name:        "AI Gateway Disable Content Recording",
		Description: "Stop recording the content of intercepted conversations. No user prompt, tool call or model reasoning record is stored, including tool names and the arguments they were called with. Interceptions and token usage are still recorded, so cost controls, budget enforcement and spend reporting are unaffected. Sessions show no conversation detail, prompt and tool call telemetry report zero, and interceptions are no longer grouped into threads for clients that do not send their own session ID. Combine with --ai-gateway-structured-logging-source=gateway to keep exporting these records to a SIEM instead.",
		Flag:        "ai-gateway-disable-content-recording",
		Env:         "CODER_AI_GATEWAY_DISABLE_CONTENT_RECORDING",
		Value:       &c.AI.BridgeConfig.DisableContentRecording,
		Default:     "false",
		Group:       &deploymentGroupAIGateway,
		YAML:        "disable_content_recording",
	}
	aiGatewayAllowAnyScope := serpent.Option{
		Name:        "AI Gateway Allow Any Scope",
		Description: "Let API keys without the coder:all, user:* or user:read_personal scope use AI Gateway, including keys with the coder:application_connect scope. Use this only while replacing keys that are rejected. This option will be removed in a future release.",
		Flag:        "ai-gateway-allow-any-scope",
		Env:         "CODER_AI_GATEWAY_ALLOW_ANY_SCOPE",
		Value:       &c.AI.BridgeConfig.AllowAnyScope,
		Default:     "false",
		Group:       &deploymentGroupAIGateway,
		YAML:        "allow_any_scope",
	}
	aiGatewayAllowAnyOAuth2Audience := serpent.Option{
		Name:        "AI Gateway Allow Any OAuth2 Audience",
		Description: "Let OAuth2 provider app tokens that were issued for a resource other than this deployment's access URL use AI Gateway. Use this only while replacing tokens that are rejected. This option will be removed in a future release.",
		Flag:        "ai-gateway-allow-any-oauth2-audience",
		Env:         "CODER_AI_GATEWAY_ALLOW_ANY_OAUTH2_AUDIENCE",
		Value:       &c.AI.BridgeConfig.AllowAnyOAuth2Audience,
		Default:     "false",
		Group:       &deploymentGroupAIGateway,
		YAML:        "allow_any_oauth2_audience",
	}
	aiGatewayAPIDumpDir := serpent.Option{
		Name:        "AI Gateway API Dump Directory",
		Description: "Base directory for dumping AI Gateway request/response pairs to disk for debugging. When set, each provider writes under a subdirectory named after the provider. Sensitive headers are redacted. Leave empty to disable.",
		Flag:        "ai-gateway-dump-dir",
		Env:         "CODER_AI_GATEWAY_DUMP_DIR",
		Value:       &c.AI.BridgeConfig.APIDumpDir,
		Default:     "",
		Group:       &deploymentGroupAIGateway,
		YAML:        "api_dump_dir",
	}
	aiGatewayActorHeaderID := serpent.Option{
		Name:        "AI Gateway Actor Header ID",
		Description: "Header name for the authenticated user's ID. Empty disables this header. Requires AI Gateway actor headers to be enabled.",
		Flag:        "ai-gateway-actor-header-id",
		Env:         "CODER_AI_GATEWAY_ACTOR_HEADER_ID",
		Value:       &c.AI.BridgeConfig.ActorHeaderID,
		Default:     "X-AI-Bridge-Actor-ID",
		Group:       &deploymentGroupAIGateway,
		YAML:        "actor_header_id",
	}
	aiGatewayActorHeaderUsername := serpent.Option{
		Name:        "AI Gateway Actor Header Username",
		Description: "Header name for the authenticated user's username. Empty disables this header. Requires AI Gateway actor headers to be enabled.",
		Flag:        "ai-gateway-actor-header-username",
		Env:         "CODER_AI_GATEWAY_ACTOR_HEADER_USERNAME",
		Value:       &c.AI.BridgeConfig.ActorHeaderUsername,
		Default:     "X-AI-Bridge-Actor-Metadata-Username",
		Group:       &deploymentGroupAIGateway,
		YAML:        "actor_header_username",
	}
	aiGatewayActorHeaderEmail := serpent.Option{
		Name:        "AI Gateway Actor Header Email",
		Description: "Header name for the authenticated user's email address. Empty disables this header. Requires AI Gateway actor headers to be enabled. Applies to every configured provider; email is personal information.",
		Flag:        "ai-gateway-actor-header-email",
		Env:         "CODER_AI_GATEWAY_ACTOR_HEADER_EMAIL",
		Value:       &c.AI.BridgeConfig.ActorHeaderEmail,
		Default:     "",
		Group:       &deploymentGroupAIGateway,
		YAML:        "actor_header_email",
	}
	aiGatewaySendActorHeaders := serpent.Option{
		Name: "AI Gateway Send Actor Headers",
		Description: "Add configured headers identifying the authenticated user to intercepted upstream requests. " +
			"Use this when a proxy between AI Gateway and an upstream AI provider needs user identity. " +
			"When enabled, removes client-supplied headers at configured actor-header destinations before adding authenticated values. " +
			"Client headers starting with X-AI-Bridge-Actor are always removed.",
		Flag:    "ai-gateway-send-actor-headers",
		Env:     "CODER_AI_GATEWAY_SEND_ACTOR_HEADERS",
		Value:   &c.AI.BridgeConfig.SendActorHeaders,
		Default: "false",
		Group:   &deploymentGroupAIGateway,
		YAML:    "send_actor_headers",
	}
	aiGatewayAllowBYOK := serpent.Option{
		Name:        "AI Gateway Allow BYOK",
		Description: "Allow users to provide their own LLM API keys or subscriptions. When disabled, only centralized key authentication is permitted.",
		Flag:        "ai-gateway-allow-byok",
		Env:         "CODER_AI_GATEWAY_ALLOW_BYOK",
		Value:       &c.AI.BridgeConfig.AllowBYOK,
		Default:     "true",
		Group:       &deploymentGroupAIGateway,
		YAML:        "allow_byok",
	}

	// validateCircuitBreakerPercent is shared by AI Gateway circuit breaker options
	validateCircuitBreakerPercent := func(value *serpent.Int64) error {
		if value.Value() <= 0 || value.Value() > 100 {
			return xerrors.New("must be between 1 and 100")
		}
		return nil
	}
	aiGatewayCircuitBreakerEnabled := serpent.Option{
		Name:        "AI Gateway Circuit Breaker Enabled",
		Description: "Enable the circuit breaker to protect against cascading failures from upstream AI provider overload (503, 529).",
		Flag:        "ai-gateway-circuit-breaker-enabled",
		Env:         "CODER_AI_GATEWAY_CIRCUIT_BREAKER_ENABLED",
		Value:       &c.AI.BridgeConfig.CircuitBreakerEnabled,
		Default:     "false",
		Group:       &deploymentGroupAIGateway,
		YAML:        "circuit_breaker_enabled",
	}
	aiGatewayCircuitBreakerFailureThreshold := serpent.Option{
		Name:        "AI Gateway Circuit Breaker Failure Threshold",
		Description: "Number of consecutive failures that triggers the circuit breaker to open.",
		Flag:        "ai-gateway-circuit-breaker-failure-threshold",
		Env:         "CODER_AI_GATEWAY_CIRCUIT_BREAKER_FAILURE_THRESHOLD",
		Value:       serpent.Validate(&c.AI.BridgeConfig.CircuitBreakerFailureThreshold, validateCircuitBreakerPercent),
		Default:     "5",
		Hidden:      true,
		Group:       &deploymentGroupAIGateway,
		YAML:        "circuit_breaker_failure_threshold",
	}
	aiGatewayCircuitBreakerInterval := serpent.Option{
		Name:        "AI Gateway Circuit Breaker Interval",
		Description: "Cyclic period of the closed state for clearing internal failure counts.",
		Flag:        "ai-gateway-circuit-breaker-interval",
		Env:         "CODER_AI_GATEWAY_CIRCUIT_BREAKER_INTERVAL",
		Value:       &c.AI.BridgeConfig.CircuitBreakerInterval,
		Default:     "10s",
		Hidden:      true,
		Group:       &deploymentGroupAIGateway,
		YAML:        "circuit_breaker_interval",
		Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
	}
	aiGatewayCircuitBreakerTimeout := serpent.Option{
		Name:        "AI Gateway Circuit Breaker Timeout",
		Description: "How long the circuit breaker stays open before transitioning to half-open state.",
		Flag:        "ai-gateway-circuit-breaker-timeout",
		Env:         "CODER_AI_GATEWAY_CIRCUIT_BREAKER_TIMEOUT",
		Value:       &c.AI.BridgeConfig.CircuitBreakerTimeout,
		Default:     "30s",
		Hidden:      true,
		Group:       &deploymentGroupAIGateway,
		YAML:        "circuit_breaker_timeout",
		Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
	}
	aiGatewayCircuitBreakerMaxRequests := serpent.Option{
		Name:        "AI Gateway Circuit Breaker Max Requests",
		Description: "Maximum number of requests allowed in half-open state before deciding to close or re-open the circuit.",
		Flag:        "ai-gateway-circuit-breaker-max-requests",
		Env:         "CODER_AI_GATEWAY_CIRCUIT_BREAKER_MAX_REQUESTS",
		Value:       serpent.Validate(&c.AI.BridgeConfig.CircuitBreakerMaxRequests, validateCircuitBreakerPercent),
		Default:     "3",
		Hidden:      true,
		Group:       &deploymentGroupAIGateway,
		YAML:        "circuit_breaker_max_requests",
	}
	aiGatewayProxyEnabled := serpent.Option{
		Name:        "AI Gateway Proxy Enabled",
		Description: "Enable the AI Gateway MITM Proxy for intercepting and decrypting AI provider requests.",
		Flag:        "ai-gateway-proxy-enabled",
		Env:         "CODER_AI_GATEWAY_PROXY_ENABLED",
		Value:       &c.AI.BridgeProxyConfig.Enabled,
		Default:     "false",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "enabled",
	}
	aiGatewayProxyListenAddr := serpent.Option{
		Name:        "AI Gateway Proxy Listen Address",
		Description: "The address the AI Gateway Proxy will listen on.",
		Flag:        "ai-gateway-proxy-listen-addr",
		Env:         "CODER_AI_GATEWAY_PROXY_LISTEN_ADDR",
		Value:       &c.AI.BridgeProxyConfig.ListenAddr,
		Default:     ":8888",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "listen_addr",
	}
	aiGatewayProxyTarget := serpent.Option{
		Name:        "AI Gateway Proxy Target",
		Description: "Base URL of the AI Gateway to forward intercepted requests to. Defaults to the embedded AI Gateway address at the Coder access URL plus /api/v2/ai-gateway.",
		Flag:        "ai-gateway-proxy-target",
		Env:         "CODER_AI_GATEWAY_PROXY_TARGET",
		Value:       &c.AI.BridgeProxyConfig.Target,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "target",
	}
	aiGatewayProxyTLSCertFile := serpent.Option{
		Name:        "AI Gateway Proxy TLS Certificate File",
		Description: "Path to the TLS certificate file for the AI Gateway Proxy listener. Must be set together with AI Gateway Proxy TLS Key File.",
		Flag:        "ai-gateway-proxy-tls-cert-file",
		Env:         "CODER_AI_GATEWAY_PROXY_TLS_CERT_FILE",
		Value:       &c.AI.BridgeProxyConfig.TLSCertFile,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "tls_cert_file",
	}
	aiGatewayProxyTLSKeyFile := serpent.Option{
		Name:        "AI Gateway Proxy TLS Key File",
		Description: "Path to the TLS private key file for the AI Gateway Proxy listener. Must be set together with AI Gateway Proxy TLS Certificate File.",
		Flag:        "ai-gateway-proxy-tls-key-file",
		Env:         "CODER_AI_GATEWAY_PROXY_TLS_KEY_FILE",
		Value:       &c.AI.BridgeProxyConfig.TLSKeyFile,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "tls_key_file",
	}
	aiGatewayProxyMITMCertFile := serpent.Option{
		Name:        "AI Gateway Proxy MITM CA Certificate File",
		Description: "Path to the CA certificate file used to intercept (MITM) HTTPS traffic from AI clients. This CA must be trusted by AI clients for the proxy to decrypt their requests.",
		Flag:        "ai-gateway-proxy-cert-file",
		Env:         "CODER_AI_GATEWAY_PROXY_CERT_FILE",
		Value:       &c.AI.BridgeProxyConfig.MITMCertFile,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "cert_file",
	}
	aiGatewayProxyMITMKeyFile := serpent.Option{
		Name:        "AI Gateway Proxy MITM CA Key File",
		Description: "Path to the CA private key file used to intercept (MITM) HTTPS traffic from AI clients.",
		Flag:        "ai-gateway-proxy-key-file",
		Env:         "CODER_AI_GATEWAY_PROXY_KEY_FILE",
		Value:       &c.AI.BridgeProxyConfig.MITMKeyFile,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "key_file",
	}
	aiGatewayProxyDomainAllowlist := serpent.Option{
		Name:        "AI Gateway Proxy Domain Allowlist",
		Description: "Deprecated: This value is now derived automatically from the configured AI Gateway providers' base URLs. Setting this value has no effect. This option will be removed in a future release.",
		Flag:        "ai-gateway-proxy-domain-allowlist",
		Env:         "CODER_AI_GATEWAY_PROXY_DOMAIN_ALLOWLIST",
		Value:       &c.AI.BridgeProxyConfig.DomainAllowlist,
		Default:     "",
		Hidden:      true,
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "domain_allowlist",
	}
	aiGatewayProxyUpstreamProxy := serpent.Option{
		Name:        "AI Gateway Proxy Upstream Proxy",
		Description: "URL of an upstream HTTP proxy to chain tunneled (non-allowlisted) requests through. Format: http://[user:pass@]host:port or https://[user:pass@]host:port.",
		Flag:        "ai-gateway-proxy-upstream",
		Env:         "CODER_AI_GATEWAY_PROXY_UPSTREAM",
		Value:       &c.AI.BridgeProxyConfig.UpstreamProxy,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "upstream_proxy",
	}
	aiGatewayProxyUpstreamProxyCA := serpent.Option{
		Name:        "AI Gateway Proxy Upstream Proxy CA",
		Description: "Path to a PEM-encoded CA certificate to trust for the upstream proxy's TLS connection. Only needed for HTTPS upstream proxies with certificates not trusted by the system. If not provided, the system certificate pool is used.",
		Flag:        "ai-gateway-proxy-upstream-ca",
		Env:         "CODER_AI_GATEWAY_PROXY_UPSTREAM_CA",
		Value:       &c.AI.BridgeProxyConfig.UpstreamProxyCA,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "upstream_proxy_ca",
	}
	mcpAllowedPrivateCIDRs := serpent.Option{
		Name:        "MCP Allowed Private CIDRs",
		Description: "MCP server destinations in private or reserved IP ranges are blocked by default for SSRF protection. This applies to OAuth2 discovery, OAuth2 token and revocation exchanges, and runtime MCP connections from coderd. This option exempts specific CIDRs.",
		Flag:        "mcp-allowed-private-cidrs",
		Env:         "CODER_MCP_ALLOWED_PRIVATE_CIDRS",
		Value:       &c.MCPAllowedPrivateCIDRs,
		Default:     "",
		Group:       &deploymentGroupMCP,
		YAML:        "allowed_private_cidrs",
	}
	aiGatewayProxyAllowedPrivateCIDRs := serpent.Option{
		Name:        "AI Gateway Proxy Allowed Private CIDRs",
		Description: "Comma-separated list of CIDR ranges that are permitted even though they fall within blocked private/reserved IP ranges. By default all private ranges are blocked to prevent SSRF attacks. Use this to allow access to specific internal networks.",
		Flag:        "ai-gateway-proxy-allowed-private-cidrs",
		Env:         "CODER_AI_GATEWAY_PROXY_ALLOWED_PRIVATE_CIDRS",
		Value:       &c.AI.BridgeProxyConfig.AllowedPrivateCIDRs,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "allowed_private_cidrs",
	}
	aiGatewayProxyAPIDumpDir := serpent.Option{
		Name:        "AI Gateway Proxy API Dump Directory",
		Description: "Directory for dumping MITM request/response pairs to disk for debugging. When set, each proxied request produces .req.txt and .resp.txt files organized by provider. Sensitive headers are redacted. Leave empty to disable.",
		Flag:        "ai-gateway-proxy-dump-dir",
		Env:         "CODER_AI_GATEWAY_PROXY_DUMP_DIR",
		Value:       &c.AI.BridgeProxyConfig.APIDumpDir,
		Default:     "",
		Group:       &deploymentGroupAIGatewayProxy,
		YAML:        "api_dump_dir",
	}
	opts := serpent.OptionSet{
		mcpAllowedPrivateCIDRs,
		{
			Name:        "Access URL",
			Description: `The URL that users will use to access the Coder deployment.`,
			Value:       &c.AccessURL,
			Flag:        "access-url",
			Env:         "CODER_ACCESS_URL",
			Group:       &deploymentGroupNetworking,
			YAML:        "accessURL",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Wildcard Access URL",
			Description: "Specifies the wildcard hostname to use for workspace applications in the form \"*.example.com\".",
			Flag:        "wildcard-access-url",
			Env:         "CODER_WILDCARD_ACCESS_URL",
			// Do not use a serpent.URL here. We are intentionally omitting the
			// scheme part of the url (https://), so the standard url parsing
			// will yield unexpected results.
			//
			// We have a validation function to ensure the wildcard url is correct,
			// so use that instead.
			Value: serpent.Validate(&c.WildcardAccessURL, func(value *serpent.String) error {
				if value.Value() == "" {
					return nil
				}
				_, err := appurl.CompileHostnamePattern(value.Value())
				return err
			}),
			Group:       &deploymentGroupNetworking,
			YAML:        "wildcardAccessURL",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Docs URL",
			Description: "Specifies the custom docs URL.",
			Value:       &c.DocsURL,
			Default:     DefaultDocsURL(),
			Flag:        "docs-url",
			Env:         "CODER_DOCS_URL",
			Group:       &deploymentGroupNetworking,
			YAML:        "docsURL",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		redirectToAccessURL,
		{
			Name:        "Autobuild Poll Interval",
			Description: "Interval to poll for scheduled workspace builds.",
			Flag:        "autobuild-poll-interval",
			Env:         "CODER_AUTOBUILD_POLL_INTERVAL",
			Hidden:      true,
			Default:     time.Minute.String(),
			Value:       &c.AutobuildPollInterval,
			YAML:        "autobuildPollInterval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Job Reaper Detect Interval",
			Description: "Interval to poll for hung and pending jobs and automatically terminate them.",
			Flag:        "job-hang-detector-interval",
			Env:         "CODER_JOB_HANG_DETECTOR_INTERVAL",
			Hidden:      true,
			Default:     time.Minute.String(),
			Value:       &c.JobReaperDetectorInterval,
			YAML:        "jobHangDetectorInterval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Shutdown Drain Period",
			Description: "How long to keep serving after a stop signal before the server shuts down. During this period, the server refuses new agent RPC, client coordinate, tailnet RPC, and DERP map websockets with a 503 response, and closes the existing ones one at a time with an equal delay between them. Agents and clients then reconnect to other replicas, spread out over time. Other long-lived connections, such as embedded DERP and workspace app websockets, close when the shutdown ends. Readiness (/healthz) does not change. Set the termination grace period of the process above this value plus the time the shutdown takes. The Helm chart sets it to 60 seconds and does not expose it. The drain runs only on SIGTERM and SIGHUP, not on SIGINT or on Windows. Zero turns off the drain.",
			Flag:        "shutdown-drain-period",
			Env:         "CODER_SHUTDOWN_DRAIN_PERIOD",
			Default:     time.Duration(0).String(),
			Value:       &c.ShutdownDrainPeriod,
			YAML:        "shutdownDrainPeriod",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		httpAddress,
		tlsBindAddress,
		{
			Name:          "Address",
			Description:   "Bind address of the server.",
			Flag:          "address",
			FlagShorthand: "a",
			Env:           "CODER_ADDRESS",
			Hidden:        true,
			Value:         &c.Address,
			UseInstead: serpent.OptionSet{
				httpAddress,
				tlsBindAddress,
			},
			Group:       &deploymentGroupNetworking,
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		// TLS settings
		{
			Name:        "TLS Enable",
			Description: "Whether TLS will be enabled.",
			Flag:        "tls-enable",
			Env:         "CODER_TLS_ENABLE",
			Value:       &c.TLS.Enable,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "enable",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Redirect HTTP to HTTPS",
			Description: "Whether HTTP requests will be redirected to the access URL (if it's a https URL and TLS is enabled). Requests to local IP addresses are never redirected regardless of this setting.",
			Flag:        "tls-redirect-http-to-https",
			Env:         "CODER_TLS_REDIRECT_HTTP_TO_HTTPS",
			Default:     "true",
			Hidden:      true,
			Value:       &c.TLS.RedirectHTTP,
			UseInstead:  serpent.OptionSet{redirectToAccessURL},
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "redirectHTTP",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Certificate Files",
			Description: "Path to each certificate for TLS. It requires a PEM-encoded file. To configure the listener to use a CA certificate, concatenate the primary certificate and the CA certificate together. The primary certificate should appear first in the combined file.",
			Flag:        "tls-cert-file",
			Env:         "CODER_TLS_CERT_FILE",
			Value:       &c.TLS.CertFiles,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "certFiles",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Client CA Files",
			Description: "PEM-encoded Certificate Authority file used for checking the authenticity of client.",
			Flag:        "tls-client-ca-file",
			Env:         "CODER_TLS_CLIENT_CA_FILE",
			Value:       &c.TLS.ClientCAFile,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "clientCAFile",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Client Auth",
			Description: "Policy the server will follow for TLS Client Authentication. Accepted values are \"none\", \"request\", \"require-any\", \"verify-if-given\", or \"require-and-verify\".",
			Flag:        "tls-client-auth",
			Env:         "CODER_TLS_CLIENT_AUTH",
			Default:     "none",
			Value:       &c.TLS.ClientAuth,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "clientAuth",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Key Files",
			Description: "Paths to the private keys for each of the certificates. It requires a PEM-encoded file.",
			Flag:        "tls-key-file",
			Env:         "CODER_TLS_KEY_FILE",
			Value:       &c.TLS.KeyFiles,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "keyFiles",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Minimum Version",
			Description: "Minimum supported version of TLS. Accepted values are \"tls10\", \"tls11\", \"tls12\" or \"tls13\".",
			Flag:        "tls-min-version",
			Env:         "CODER_TLS_MIN_VERSION",
			Default:     "tls12",
			Value:       &c.TLS.MinVersion,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "minVersion",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Client Cert File",
			Description: "Path to certificate for client TLS authentication. It requires a PEM-encoded file.",
			Flag:        "tls-client-cert-file",
			Env:         "CODER_TLS_CLIENT_CERT_FILE",
			Value:       &c.TLS.ClientCertFile,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "clientCertFile",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Client Key File",
			Description: "Path to key for client TLS authentication. It requires a PEM-encoded file.",
			Flag:        "tls-client-key-file",
			Env:         "CODER_TLS_CLIENT_KEY_FILE",
			Value:       &c.TLS.ClientKeyFile,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "clientKeyFile",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Ciphers",
			Description: "Specify specific TLS ciphers that allowed to be used. See https://github.com/golang/go/blob/master/src/crypto/tls/cipher_suites.go#L53-L75.",
			Flag:        "tls-ciphers",
			Env:         "CODER_TLS_CIPHERS",
			Default:     "",
			Value:       &c.TLS.SupportedCiphers,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "tlsCiphers",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "TLS Allow Insecure Ciphers",
			Description: "By default, only ciphers marked as 'secure' are allowed to be used. See https://github.com/golang/go/blob/master/src/crypto/tls/cipher_suites.go#L82-L95.",
			Flag:        "tls-allow-insecure-ciphers",
			Env:         "CODER_TLS_ALLOW_INSECURE_CIPHERS",
			Default:     "false",
			Value:       &c.TLS.AllowInsecureCiphers,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "tlsAllowInsecureCiphers",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		// Derp settings
		{
			Name:        "DERP Server Enable",
			Description: "Whether to enable or disable the embedded DERP relay server.",
			Flag:        "derp-server-enable",
			Env:         "CODER_DERP_SERVER_ENABLE",
			Default:     "true",
			Value:       &c.DERP.Server.Enable,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "enable",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "DERP Server Region ID",
			Description: "Region ID to use for the embedded DERP server.",
			Flag:        "derp-server-region-id",
			Env:         "CODER_DERP_SERVER_REGION_ID",
			Default:     "999",
			Value:       &c.DERP.Server.RegionID,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "regionID",
			Hidden:      true,
			// Does not apply to external proxies as this value is generated.
		},
		{
			Name:        "DERP Server Region Code",
			Description: "Region code to use for the embedded DERP server.",
			Flag:        "derp-server-region-code",
			Env:         "CODER_DERP_SERVER_REGION_CODE",
			Default:     "coder",
			Value:       &c.DERP.Server.RegionCode,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "regionCode",
			Hidden:      true,
			// Does not apply to external proxies as we use the proxy name.
		},
		{
			Name:        "DERP Server Region Name",
			Description: "Region name that for the embedded DERP server.",
			Flag:        "derp-server-region-name",
			Env:         "CODER_DERP_SERVER_REGION_NAME",
			Default:     "Coder Embedded Relay",
			Value:       &c.DERP.Server.RegionName,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "regionName",
			// Does not apply to external proxies as we use the proxy name.
		},
		{
			Name:        "DERP Server STUN Addresses",
			Description: "Addresses for STUN servers to establish P2P connections. It's recommended to have at least two STUN servers to give users the best chance of connecting P2P to workspaces. Each STUN server will get it's own DERP region, with region IDs starting at `--derp-server-region-id + 1`. Use special value 'disable' to turn off STUN completely.",
			Flag:        "derp-server-stun-addresses",
			Env:         "CODER_DERP_SERVER_STUN_ADDRESSES",
			Default:     "stun.l.google.com:19302,stun1.l.google.com:19302,stun2.l.google.com:19302,stun3.l.google.com:19302,stun4.l.google.com:19302",
			Value:       &c.DERP.Server.STUNAddresses,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "stunAddresses",
		},
		{
			Name:        "DERP Server Relay URL",
			Description: "An HTTP URL that is accessible by other replicas to relay DERP traffic. Required for high availability.",
			Flag:        "derp-server-relay-url",
			Env:         "CODER_DERP_SERVER_RELAY_URL",
			Value:       &c.DERP.Server.RelayURL,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "relayURL",
			Annotations: serpent.Annotations{}.
				Mark(annotationEnterpriseKey, "true").
				Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Block Direct Connections",
			Description: "Block peer-to-peer (aka. direct) workspace connections. All workspace connections from the CLI will be proxied through Coder (or custom configured DERP servers) and will never be peer-to-peer when enabled. Workspaces may still reach out to STUN servers to get their address until they are restarted after this change has been made, but new connections will still be proxied regardless.",
			// This cannot be called `disable-direct-connections` because that's
			// already a global CLI flag for CLI connections. This is a
			// deployment-wide flag.
			Flag:  "block-direct-connections",
			Env:   "CODER_BLOCK_DIRECT",
			Value: &c.DERP.Config.BlockDirect,
			Group: &deploymentGroupNetworkingDERP,
			YAML:  "blockDirect", Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "DERP Force WebSockets",
			Description: "Force clients and agents to always use WebSocket to connect to DERP relay servers. By default, DERP uses `Upgrade: derp`, which may cause issues with some reverse proxies. Clients may automatically fallback to WebSocket if they detect an issue with `Upgrade: derp`, but this does not work in all situations.",
			Flag:        "derp-force-websockets",
			Env:         "CODER_DERP_FORCE_WEBSOCKETS",
			Value:       &c.DERP.Config.ForceWebSockets,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "forceWebSockets",
		},
		{
			Name:        "DERP Config URL",
			Description: "URL to fetch a DERP mapping on startup. See: https://tailscale.com/kb/1118/custom-derp-servers/.",
			Flag:        "derp-config-url",
			Env:         "CODER_DERP_CONFIG_URL",
			Value:       &c.DERP.Config.URL,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "url",
		},
		{
			Name:        "DERP Config Path",
			Description: "Path to read a DERP mapping from. See: https://tailscale.com/kb/1118/custom-derp-servers/.",
			Flag:        "derp-config-path",
			Env:         "CODER_DERP_CONFIG_PATH",
			Value:       &c.DERP.Config.Path,
			Group:       &deploymentGroupNetworkingDERP,
			YAML:        "configPath",
		},
		{
			Name:        "Stats Collection Usage Stats Enable",
			Description: "Enable the collection of application and workspace usage along with the associated API endpoints and the template insights page. Disabling this will also disable traffic and connection insights in the deployment stats shown to admins in the bottom bar of the Coder UI, and will prevent Prometheus collection of these values.",
			Flag:        "stats-collection-usage-stats-enable",
			Env:         "CODER_STATS_COLLECTION_USAGE_STATS_ENABLE",
			Default:     "true",
			Value:       &c.StatsCollection.UsageStats.Enable,
			Group:       &deploymentGroupIntrospectionStatsCollectionUsageStats,
			YAML:        "enable",
		},
		// TODO: support Git Auth settings.
		// Prometheus settings
		{
			Name:        "Prometheus Enable",
			Description: "Serve prometheus metrics on the address defined by prometheus address.",
			Flag:        "prometheus-enable",
			Env:         "CODER_PROMETHEUS_ENABLE",
			Value:       &c.Prometheus.Enable,
			Group:       &deploymentGroupIntrospectionPrometheus,
			YAML:        "enable",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Prometheus Address",
			Description: "The bind address to serve prometheus metrics.",
			Flag:        "prometheus-address",
			Env:         "CODER_PROMETHEUS_ADDRESS",
			Default:     "127.0.0.1:2112",
			Value:       &c.Prometheus.Address,
			Group:       &deploymentGroupIntrospectionPrometheus,
			YAML:        "address",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Prometheus Collect Agent Stats",
			Description: "Collect agent stats (may increase charges for metrics storage).",
			Flag:        "prometheus-collect-agent-stats",
			Env:         "CODER_PROMETHEUS_COLLECT_AGENT_STATS",
			Value:       &c.Prometheus.CollectAgentStats,
			Group:       &deploymentGroupIntrospectionPrometheus,
			YAML:        "collect_agent_stats",
		},
		{
			Name:        "Prometheus Aggregate Agent Stats By",
			Description: fmt.Sprintf("When collecting agent stats, aggregate metrics by a given set of comma-separated labels to reduce cardinality. Accepted values are %s.", strings.Join(agentmetrics.LabelAll, ", ")),
			Flag:        "prometheus-aggregate-agent-stats-by",
			Env:         "CODER_PROMETHEUS_AGGREGATE_AGENT_STATS_BY",
			Value: serpent.Validate(&c.Prometheus.AggregateAgentStatsBy, func(value *serpent.StringArray) error {
				if value == nil {
					return nil
				}

				return agentmetrics.ValidateAggregationLabels(value.Value())
			}),
			Group:   &deploymentGroupIntrospectionPrometheus,
			YAML:    "aggregate_agent_stats_by",
			Default: strings.Join(agentmetrics.LabelAll, ","),
		},
		{
			Name: "Prometheus Collect Database Metrics",
			// Some db metrics like transaction information will still be collected.
			// Query metrics blow up the number of unique time series with labels
			// and can be very expensive. So default to not capturing query metrics.
			Description: "Collect database query metrics (may increase charges for metrics storage). " +
				"If set to false, a reduced set of database metrics are still collected.",
			Flag:    "prometheus-collect-db-metrics",
			Env:     "CODER_PROMETHEUS_COLLECT_DB_METRICS",
			Value:   &c.Prometheus.CollectDBMetrics,
			Group:   &deploymentGroupIntrospectionPrometheus,
			YAML:    "collect_db_metrics",
			Default: "false",
		},
		{
			Name:        "Prometheus Collect Workspace Stats",
			Description: "Collect per-workspace stats (may increase charges for metrics storage).",
			Flag:        "prometheus-collect-workspace-stats",
			Env:         "CODER_PROMETHEUS_COLLECT_WORKSPACE_STATS",
			Value:       &c.Prometheus.CollectWorkspaceStats,
			Group:       &deploymentGroupIntrospectionPrometheus,
			YAML:        "collect_workspace_stats",
			Default:     "false",
		},
		// Pprof settings
		{
			Name:        "pprof Enable",
			Description: "Serve pprof metrics on the address defined by pprof address.",
			Flag:        "pprof-enable",
			Env:         "CODER_PPROF_ENABLE",
			Value:       &c.Pprof.Enable,
			Group:       &deploymentGroupIntrospectionPPROF,
			YAML:        "enable",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "pprof Address",
			Description: "The bind address to serve pprof.",
			Flag:        "pprof-address",
			Env:         "CODER_PPROF_ADDRESS",
			Default:     "127.0.0.1:6060",
			Value:       &c.Pprof.Address,
			Group:       &deploymentGroupIntrospectionPPROF,
			YAML:        "address",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		// oAuth settings
		{
			Name:        "OAuth2 GitHub Client ID",
			Description: "Client ID for Login with GitHub.",
			Flag:        "oauth2-github-client-id",
			Env:         "CODER_OAUTH2_GITHUB_CLIENT_ID",
			Value:       &c.OAuth2.Github.ClientID,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "clientID",
		},
		{
			Name:        "OAuth2 GitHub Client Secret",
			Description: "Client secret for Login with GitHub.",
			Flag:        "oauth2-github-client-secret",
			Env:         "CODER_OAUTH2_GITHUB_CLIENT_SECRET",
			Value:       &c.OAuth2.Github.ClientSecret,
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
			Group:       &deploymentGroupOAuth2GitHub,
		},
		{
			Name:        "OAuth2 GitHub Device Flow",
			Description: "Enable device flow for Login with GitHub.",
			Flag:        "oauth2-github-device-flow",
			Env:         "CODER_OAUTH2_GITHUB_DEVICE_FLOW",
			Value:       &c.OAuth2.Github.DeviceFlow,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "deviceFlow",
			Default:     "false",
		},
		{
			Name:        "OAuth2 GitHub Default Provider Enable",
			Description: "Enable the default GitHub OAuth2 provider managed by Coder.",
			Flag:        "oauth2-github-default-provider-enable",
			Env:         "CODER_OAUTH2_GITHUB_DEFAULT_PROVIDER_ENABLE",
			Value:       &c.OAuth2.Github.DefaultProviderEnable,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "defaultProviderEnable",
			Default:     "true",
		},
		{
			Name:        "OAuth2 GitHub Allowed Orgs",
			Description: "Organizations the user must be a member of to Login with GitHub.",
			Flag:        "oauth2-github-allowed-orgs",
			Env:         "CODER_OAUTH2_GITHUB_ALLOWED_ORGS",
			Value:       &c.OAuth2.Github.AllowedOrgs,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "allowedOrgs",
		},
		{
			Name:        "OAuth2 GitHub Allowed Teams",
			Description: "Teams inside organizations the user must be a member of to Login with GitHub. Structured as: `<organization-name>/<team-slug>`.",
			Flag:        "oauth2-github-allowed-teams",
			Env:         "CODER_OAUTH2_GITHUB_ALLOWED_TEAMS",
			Value:       &c.OAuth2.Github.AllowedTeams,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "allowedTeams",
		},
		{
			Name:        "OAuth2 GitHub Allow Signups",
			Description: "Whether new users can sign up with GitHub.",
			Flag:        "oauth2-github-allow-signups",
			Env:         "CODER_OAUTH2_GITHUB_ALLOW_SIGNUPS",
			Value:       &c.OAuth2.Github.AllowSignups,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "allowSignups",
		},
		{
			Name:        "OAuth2 GitHub Allow Everyone",
			Description: "Allow all logins, setting this option means allowed orgs and teams must be empty.",
			Flag:        "oauth2-github-allow-everyone",
			Env:         "CODER_OAUTH2_GITHUB_ALLOW_EVERYONE",
			Value:       &c.OAuth2.Github.AllowEveryone,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "allowEveryone",
		},
		{
			Name:        "OAuth2 GitHub Enterprise Base URL",
			Description: "Base URL of a GitHub Enterprise deployment to use for Login with GitHub.",
			Flag:        "oauth2-github-enterprise-base-url",
			Env:         "CODER_OAUTH2_GITHUB_ENTERPRISE_BASE_URL",
			Value:       &c.OAuth2.Github.EnterpriseBaseURL,
			Group:       &deploymentGroupOAuth2GitHub,
			YAML:        "enterpriseBaseURL",
		},
		{
			Name:        "OAuth2 Provider Enable",
			Description: "Enable the OAuth 2.1 authorization server, which lets external applications (such as MCP clients) obtain tokens for Coder on behalf of users. Disabled by default. When disabled, the OAuth2 endpoints and discovery documents return 404.",
			Flag:        "oauth2-provider-enable",
			Env:         "CODER_OAUTH2_PROVIDER_ENABLE",
			Value:       &c.OAuth2.Provider.Enable,
			Group:       &deploymentGroupOAuth2Provider,
			YAML:        "enable",
			Default:     "false",
		},
		// OIDC settings.
		{
			Name:        "OIDC Allow Signups",
			Description: "Whether new users can sign up with OIDC.",
			Flag:        "oidc-allow-signups",
			Env:         "CODER_OIDC_ALLOW_SIGNUPS",
			Default:     "true",
			Value:       &c.OIDC.AllowSignups,
			Group:       &deploymentGroupOIDC,
			YAML:        "allowSignups",
		},
		{
			Name:        "OIDC Client ID",
			Description: "Client ID to use for Login with OIDC.",
			Flag:        "oidc-client-id",
			Env:         "CODER_OIDC_CLIENT_ID",
			Value:       &c.OIDC.ClientID,
			Group:       &deploymentGroupOIDC,
			YAML:        "clientID",
		},
		{
			Name:        "OIDC Client Secret",
			Description: "Client secret to use for Login with OIDC.",
			Flag:        "oidc-client-secret",
			Env:         "CODER_OIDC_CLIENT_SECRET",
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
			Value:       &c.OIDC.ClientSecret,
			Group:       &deploymentGroupOIDC,
		},
		{
			Name: "OIDC Client Key File",
			Description: "Pem encoded RSA private key to use for oauth2 PKI/JWT authorization. " +
				"This can be used instead of oidc-client-secret if your IDP supports it.",
			Flag:  "oidc-client-key-file",
			Env:   "CODER_OIDC_CLIENT_KEY_FILE",
			YAML:  "oidcClientKeyFile",
			Value: &c.OIDC.ClientKeyFile,
			Group: &deploymentGroupOIDC,
		},
		{
			Name: "OIDC Client Cert File",
			Description: "Pem encoded certificate file to use for oauth2 PKI/JWT authorization. " +
				"The public certificate that accompanies oidc-client-key-file. A standard x509 certificate is expected.",
			Flag:  "oidc-client-cert-file",
			Env:   "CODER_OIDC_CLIENT_CERT_FILE",
			YAML:  "oidcClientCertFile",
			Value: &c.OIDC.ClientCertFile,
			Group: &deploymentGroupOIDC,
		},
		{
			Name:        "OIDC Email Domain",
			Description: "Email domains that clients logging in with OIDC must match.",
			Flag:        "oidc-email-domain",
			Env:         "CODER_OIDC_EMAIL_DOMAIN",
			Value:       &c.OIDC.EmailDomain,
			Group:       &deploymentGroupOIDC,
			YAML:        "emailDomain",
		},
		{
			Name:        "OIDC Issuer URL",
			Description: "Issuer URL to use for Login with OIDC.",
			Flag:        "oidc-issuer-url",
			Env:         "CODER_OIDC_ISSUER_URL",
			Value:       &c.OIDC.IssuerURL,
			Group:       &deploymentGroupOIDC,
			YAML:        "issuerURL",
		},
		{
			Name:        "OIDC Scopes",
			Description: "Scopes to grant when authenticating with OIDC.",
			Flag:        "oidc-scopes",
			Env:         "CODER_OIDC_SCOPES",
			Default:     strings.Join([]string{oidc.ScopeOpenID, "profile", "email"}, ","),
			Value:       &c.OIDC.Scopes,
			Group:       &deploymentGroupOIDC,
			YAML:        "scopes",
		},
		{
			Name:        "OIDC Ignore Email Verified",
			Description: "Ignore the email_verified claim from the upstream provider.",
			Flag:        "oidc-ignore-email-verified",
			Env:         "CODER_OIDC_IGNORE_EMAIL_VERIFIED",
			Value:       &c.OIDC.IgnoreEmailVerified,
			Group:       &deploymentGroupOIDC,
			YAML:        "ignoreEmailVerified",
		},
		{
			Name:        "OIDC Username Field",
			Description: "OIDC claim field to use as the username.",
			Flag:        "oidc-username-field",
			Env:         "CODER_OIDC_USERNAME_FIELD",
			Default:     "preferred_username",
			Value:       &c.OIDC.UsernameField,
			Group:       &deploymentGroupOIDC,
			YAML:        "usernameField",
		},
		{
			Name:        "OIDC Name Field",
			Description: "OIDC claim field to use as the name.",
			Flag:        "oidc-name-field",
			Env:         "CODER_OIDC_NAME_FIELD",
			Default:     "name",
			Value:       &c.OIDC.NameField,
			Group:       &deploymentGroupOIDC,
			YAML:        "nameField",
		},
		{
			Name:        "OIDC Email Field",
			Description: "OIDC claim field to use as the email.",
			Flag:        "oidc-email-field",
			Env:         "CODER_OIDC_EMAIL_FIELD",
			Default:     "email",
			Value:       &c.OIDC.EmailField,
			Group:       &deploymentGroupOIDC,
			YAML:        "emailField",
		},
		{
			Name:        "OIDC Auth URL Parameters",
			Description: "OIDC auth URL parameters to pass to the upstream provider.",
			Flag:        "oidc-auth-url-params",
			Env:         "CODER_OIDC_AUTH_URL_PARAMS",
			Default:     `{"access_type": "offline"}`,
			Value:       &c.OIDC.AuthURLParams,
			Group:       &deploymentGroupOIDC,
			YAML:        "authURLParams",
		},
		{
			Name:        "OIDC Ignore UserInfo",
			Description: "Ignore the userinfo endpoint and only use the ID token for user information.",
			Flag:        "oidc-ignore-userinfo",
			Env:         "CODER_OIDC_IGNORE_USERINFO",
			Default:     "false",
			Value:       &c.OIDC.IgnoreUserInfo,
			Group:       &deploymentGroupOIDC,
			YAML:        "ignoreUserInfo",
		},
		{
			Name: "OIDC Access Token Claims",
			// This is a niche edge case that should not be advertised. Alternatives should
			// be investigated before turning this on. A properly configured IdP should
			// always have a userinfo endpoint which is preferred.
			Hidden: true,
			Description: "Source supplemental user claims from the 'access_token'. This assumes the " +
				"token is a jwt signed by the same issuer as the id_token. Using this requires setting " +
				"'oidc-ignore-userinfo' to true. This setting is not compliant with the OIDC specification " +
				"and is not recommended. Use at your own risk.",
			Flag:    "oidc-access-token-claims",
			Env:     "CODER_OIDC_ACCESS_TOKEN_CLAIMS",
			Default: "false",
			Value:   &c.OIDC.UserInfoFromAccessToken,
			Group:   &deploymentGroupOIDC,
			YAML:    "accessTokenClaims",
		},
		{
			Name: "OIDC Organization Field",
			Description: "This field must be set if using the organization sync feature." +
				" Set to the claim to be used for organizations.",
			Flag: "oidc-organization-field",
			Env:  "CODER_OIDC_ORGANIZATION_FIELD",
			// Empty value means sync is disabled
			Default: "",
			Value:   &c.OIDC.OrganizationField,
			Group:   &deploymentGroupOIDC,
			YAML:    "organizationField",
			Hidden:  true, // Use db runtime config instead
		},
		{
			Name: "OIDC Assign Default Organization",
			Description: "If set to true, users will always be added to the default organization. " +
				"If organization sync is enabled, then the default org is always added to the user's set of expected" +
				"organizations.",
			Flag: "oidc-organization-assign-default",
			Env:  "CODER_OIDC_ORGANIZATION_ASSIGN_DEFAULT",
			// Single org deployments should always have this enabled.
			Default: "true",
			Value:   &c.OIDC.OrganizationAssignDefault,
			Group:   &deploymentGroupOIDC,
			YAML:    "organizationAssignDefault",
			Hidden:  true, // Use db runtime config instead
		},
		{
			Name: "OIDC Organization Sync Mapping",
			Description: "A map of OIDC claims and the organizations in Coder it should map to. " +
				"This is required because organization IDs must be used within Coder.",
			Flag:    "oidc-organization-mapping",
			Env:     "CODER_OIDC_ORGANIZATION_MAPPING",
			Default: "{}",
			Value:   &c.OIDC.OrganizationMapping,
			Group:   &deploymentGroupOIDC,
			YAML:    "organizationMapping",
			Hidden:  true, // Use db runtime config instead
		},
		{
			Name:        "OIDC Group Field",
			Description: "This field must be set if using the group sync feature and the scope name is not 'groups'. Set to the claim to be used for groups.",
			Flag:        "oidc-group-field",
			Env:         "CODER_OIDC_GROUP_FIELD",
			// This value is intentionally blank. If this is empty, then OIDC group
			// behavior is disabled. If 'oidc-scopes' contains 'groups', then the
			// default value will be 'groups'. If the user wants to use a different claim
			// such as 'memberOf', they can override the default 'groups' claim value
			// that comes from the oidc scopes.
			Default: "",
			Value:   &c.OIDC.GroupField,
			Group:   &deploymentGroupOIDC,
			YAML:    "groupField",
		},
		{
			Name:        "OIDC Group Mapping",
			Description: "A map of OIDC group IDs and the group in Coder it should map to. This is useful for when OIDC providers only return group IDs.",
			Flag:        "oidc-group-mapping",
			Env:         "CODER_OIDC_GROUP_MAPPING",
			Default:     "{}",
			Value:       &c.OIDC.GroupMapping,
			Group:       &deploymentGroupOIDC,
			YAML:        "groupMapping",
		},
		{
			Name:        "Enable OIDC Group Auto Create",
			Description: "Automatically creates missing groups from a user's groups claim.",
			Flag:        "oidc-group-auto-create",
			Env:         "CODER_OIDC_GROUP_AUTO_CREATE",
			Default:     "false",
			Value:       &c.OIDC.GroupAutoCreate,
			Group:       &deploymentGroupOIDC,
			YAML:        "enableGroupAutoCreate",
		},
		{
			Name:        "OIDC Regex Group Filter",
			Description: "If provided any group name not matching the regex is ignored. This allows for filtering out groups that are not needed. This filter is applied after the group mapping.",
			Flag:        "oidc-group-regex-filter",
			Env:         "CODER_OIDC_GROUP_REGEX_FILTER",
			Default:     ".*",
			Value:       &c.OIDC.GroupRegexFilter,
			Group:       &deploymentGroupOIDC,
			YAML:        "groupRegexFilter",
		},
		{
			Name:        "OIDC Allowed Groups",
			Description: "If provided any group name not in the list will not be allowed to authenticate. This allows for restricting access to a specific set of groups. This filter is applied after the group mapping and before the regex filter.",
			Flag:        "oidc-allowed-groups",
			Env:         "CODER_OIDC_ALLOWED_GROUPS",
			Default:     "",
			Value:       &c.OIDC.GroupAllowList,
			Group:       &deploymentGroupOIDC,
			YAML:        "groupAllowed",
		},
		{
			Name:        "OIDC User Role Field",
			Description: "This field must be set if using the user roles sync feature. Set this to the name of the claim used to store the user's role. The roles should be sent as an array of strings.",
			Flag:        "oidc-user-role-field",
			Env:         "CODER_OIDC_USER_ROLE_FIELD",
			// This value is intentionally blank. If this is empty, then OIDC user role
			// sync behavior is disabled.
			Default: "",
			Value:   &c.OIDC.UserRoleField,
			Group:   &deploymentGroupOIDC,
			YAML:    "userRoleField",
		},
		{
			Name:        "OIDC User Role Mapping",
			Description: "A map of the OIDC passed in user roles and the groups in Coder it should map to. This is useful if the group names do not match. If mapped to the empty string, the role will ignored.",
			Flag:        "oidc-user-role-mapping",
			Env:         "CODER_OIDC_USER_ROLE_MAPPING",
			Default:     "{}",
			Value:       &c.OIDC.UserRoleMapping,
			Group:       &deploymentGroupOIDC,
			YAML:        "userRoleMapping",
		},
		{
			Name:        "OIDC User Role Default",
			Description: "If user role sync is enabled, these roles are always included for all authenticated users. The 'member' role is always assigned.",
			Flag:        "oidc-user-role-default",
			Env:         "CODER_OIDC_USER_ROLE_DEFAULT",
			Default:     "",
			Value:       &c.OIDC.UserRolesDefault,
			Group:       &deploymentGroupOIDC,
			YAML:        "userRoleDefault",
		},
		{
			Name:        "OpenID Connect sign in text",
			Description: "The text to show on the OpenID Connect sign in button.",
			Flag:        "oidc-sign-in-text",
			Env:         "CODER_OIDC_SIGN_IN_TEXT",
			Default:     "OpenID Connect",
			Value:       &c.OIDC.SignInText,
			Group:       &deploymentGroupOIDC,
			YAML:        "signInText",
		},
		{
			Name:        "OpenID connect icon URL",
			Description: "URL pointing to the icon to use on the OpenID Connect login button.",
			Flag:        "oidc-icon-url",
			Env:         "CODER_OIDC_ICON_URL",
			Value:       &c.OIDC.IconURL,
			Group:       &deploymentGroupOIDC,
			YAML:        "iconURL",
		},
		{
			Name:        "Signups disabled text",
			Description: "The custom text to show on the error page informing about disabled OIDC signups. Markdown format is supported.",
			Flag:        "oidc-signups-disabled-text",
			Env:         "CODER_OIDC_SIGNUPS_DISABLED_TEXT",
			Value:       &c.OIDC.SignupsDisabledText,
			Group:       &deploymentGroupOIDC,
			YAML:        "signupsDisabledText",
		},
		{
			Name: "Skip OIDC issuer checks (not recommended)",
			Description: "OIDC issuer urls must match in the request, the id_token 'iss' claim, and in the well-known configuration. " +
				"This flag disables that requirement, and can lead to an insecure OIDC configuration. It is not recommended to use this flag.",
			Flag:  "dangerous-oidc-skip-issuer-checks",
			Env:   "CODER_DANGEROUS_OIDC_SKIP_ISSUER_CHECKS",
			Value: &c.OIDC.SkipIssuerChecks,
			Group: &deploymentGroupOIDC,
			YAML:  "dangerousSkipIssuerChecks",
		},
		{
			Name: "OIDC Redirect URL",
			Description: "Optional override of the default redirect url which uses the deployment's access url. " +
				"Useful in situations where a deployment has more than 1 domain. Using this setting can also break OIDC, so use with caution.",
			Required:   false,
			Flag:       "oidc-redirect-url",
			Env:        "CODER_OIDC_REDIRECT_URL",
			YAML:       "oidc-redirect-url",
			Value:      &c.OIDC.RedirectURL,
			Group:      &deploymentGroupOIDC,
			UseInstead: nil,
		},
		{
			Name: "OIDC Auto Repair Links",
			Description: "OIDC based users require the IdP issuer and subject in the claims to be static. " +
				"If a new provider is configured, this option is required to be 'true'. It will reset any existing users to the " +
				"previous provider, and match by email on their next login.",
			Required:   false,
			Default:    "true",
			Flag:       "oidc-repair-links",
			Env:        "CODER_OIDC_REPAIR_LINKS",
			YAML:       "oidc-repair-links",
			Value:      &c.OIDC.AutoRepairLinks,
			Group:      &deploymentGroupOIDC,
			UseInstead: nil,
			// This flag should be removed after validation in real deployments. Leaving it
			// as a flag as an escape hatch for now.
			Hidden: true,
		},
		{
			Name: "OIDC Insecure Email Fallback (DANGEROUS)",
			Description: "INSECURE: Allow OIDC logins to fall back to email-based matching when " +
				"the linked_id (issuer+subject) does not match an existing user link. " +
				"Required for IdP brokers that do not issue a stable 'sub' for the same user across connections. " +
				"The existing user_link's linked_id is preserved on fallback. " +
				"Only enable if you understand and accept the risk.",
			Flag:   "dangerous-oidc-email-fallback",
			Env:    "CODER_DANGEROUS_OIDC_EMAIL_FALLBACK",
			YAML:   "dangerousOidcEmailFallback",
			Value:  &c.OIDC.EmailFallback,
			Group:  &deploymentGroupOIDC,
			Hidden: true,
		},
		{
			Name: "OIDC Redirect Allowed Hosts",
			Description: "An allowlist of hostnames that may be used as the host of the OIDC redirect_uri. " +
				"When set, the redirect_uri sent to the OIDC provider is built from the incoming request's Host header " +
				"(validated against this list) instead of from access-url. Every listed host must also be registered " +
				"as a valid redirect URI in the OIDC provider. Ignored when oidc-redirect-url is set.",
			Flag:    "oidc-redirect-allowed-hosts",
			Env:     "CODER_OIDC_REDIRECT_ALLOWED_HOSTS",
			YAML:    "oidcRedirectAllowedHosts",
			Default: "",
			Value:   &c.OIDC.RedirectAllowedHosts,
			Group:   &deploymentGroupOIDC,
			// Niche feature for multi-domain deployments. Surface only to operators who need it.
			Hidden: true,
		},
		// Telemetry settings
		telemetryEnable,
		{
			Hidden: true,
			Name:   "Telemetry (backwards compatibility)",
			// Note the flip-flop of flag and env to maintain backwards
			// compatibility and consistency. Inconsistently, the env
			// was renamed to CODER_TELEMETRY_ENABLE in the past, but
			// the flag was not renamed -enable.
			Flag:       "telemetry-enable",
			Env:        "CODER_TELEMETRY",
			Value:      &c.Telemetry.Enable,
			Group:      &deploymentGroupTelemetry,
			UseInstead: []serpent.Option{telemetryEnable},
		},
		// For local development testing, see scripts/telemetry-server which
		// provides a mock server that prints received telemetry as JSON.
		{
			Name:        "Telemetry URL",
			Description: "URL to send telemetry.",
			Flag:        "telemetry-url",
			Env:         "CODER_TELEMETRY_URL",
			Hidden:      true,
			Default:     "https://telemetry.coder.com",
			Value:       &c.Telemetry.URL,
			Group:       &deploymentGroupTelemetry,
			YAML:        "url",
		},
		// Trace settings
		{
			Name:        "Trace Enable",
			Description: "Whether application tracing data is collected. It exports to a backend configured by environment variables. See: https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/protocol/exporter.md.",
			Flag:        "trace",
			Env:         "CODER_TRACE_ENABLE",
			Value:       &c.Trace.Enable,
			Group:       &deploymentGroupIntrospectionTracing,
			YAML:        "enable",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Trace Honeycomb API Key",
			Description: "Enables trace exporting to Honeycomb.io using the provided API Key.",
			Flag:        "trace-honeycomb-api-key",
			Env:         "CODER_TRACE_HONEYCOMB_API_KEY",
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true").Mark(annotationExternalProxies, "true"),
			Value:       &c.Trace.HoneycombAPIKey,
			Group:       &deploymentGroupIntrospectionTracing,
		},
		{
			Name:        "Capture Logs in Traces",
			Description: "Enables capturing of logs as events in traces. This is useful for debugging, but may result in a very large amount of events being sent to the tracing backend which may incur significant costs.",
			Flag:        "trace-logs",
			Env:         "CODER_TRACE_LOGS",
			Value:       &c.Trace.CaptureLogs,
			Group:       &deploymentGroupIntrospectionTracing,
			YAML:        "captureLogs",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Send Go runtime traces to DataDog",
			Description: "Enables sending Go runtime traces to the local DataDog agent.",
			Flag:        "trace-datadog",
			Env:         "CODER_TRACE_DATADOG",
			Value:       &c.Trace.DataDog,
			Group:       &deploymentGroupIntrospectionTracing,
			YAML:        "dataDog",
			// Hidden until an external user asks for it. For the time being,
			// it's used to detect leaks in dogfood.
			Hidden: true,
			// Default is false because datadog creates a bunch of goroutines that
			// don't get cleaned up and trip the leak detector.
			Default:     "false",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		// Provisioner settings
		{
			Name:        "Provisioner Daemons",
			Description: "Number of provisioner daemons to create on start. If builds are stuck in queued state for a long time, consider increasing this.",
			Flag:        "provisioner-daemons",
			Env:         "CODER_PROVISIONER_DAEMONS",
			Default:     "3",
			Value:       &c.Provisioner.Daemons,
			Group:       &deploymentGroupProvisioning,
			YAML:        "daemons",
		},
		{
			Name: "Provisioner Daemon Types",
			Description: fmt.Sprintf("The supported job types for the built-in provisioners. By default, this is only the terraform type. Supported types: %s.",
				strings.Join([]string{
					string(ProvisionerTypeTerraform), string(ProvisionerTypeEcho),
				}, ",")),
			Flag:    "provisioner-types",
			Env:     "CODER_PROVISIONER_TYPES",
			Hidden:  true,
			Default: string(ProvisionerTypeTerraform),
			Value: serpent.Validate(&c.Provisioner.DaemonTypes, func(values *serpent.StringArray) error {
				if values == nil {
					return nil
				}

				for _, value := range *values {
					if err := ProvisionerTypeValid(value); err != nil {
						return err
					}
				}

				return nil
			}),
			Group: &deploymentGroupProvisioning,
			YAML:  "daemonTypes",
		},
		{
			Name:        "Poll Interval",
			Description: "Deprecated and ignored.",
			Flag:        "provisioner-daemon-poll-interval",
			Env:         "CODER_PROVISIONER_DAEMON_POLL_INTERVAL",
			Default:     time.Second.String(),
			Value:       &c.Provisioner.DaemonPollInterval,
			Group:       &deploymentGroupProvisioning,
			YAML:        "daemonPollInterval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Poll Jitter",
			Description: "Deprecated and ignored.",
			Flag:        "provisioner-daemon-poll-jitter",
			Env:         "CODER_PROVISIONER_DAEMON_POLL_JITTER",
			Default:     (100 * time.Millisecond).String(),
			Value:       &c.Provisioner.DaemonPollJitter,
			Group:       &deploymentGroupProvisioning,
			YAML:        "daemonPollJitter",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Force Cancel Interval",
			Description: "Time to force cancel provisioning tasks that are stuck.",
			Flag:        "provisioner-force-cancel-interval",
			Env:         "CODER_PROVISIONER_FORCE_CANCEL_INTERVAL",
			Default:     (10 * time.Minute).String(),
			Value:       &c.Provisioner.ForceCancelInterval,
			Group:       &deploymentGroupProvisioning,
			YAML:        "forceCancelInterval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Disable Terraform Module Cache",
			Description: "Disable the reuse of Terraform modules and the provider lock file cached at template import for all templates. Modules are re-downloaded on every workspace build. Individual templates cannot opt back in.",
			Flag:        "provisioner-disable-module-cache",
			Env:         "CODER_PROVISIONER_DISABLE_MODULE_CACHE",
			Default:     "false",
			Value:       &c.Provisioner.DisableModuleCache,
			Group:       &deploymentGroupProvisioning,
			YAML:        "disableModuleCache",
		},
		{
			Name:        "Provisioner Daemon Pre-shared Key (PSK)",
			Description: "Pre-shared key to authenticate external provisioner daemons to Coder server.",
			Flag:        "provisioner-daemon-psk",
			Env:         "CODER_PROVISIONER_DAEMON_PSK",
			Value:       &c.Provisioner.DaemonPSK,
			Group:       &deploymentGroupProvisioning,
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
		},
		// RateLimit settings
		{
			Name:        "Disable All Rate Limits",
			Description: "Disables all rate limits. This is not recommended in production.",
			Flag:        "dangerous-disable-rate-limits",
			Env:         "CODER_DANGEROUS_DISABLE_RATE_LIMITS",

			Value:       &c.RateLimit.DisableAll,
			Hidden:      true,
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "API Rate Limit",
			Description: "Maximum number of requests per minute allowed to the API per user, or per IP address for unauthenticated users. Negative values mean no rate limit. Some API endpoints have separate strict rate limits regardless of this value to prevent denial-of-service or brute force attacks.",
			// Change the env from the auto-generated CODER_RATE_LIMIT_API to the
			// old value to avoid breaking existing deployments.
			Env:         "CODER_API_RATE_LIMIT",
			Flag:        "api-rate-limit",
			Default:     "512",
			Value:       &c.RateLimit.API,
			Hidden:      true,
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		// Logging settings
		{
			Name:          "Verbose",
			Description:   "Output debug-level logs.",
			Flag:          "verbose",
			Env:           "CODER_VERBOSE",
			FlagShorthand: "v",
			Hidden:        true,
			UseInstead:    []serpent.Option{logFilter},
			Value:         &c.Verbose,
			Group:         &deploymentGroupIntrospectionLogging,
			YAML:          "verbose",
			Annotations:   serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		logFilter,
		{
			Name:        "Human Log Location",
			Description: "Output human-readable logs to a given file.",
			Flag:        "log-human",
			Env:         "CODER_LOGGING_HUMAN",
			Default:     "/dev/stderr",
			Value:       &c.Logging.Human,
			Group:       &deploymentGroupIntrospectionLogging,
			YAML:        "humanPath",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "JSON Log Location",
			Description: "Output JSON logs to a given file.",
			Flag:        "log-json",
			Env:         "CODER_LOGGING_JSON",
			Default:     "",
			Value:       &c.Logging.JSON,
			Group:       &deploymentGroupIntrospectionLogging,
			YAML:        "jsonPath",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Stackdriver Log Location",
			Description: "Output Stackdriver compatible logs to a given file.",
			Flag:        "log-stackdriver",
			Env:         "CODER_LOGGING_STACKDRIVER",
			Default:     "",
			Value:       &c.Logging.Stackdriver,
			Group:       &deploymentGroupIntrospectionLogging,
			YAML:        "stackdriverPath",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Enable Terraform debug mode",
			Description: "Allow administrators to enable Terraform debug output.",
			Flag:        "enable-terraform-debug-mode",
			Env:         "CODER_ENABLE_TERRAFORM_DEBUG_MODE",
			Default:     "false",
			Value:       &c.EnableTerraformDebugMode,
			Group:       &deploymentGroupIntrospectionLogging,
			YAML:        "enableTerraformDebugMode",
		},
		{
			Name: "Dynamic Parameters Full Evaluation",
			Description: "Evaluate every resource in a template when rendering dynamic parameters, " +
				"instead of only the parameter, preset, and tag blocks and what they reference. " +
				"Slower, and only needed if a template renders incorrectly with the default.",
			Flag:    "dynamic-parameters-full-evaluation",
			Env:     "CODER_DYNAMIC_PARAMETERS_FULL_EVALUATION",
			Default: "false",
			Value:   &c.DynamicParametersFullEvaluation,
			Hidden:  true,
			YAML:    "dynamicParametersFullEvaluation",
		},
		{
			Name: "Additional CSP Policy",
			Description: "Coder configures a Content Security Policy (CSP) to protect against XSS attacks. " +
				"This setting allows you to add additional CSP directives, which can open the attack surface of the deployment. " +
				"Format matches the CSP directive format, e.g. --additional-csp-policy=\"script-src https://example.com\".",
			Flag:  "additional-csp-policy",
			Env:   "CODER_ADDITIONAL_CSP_POLICY",
			YAML:  "additionalCSPPolicy",
			Value: &c.AdditionalCSPPolicy,
			Group: &deploymentGroupNetworkingHTTP,
		},

		// ☢️ Dangerous settings
		{
			Name:        "DANGEROUS: Allow all CORS requests",
			Description: "For security reasons, CORS requests are blocked except between workspace apps owned by the same user. If external requests are required, setting this to true will set all cors headers as '*'. This should never be used in production.",
			Flag:        "dangerous-allow-cors-requests",
			Env:         "CODER_DANGEROUS_ALLOW_CORS_REQUESTS",
			Hidden:      true, // Hidden, should only be used by yarn dev server
			Value:       &c.Dangerous.AllowAllCors,
			Group:       &deploymentGroupDangerous,
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "DANGEROUS: Allow Path App Sharing",
			Description: "Allow workspace apps that are not served from subdomains to be shared. Path-based app sharing is DISABLED by default for security purposes. Path-based apps can make requests to the Coder API and pose a security risk when the workspace serves malicious JavaScript. Path-based apps can be disabled entirely with --disable-path-apps for further security.",
			Flag:        "dangerous-allow-path-app-sharing",
			Env:         "CODER_DANGEROUS_ALLOW_PATH_APP_SHARING",

			Value: &c.Dangerous.AllowPathAppSharing,
			Group: &deploymentGroupDangerous,
		},
		{
			Name:        "DANGEROUS: Allow Site Owners to Access Path Apps",
			Description: "Allow site-owners to access workspace apps from workspaces they do not own. Owners cannot access path-based apps they do not own by default. Path-based apps can make requests to the Coder API and pose a security risk when the workspace serves malicious JavaScript. Path-based apps can be disabled entirely with --disable-path-apps for further security.",
			Flag:        "dangerous-allow-path-app-site-owner-access",
			Env:         "CODER_DANGEROUS_ALLOW_PATH_APP_SITE_OWNER_ACCESS",

			Value: &c.Dangerous.AllowPathAppSiteOwnerAccess,
			Group: &deploymentGroupDangerous,
		},
		{
			Name: "DANGEROUS: Allow Template Admins to Pull Workspace State",
			Description: "Allow anyone who can update a template to download the Terraform state of every workspace built from it, " +
				"even when they cannot connect to those workspaces. Terraform state can hold credentials for the workspace and for its owner. " +
				"This is DISABLED by default: only users who can connect to a workspace and update its template can download its state. " +
				"The default restricts the download only. Template code runs with the state and the owner's credentials during a build, " +
				"so anyone who can update a template can still reach them that way.",
			Flag: "dangerous-allow-template-admin-state-pull",
			Env:  "CODER_DANGEROUS_ALLOW_TEMPLATE_ADMIN_STATE_PULL",

			Value: &c.Dangerous.AllowTemplateAdminStatePull,
			Group: &deploymentGroupDangerous,
		},
		{
			Name:        "DANGEROUS: Allow Cross-origin App Requests",
			Description: "Allow requests that change state or open a WebSocket to reach non-public workspace apps from any origin. By default, Coder refuses them unless they come from the app's own origin or, for apps on the wildcard access URL, another app of the same user. Only enable this if your apps must accept such requests and protect themselves against cross-site request forgery.",
			Flag:        "dangerous-allow-cross-origin-app-requests",
			Env:         "CODER_DANGEROUS_ALLOW_CROSS_ORIGIN_APP_REQUESTS",

			Value: &c.Dangerous.AllowCrossOriginAppRequests,
			Group: &deploymentGroupDangerous,
		},
		// Misc. settings
		{
			Name:        "Experiments",
			Description: "Enable one or more experiments. These are not ready for production. Separate multiple experiments with commas, or enter '*' to opt-in to the experiments that are marked safe.",
			Flag:        "experiments",
			Env:         "CODER_EXPERIMENTS",
			Value:       &c.Experiments,
			YAML:        "experiments",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Update Check",
			Description: "Periodically check for new releases of Coder and inform the owner. The check is performed once per day.",
			Flag:        "update-check",
			Env:         "CODER_UPDATE_CHECK",
			Default: strconv.FormatBool(
				flag.Lookup("test.v") == nil && !buildinfo.IsDev(),
			),
			Value: &c.UpdateCheck,
			YAML:  "updateCheck",
		},
		{
			Name:        "Max Token Lifetime",
			Description: "The maximum lifetime duration users can specify when creating an API token.",
			Flag:        "max-token-lifetime",
			Env:         "CODER_MAX_TOKEN_LIFETIME",
			// The default value is essentially "forever", so just use 100 years.
			// We have to add in the 25 leap days for the frontend to show the
			// "100 years" correctly.
			Default:     ((100 * 365 * time.Hour * 24) + (25 * time.Hour * 24)).String(),
			Value:       &c.Sessions.MaximumTokenDuration,
			Group:       &deploymentGroupNetworkingHTTP,
			YAML:        "maxTokenLifetime",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Maximum Admin Token Lifetime",
			Description: "The maximum lifetime duration administrators can specify when creating an API token.",
			Flag:        "max-admin-token-lifetime",
			Env:         "CODER_MAX_ADMIN_TOKEN_LIFETIME",
			Default:     (7 * 24 * time.Hour).String(),
			Value:       &c.Sessions.MaximumAdminTokenDuration,
			Group:       &deploymentGroupNetworkingHTTP,
			YAML:        "maxAdminTokenLifetime",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Default Token Lifetime",
			Description: "The default lifetime duration for API tokens. This value is used when creating a token without specifying a duration, such as when authenticating the CLI or an IDE plugin.",
			Flag:        "default-token-lifetime",
			Env:         "CODER_DEFAULT_TOKEN_LIFETIME",
			Default:     (7 * 24 * time.Hour).String(),
			Value:       &c.Sessions.DefaultTokenDuration,
			YAML:        "defaultTokenLifetime",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Default OAuth Refresh Lifetime",
			Description: "The default lifetime duration for OAuth2 refresh tokens. This controls how long refresh tokens remain valid after issuance or rotation.",
			Flag:        "default-oauth-refresh-lifetime",
			Env:         "CODER_DEFAULT_OAUTH_REFRESH_LIFETIME",
			Default:     (30 * 24 * time.Hour).String(),
			Value:       &c.Sessions.RefreshDefaultDuration,
			YAML:        "defaultOAuthRefreshLifetime",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Enable swagger endpoint",
			Description: "Expose the swagger endpoint via /swagger.",
			Flag:        "swagger-enable",
			Env:         "CODER_SWAGGER_ENABLE",

			Value: &c.Swagger.Enable,
			YAML:  "enableSwagger",
		},
		{
			Name:        "Proxy Trusted Headers",
			Flag:        "proxy-trusted-headers",
			Env:         "CODER_PROXY_TRUSTED_HEADERS",
			Description: "Headers to trust for forwarding IP addresses. e.g. Cf-Connecting-Ip, True-Client-Ip, X-Forwarded-For.",
			Value:       &c.ProxyTrustedHeaders,
			Group:       &deploymentGroupNetworking,
			YAML:        "proxyTrustedHeaders",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Proxy Trusted Origins",
			Flag:        "proxy-trusted-origins",
			Env:         "CODER_PROXY_TRUSTED_ORIGINS",
			Description: "Origin addresses to respect \"proxy-trusted-headers\" and X-Forwarded-Host for subdomain app routing. e.g. 192.168.1.0/24.",
			Value:       &c.ProxyTrustedOrigins,
			Group:       &deploymentGroupNetworking,
			YAML:        "proxyTrustedOrigins",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name: "Cache Directory",
			Description: "The directory to cache temporary files. If unspecified and $CACHE_DIRECTORY is set, it will be used for compatibility with systemd. " +
				"This directory is NOT safe to be configured as a shared directory across coderd/provisionerd replicas.",
			Flag:    "cache-dir",
			Env:     "CODER_CACHE_DIRECTORY",
			Default: DefaultCacheDir(),
			Value:   &c.CacheDir,
			YAML:    "cacheDir",
		},
		{
			Name:        "Ephemeral Deployment",
			Description: "Controls whether Coder data, including built-in Postgres, will be stored in a temporary directory and deleted when the server is stopped.",
			Flag:        "ephemeral",
			Env:         "CODER_EPHEMERAL",
			Hidden:      true,
			Value:       &c.EphemeralDeployment,
			YAML:        "ephemeralDeployment",
		},
		{
			Name:        "Postgres Connection URL",
			Description: "URL of a PostgreSQL database. If empty, PostgreSQL binaries will be downloaded from Maven (https://repo1.maven.org/maven2) and store all data in the config root. Access the built-in database with \"coder server postgres-builtin-url\". Note that any special characters in the URL must be URL-encoded.",
			Flag:        "postgres-url",
			Env:         "CODER_PG_CONNECTION_URL",
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
			Value:       &c.PostgresURL,
		},
		{
			Name:        "Postgres Auth",
			Description: "Type of auth to use when connecting to postgres. For AWS RDS, using IAM authentication (awsiamrds) is recommended.",
			Flag:        "postgres-auth",
			Env:         "CODER_PG_AUTH",
			Default:     "password",
			Value:       serpent.EnumOf(&c.PostgresAuth, PostgresAuthDrivers...),
			YAML:        "pgAuth",
		},
		{
			Name:        "Postgres Connection Max Open",
			Description: "Maximum number of open connections to the database. Defaults to 10.",
			Flag:        "postgres-conn-max-open",
			Env:         "CODER_PG_CONN_MAX_OPEN",
			Default:     "10",
			Value: serpent.Validate(&c.PostgresConnMaxOpen, func(value *serpent.Int64) error {
				if value.Value() <= 0 {
					return xerrors.New("must be greater than zero")
				}
				return nil
			}),
			YAML: "pgConnMaxOpen",
		},
		{
			Name: "Postgres Connection Max Idle",
			Description: "Maximum number of idle connections to the database. Set to \"auto\" (the default) to use max open / 3. " +
				"Value must be greater or equal to 0; 0 means explicitly no idle connections.",
			Flag:    "postgres-conn-max-idle",
			Env:     "CODER_PG_CONN_MAX_IDLE",
			Default: PostgresConnMaxIdleAuto,
			Value:   &c.PostgresConnMaxIdle,
			YAML:    "pgConnMaxIdle",
		},
		{
			Name: "Workspace Quota Serializable Commits",
			Description: "Commit workspace quota at SERIALIZABLE isolation instead of READ COMMITTED, as releases before the workspace quota fence did. " +
				"Quota commits then retry serialization failures instead of waiting for the quota lock in the database. " +
				"Replicas with and without this option can run together.",
			Flag:    "workspace-quota-serializable-commits",
			Env:     "CODER_WORKSPACE_QUOTA_SERIALIZABLE_COMMITS",
			Default: "false",
			Value:   &c.WorkspaceQuotaSerializableCommits,
			YAML:    "workspaceQuotaSerializableCommits",
			// An escape hatch for operators if READ COMMITTED quota commits
			// misbehave in a deployment. It is not meant to be tuned.
			Hidden: true,
		},
		{
			Name:        "Secure Auth Cookie",
			Description: "Controls if the 'Secure' property is set on browser session cookies.",
			Flag:        "secure-auth-cookie",
			Env:         "CODER_SECURE_AUTH_COOKIE",
			DefaultFn: func() string {
				return strconv.FormatBool(c.AccessURL.Scheme == "https")
			},
			Value:       &c.HTTPCookies.Secure,
			Group:       &deploymentGroupNetworking,
			YAML:        "secureAuthCookie",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "SameSite Auth Cookie",
			Description: "Controls the 'SameSite' property is set on browser session cookies.",
			Flag:        "samesite-auth-cookie",
			Env:         "CODER_SAMESITE_AUTH_COOKIE",
			// Do not allow "strict" same-site cookies. That would potentially break workspace apps.
			Value:       serpent.EnumOf(&c.HTTPCookies.SameSite, "lax", "none"),
			Default:     "lax",
			Group:       &deploymentGroupNetworking,
			YAML:        "sameSiteAuthCookie",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "__Host Prefix Cookies",
			Description: "Recommended to be enabled. Enables `__Host-` prefix for cookies to guarantee they are only set by the right domain. This change is disruptive to any workspaces built before release 2.31, requiring a workspace restart.",
			Flag:        "host-prefix-cookie",
			Env:         "CODER_HOST_PREFIX_COOKIE",
			Value:       serpent.BoolOf(&c.HTTPCookies.EnableHostPrefix),
			// Ideally this is true, however any frontend interactions with the coder api would be broken.
			// So for compatibility reasons, this is set to false.
			Default:     "false",
			Group:       &deploymentGroupNetworking,
			YAML:        "hostPrefixCookie",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Terms of Service URL",
			Description: "A URL to an external Terms of Service that must be accepted by users when logging in.",
			Flag:        "terms-of-service-url",
			Env:         "CODER_TERMS_OF_SERVICE_URL",
			YAML:        "termsOfServiceURL",
			Value:       &c.TermsOfServiceURL,
		},
		{
			Name: "Strict-Transport-Security",
			Description: "Controls if the 'Strict-Transport-Security' header is set on all static file responses. " +
				"This header should only be set if the server is accessed via HTTPS. This value is the MaxAge in seconds of " +
				"the header.",
			Default:     "0",
			Flag:        "strict-transport-security",
			Env:         "CODER_STRICT_TRANSPORT_SECURITY",
			Value:       &c.StrictTransportSecurity,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "strictTransportSecurity",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name: "Strict-Transport-Security Options",
			Description: "Two optional fields can be set in the Strict-Transport-Security header; 'includeSubDomains' and 'preload'. " +
				"The 'strict-transport-security' flag must be set to a non-zero value for these options to be used.",
			Flag:        "strict-transport-security-options",
			Env:         "CODER_STRICT_TRANSPORT_SECURITY_OPTIONS",
			Value:       &c.StrictTransportSecurityOptions,
			Group:       &deploymentGroupNetworkingTLS,
			YAML:        "strictTransportSecurityOptions",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "SSH Keygen Algorithm",
			Description: "The algorithm to use for generating ssh keys. Accepted values are \"ed25519\", \"ecdsa\", or \"rsa4096\".",
			Flag:        "ssh-keygen-algorithm",
			Env:         "CODER_SSH_KEYGEN_ALGORITHM",
			Default:     "ed25519",
			Value:       &c.SSHKeygenAlgorithm,
			YAML:        "sshKeygenAlgorithm",
		},
		{
			Name:        "Metrics Cache Refresh Interval",
			Description: "How frequently metrics are refreshed.",
			Flag:        "metrics-cache-refresh-interval",
			Env:         "CODER_METRICS_CACHE_REFRESH_INTERVAL",
			Hidden:      true,
			Default:     (4 * time.Hour).String(),
			Value:       &c.MetricsCacheRefreshInterval,
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Agent Stat Refresh Interval",
			Description: "How frequently agent stats are recorded.",
			Flag:        "agent-stats-refresh-interval",
			Env:         "CODER_AGENT_STATS_REFRESH_INTERVAL",
			Hidden:      true,
			Default:     (30 * time.Second).String(),
			Value:       &c.AgentStatRefreshInterval,
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Agent Fallback Troubleshooting URL",
			Description: "URL to use for agent troubleshooting when not set in the template.",
			Flag:        "agent-fallback-troubleshooting-url",
			Env:         "CODER_AGENT_FALLBACK_TROUBLESHOOTING_URL",
			Hidden:      true,
			Default:     "https://coder.com/docs/admin/templates/troubleshooting",
			Value:       &c.AgentFallbackTroubleshootingURL,
			YAML:        "agentFallbackTroubleshootingURL",
		},
		{
			Name:        "Browser Only",
			Description: "Whether Coder only allows connections to workspaces via the browser.",
			Flag:        "browser-only",
			Env:         "CODER_BROWSER_ONLY",
			Annotations: serpent.Annotations{}.Mark(annotationEnterpriseKey, "true"),
			Value:       &c.BrowserOnly,
			Group:       &deploymentGroupNetworking,
			YAML:        "browserOnly",
		},
		{
			Name:        "Cluster Host",
			Description: "Hostname or (more commonly) IP to reach this replica for clustering.",
			Flag:        "cluster-host",
			Env:         "CODER_CLUSTER_HOST",
			Annotations: serpent.Annotations{}.Mark(annotationEnterpriseKey, "true"),
			Value:       &c.Cluster.Host,
			Group:       &deploymentGroupNetworkingCluster,
			YAML:        "clusterHost",
		},
		{
			Name:        "SCIM API Key",
			Description: "Enables SCIM and sets the authentication header for the built-in SCIM server. New users are automatically created with OIDC authentication.",
			Flag:        "scim-auth-header",
			Env:         "CODER_SCIM_AUTH_HEADER",
			Annotations: serpent.Annotations{}.Mark(annotationEnterpriseKey, "true").Mark(annotationSecretKey, "true"),
			Value:       &c.SCIMAPIKey,
		},
		{
			Name: "SCIM Use Legacy",
			// The legacy SCIM is a weird mix of SCIM 1.0 and SCIM 2.0
			Description: "Use the legacy SCIM implementation instead of the SCIM 2.0 handler. This is provided for backward compatibility for existing users.",
			Flag:        "scim-use-legacy",
			Env:         "CODER_SCIM_USE_LEGACY",
			YAML:        "scimUseLegacy",
			// TODO: When SCIM 2.0 has been tested more, flip this to false to default to the new scim
			Default:     "true",
			Annotations: serpent.Annotations{}.Mark(annotationEnterpriseKey, "true"),
			Value:       &c.UseLegacySCIM,
		},
		{
			Name:        "External Token Encryption Keys",
			Description: "Encrypt OIDC and Git authentication tokens with AES-256-GCM in the database. The value must be a comma-separated list of base64-encoded keys. Each key, when base64-decoded, must be exactly 32 bytes in length. The first key will be used to encrypt new values. Subsequent keys will be used as a fallback when decrypting. During normal operation it is recommended to only set one key unless you are in the process of rotating keys with the `coder server dbcrypt rotate` command.",
			Flag:        "external-token-encryption-keys",
			Env:         "CODER_EXTERNAL_TOKEN_ENCRYPTION_KEYS",
			Annotations: serpent.Annotations{}.Mark(annotationEnterpriseKey, "true").Mark(annotationSecretKey, "true"),
			Value:       &c.ExternalTokenEncryptionKeys,
		},
		{
			Name:        "Disable Path Apps",
			Description: "Disable workspace apps that are not served from subdomains. Path-based apps can make requests to the Coder API and pose a security risk when the workspace serves malicious JavaScript. This is recommended for security purposes if a --wildcard-access-url is configured.",
			Flag:        "disable-path-apps",
			Env:         "CODER_DISABLE_PATH_APPS",

			Value:       &c.DisablePathApps,
			YAML:        "disablePathApps",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Disable Owner Workspace Access",
			Description: "Remove the permission for the 'owner' role to have workspace execution on all workspaces. This prevents the 'owner' from ssh, apps, and terminal access based on the 'owner' role. They still have their user permissions to access their own workspaces.",
			Flag:        "disable-owner-workspace-access",
			Env:         "CODER_DISABLE_OWNER_WORKSPACE_ACCESS",

			Value:       &c.DisableOwnerWorkspaceExec,
			YAML:        "disableOwnerWorkspaceAccess",
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Disable Workspace Sharing",
			Description: `Disable workspace sharing. Workspace ACL checking is disabled and only owners can have ssh, apps and terminal access to workspaces. Access based on the 'owner' role is also allowed unless disabled via --disable-owner-workspace-access.`,
			Flag:        "disable-workspace-sharing",
			Env:         "CODER_DISABLE_WORKSPACE_SHARING",

			Value: &c.DisableWorkspaceSharing,
			YAML:  "disableWorkspaceSharing",
		},
		{
			Name:        "Disable Chat Sharing",
			Description: "Disable chat and chat project sharing. Existing shares stop granting access and new shares are rejected. Owners keep access to their own chats and projects, and administrators keep only the access their roles grant.",
			Flag:        "disable-chat-sharing",
			Env:         "CODER_DISABLE_CHAT_SHARING",

			Value: &c.DisableChatSharing,
			YAML:  "disableChatSharing",
		},
		{
			Name:        "Disable Chat Caller-supplied Tools",
			Description: "Disable caller-supplied tools in chats. Chat requests that include unsafe_dynamic_tools or inline_mcp_servers are rejected, and existing chats run without their dynamic tools and inline MCP servers.",
			Flag:        "disable-chat-caller-supplied-tools",
			Env:         "CODER_DISABLE_CHAT_CALLER_SUPPLIED_TOOLS",

			Value: &c.DisableChatCallerSuppliedTools,
			YAML:  "disableChatCallerSuppliedTools",
		},
		{
			Name:        "Disable Workspace Agent Context Sync",
			Description: "Stop persisting workspace agent context snapshots (instructions, skills, and MCP state used for pinned chat context). When set, coderd rejects agent context pushes as unimplemented and agents stop sending them; chats cannot pin workspace context. Use this to shed the database write load of context sync on large deployments.",
			Flag:        "disable-workspace-agent-context-sync",
			Env:         "CODER_DISABLE_WORKSPACE_AGENT_CONTEXT_SYNC",

			Value: &c.DisableWorkspaceAgentContextSync,
			YAML:  "disableWorkspaceAgentContextSync",
		},
		{
			Name:        "Disable User Secret File Path",
			Description: "Disable Coder-managed file path delivery for user secrets. Stored paths remain until users clear them and resume if this setting is turned off.",
			Flag:        "disable-user-secret-file-path",
			Env:         "CODER_DISABLE_USER_SECRET_FILE_PATH",

			Value: &c.DisableUserSecretFilePath,
			YAML:  "disableUserSecretFilePath",
		},
		{
			Name:        "Session Duration",
			Description: "The token expiry duration for browser sessions. Sessions may last longer if they are actively making requests, but this functionality can be disabled via --disable-session-expiry-refresh.",
			Flag:        "session-duration",
			Env:         "CODER_SESSION_DURATION",
			Default:     (24 * time.Hour).String(),
			Value:       &c.Sessions.DefaultDuration,
			Group:       &deploymentGroupNetworkingHTTP,
			YAML:        "sessionDuration",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Disable Session Expiry Refresh",
			Description: "Disable automatic session expiry bumping due to activity. This forces all sessions to become invalid after the session expiry duration has been reached.",
			Flag:        "disable-session-expiry-refresh",
			Env:         "CODER_DISABLE_SESSION_EXPIRY_REFRESH",

			Value: &c.Sessions.DisableExpiryRefresh,
			Group: &deploymentGroupNetworkingHTTP,
			YAML:  "disableSessionExpiryRefresh",
		},
		{
			Name:        "Disable Password Authentication",
			Description: "Disable password authentication. This is recommended for security purposes in production deployments that rely on an identity provider. This applies to all users, including owners. Ensure an owner can sign in through your identity provider before enabling this. To recover access, unset this option, restart the server, and use `coder server create-admin-user` if needed.",
			Flag:        "disable-password-auth",
			Env:         "CODER_DISABLE_PASSWORD_AUTH",

			Value: &c.DisablePasswordAuth,
			Group: &deploymentGroupNetworkingHTTP,
			YAML:  "disablePasswordAuth",
		},
		{
			Name:          "Config Path",
			Description:   `Specify a YAML file to load configuration from.`,
			Flag:          "config",
			Env:           "CODER_CONFIG_PATH",
			FlagShorthand: "c",
			Hidden:        false,
			Group:         &deploymentGroupConfig,
			Value:         &c.Config,
		},
		{
			Name:        "SSH Host Prefix",
			Description: "Deprecated: use workspace-hostname-suffix instead. The SSH deployment prefix is used in the Host of the ssh config.",
			Flag:        "ssh-hostname-prefix",
			Env:         "CODER_SSH_HOSTNAME_PREFIX",
			YAML:        "sshHostnamePrefix",
			Group:       &deploymentGroupClient,
			Value:       &c.SSHConfig.DeploymentName,
			Hidden:      true,
			Default:     "coder.",
			UseInstead:  serpent.OptionSet{workspaceHostnameSuffix},
		},
		workspaceHostnameSuffix,
		{
			Name: "SSH Config Options",
			Description: "These SSH config options are added to the SSH config that clients generate. " +
				"Provide options in \"key=value\" or \"key value\" format separated by commas. " +
				"Using this incorrectly can break SSH to your deployment, use cautiously. " +
				"Clients apply only connection settings such as timeouts, keepalives, connection sharing, " +
				"algorithms, authentication methods and logging, plus ForwardAgent yes or no " +
				"and SetEnv NAME=value pairs without quotes, backslashes, '#', '$' or '%'; the server warns about others at startup. " +
				"The following options are not allowed: " +
				"Host, Match, Include, ProxyCommand, ProxyJump, LocalCommand, PermitLocalCommand, " +
				"RemoteCommand, KnownHostsCommand, PKCS11Provider, SecurityKeyProvider, " +
				"SmartcardDevice, XAuthLocation. " +
				"Option values must not contain newline, carriage return, or NUL characters.",
			Flag:   "ssh-config-options",
			Env:    "CODER_SSH_CONFIG_OPTIONS",
			YAML:   "sshConfigOptions",
			Group:  &deploymentGroupClient,
			Value:  &c.SSHConfig.SSHConfigOptions,
			Hidden: false,
		},
		{
			Name:        "CLI Upgrade Message",
			Description: "The upgrade message to display to users when a client/server mismatch is detected. By default it instructs users to update using 'curl -fsSL https://coder.com/install.sh | sh'.",
			Flag:        "cli-upgrade-message",
			Env:         "CODER_CLI_UPGRADE_MESSAGE",
			YAML:        "cliUpgradeMessage",
			Group:       &deploymentGroupClient,
			Value:       &c.CLIUpgradeMessage,
			Hidden:      false,
		},
		{
			Name: "Write Config",
			Description: `
Write out the current server config as YAML to stdout.`,
			Flag:        "write-config",
			Group:       &deploymentGroupConfig,
			Hidden:      false,
			Value:       &c.WriteConfig,
			Annotations: serpent.Annotations{}.Mark(annotationExternalProxies, "true"),
		},
		{
			Name:        "Support Links",
			Description: "Support links to display in the top right drop down menu.",
			Env:         "CODER_SUPPORT_LINKS",
			Flag:        "support-links",
			YAML:        "supportLinks",
			Value:       &c.Support.Links,
			Hidden:      false,
		},
		{
			// Env handling is done in cli.ReadExternalAuthProvidersFromEnv
			Name:        "External Auth Providers",
			Description: "External Authentication providers.",
			YAML:        "externalAuthProviders",
			Flag:        "external-auth-providers",
			Value:       &c.ExternalAuthConfigs,
			Hidden:      true,
		},
		{
			Name:        "External Auth GitHub Default Provider Enable",
			Description: "Enable the default GitHub external auth provider managed by Coder.",
			Flag:        "external-auth-github-default-provider-enable",
			Env:         "CODER_EXTERNAL_AUTH_GITHUB_DEFAULT_PROVIDER_ENABLE",
			YAML:        "externalAuthGithubDefaultProviderEnable",
			Value:       &c.ExternalAuthGithubDefaultProviderEnable,
			Default:     "true",
		},
		{
			Name:        "Custom wgtunnel Host",
			Description: `Hostname of HTTPS server that runs https://github.com/coder/wgtunnel. By default, this will pick the best available wgtunnel server hosted by Coder. e.g. "tunnel.example.com".`,
			Flag:        "wg-tunnel-host",
			Env:         "WGTUNNEL_HOST",
			YAML:        "wgtunnelHost",
			Value:       &c.WgtunnelHost,
			Default:     "", // empty string means pick best server
			Hidden:      true,
		},
		{
			Name: "Setup Token",
			Description: "The token that must be supplied to create the first user when the " +
				"deployment is published through a try.coder.app tunnel. When empty, the " +
				"server generates one and prints it at startup. It must be at least 24 characters.",
			Flag:        "setup-token",
			Env:         "CODER_SETUP_TOKEN",
			Value:       &c.SetupToken,
			Group:       &deploymentGroupNetworking,
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
		},
		{
			Name:        "Proxy Health Check Interval",
			Description: "The interval in which coderd should be checking the status of workspace proxies.",
			Flag:        "proxy-health-interval",
			Env:         "CODER_PROXY_HEALTH_INTERVAL",
			Default:     (time.Minute).String(),
			Value:       &c.ProxyHealthStatusInterval,
			Group:       &deploymentGroupNetworkingHTTP,
			YAML:        "proxyHealthInterval",
			Annotations: serpent.Annotations{}.
				Mark(annotationEnterpriseKey, "true").
				Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Default Quiet Hours Schedule",
			Description: "The default daily cron schedule applied to users that haven't set a custom quiet hours schedule themselves. The quiet hours schedule determines when workspaces will be force stopped due to the template's autostop requirement, and will set the max deadline to the start of the user's quiet hours window on the next day that the template's autostop requirement applies (or default). The format is the same as the standard cron format, but the day-of-month, month and day-of-week must be *. Only one hour and minute can be specified (ranges or comma separated values are not supported).",
			Flag:        "default-quiet-hours-schedule",
			Env:         "CODER_QUIET_HOURS_DEFAULT_SCHEDULE",
			Default:     "CRON_TZ=UTC 0 0 * * *",
			Value:       &c.UserQuietHoursSchedule.DefaultSchedule,
			Group:       &deploymentGroupUserQuietHoursSchedule,
			YAML:        "defaultQuietHoursSchedule",
		},
		{
			Name:        "Allow Custom Quiet Hours",
			Description: "Allow users to set their own quiet hours schedule for workspaces to stop in (depending on template autostop requirement settings). If false, users can't change their quiet hours schedule and the site default is always used.",
			Flag:        "allow-custom-quiet-hours",
			Env:         "CODER_ALLOW_CUSTOM_QUIET_HOURS",
			Default:     "true",
			Value:       &c.UserQuietHoursSchedule.AllowUserCustom,
			Group:       &deploymentGroupUserQuietHoursSchedule,
			YAML:        "allowCustomQuietHours",
		},
		{
			Name:        "Web Terminal Renderer",
			Description: "The renderer to use when opening a web terminal. Valid values are 'canvas', 'webgl', or 'dom'.",
			Flag:        "web-terminal-renderer",
			Env:         "CODER_WEB_TERMINAL_RENDERER",
			Default:     "canvas",
			Value:       &c.WebTerminalRenderer,
			Group:       &deploymentGroupClient,
			YAML:        "webTerminalRenderer",
		},
		{
			Name: "Allow Workspace Renames",
			Description: "Deprecated: use the per-template \"Allow workspace renames\" setting instead. " +
				"While set, it force-enables renames for every template in the deployment. " +
				"WARNING: Renaming a workspace can cause Terraform resources that depend on the " +
				"workspace name to be destroyed and recreated, potentially causing data loss.",
			Flag:    "allow-workspace-renames",
			Env:     "CODER_ALLOW_WORKSPACE_RENAMES",
			Default: "false",
			Hidden:  true,
			Value:   &c.AllowWorkspaceRenames,
			YAML:    "allowWorkspaceRenames",
		},
		// Healthcheck Options
		{
			Name:        "Health Check Refresh",
			Description: "Refresh interval for healthchecks.",
			Flag:        "health-check-refresh",
			Env:         "CODER_HEALTH_CHECK_REFRESH",
			Default:     (10 * time.Minute).String(),
			Value:       &c.Healthcheck.Refresh,
			Group:       &deploymentGroupIntrospectionHealthcheck,
			YAML:        "refresh",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Health Check Threshold: Database",
			Description: "The threshold for the database health check. If the median latency of the database exceeds this threshold over 5 attempts, the database is considered unhealthy. The default value is 15ms.",
			Flag:        "health-check-threshold-database",
			Env:         "CODER_HEALTH_CHECK_THRESHOLD_DATABASE",
			Default:     (15 * time.Millisecond).String(),
			Value:       &c.Healthcheck.ThresholdDatabase,
			Group:       &deploymentGroupIntrospectionHealthcheck,
			YAML:        "thresholdDatabase",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		// Email options
		emailFrom,
		emailSmarthost,
		emailHello,
		emailForceTLS,
		emailAuthIdentity,
		emailAuthUsername,
		emailAuthPassword,
		emailAuthPasswordFile,
		emailTLSStartTLS,
		emailTLSServerName,
		emailTLSSkipCertVerify,
		emailTLSCertAuthorityFile,
		emailTLSCertFile,
		emailTLSCertKeyFile,
		// Notifications Options
		{
			Name:        "Notifications: Method",
			Description: "Which delivery method to use (available options: 'smtp', 'webhook').",
			Flag:        "notifications-method",
			Env:         "CODER_NOTIFICATIONS_METHOD",
			Value:       &c.Notifications.Method,
			Default:     "smtp",
			Group:       &deploymentGroupNotifications,
			YAML:        "method",
		},
		{
			Name:        "Notifications: Dispatch Timeout",
			Description: "How long to wait while a notification is being sent before giving up.",
			Flag:        "notifications-dispatch-timeout",
			Env:         "CODER_NOTIFICATIONS_DISPATCH_TIMEOUT",
			Value:       &c.Notifications.DispatchTimeout,
			Default:     time.Minute.String(),
			Group:       &deploymentGroupNotifications,
			YAML:        "dispatchTimeout",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Notifications: Email: From Address",
			Description: "The sender's address to use.",
			Flag:        "notifications-email-from",
			Env:         "CODER_NOTIFICATIONS_EMAIL_FROM",
			Value:       &c.Notifications.SMTP.From,
			Group:       &deploymentGroupNotificationsEmail,
			YAML:        "from",
			UseInstead:  serpent.OptionSet{emailFrom},
		},
		{
			Name:        "Notifications: Email: Smarthost",
			Description: "The intermediary SMTP host through which emails are sent.",
			Flag:        "notifications-email-smarthost",
			Env:         "CODER_NOTIFICATIONS_EMAIL_SMARTHOST",
			Value:       &c.Notifications.SMTP.Smarthost,
			Group:       &deploymentGroupNotificationsEmail,
			YAML:        "smarthost",
			UseInstead:  serpent.OptionSet{emailSmarthost},
		},
		{
			Name:        "Notifications: Email: Hello",
			Description: "The hostname identifying the SMTP server.",
			Flag:        "notifications-email-hello",
			Env:         "CODER_NOTIFICATIONS_EMAIL_HELLO",
			Value:       &c.Notifications.SMTP.Hello,
			Group:       &deploymentGroupNotificationsEmail,
			YAML:        "hello",
			UseInstead:  serpent.OptionSet{emailHello},
		},
		{
			Name:        "Notifications: Email: Force TLS",
			Description: "Force a TLS connection to the configured SMTP smarthost.",
			Flag:        "notifications-email-force-tls",
			Env:         "CODER_NOTIFICATIONS_EMAIL_FORCE_TLS",
			Value:       &c.Notifications.SMTP.ForceTLS,
			Group:       &deploymentGroupNotificationsEmail,
			YAML:        "forceTLS",
			UseInstead:  serpent.OptionSet{emailForceTLS},
		},
		{
			Name:        "Notifications: Email Auth: Identity",
			Description: "Identity to use with PLAIN authentication.",
			Flag:        "notifications-email-auth-identity",
			Env:         "CODER_NOTIFICATIONS_EMAIL_AUTH_IDENTITY",
			Value:       &c.Notifications.SMTP.Auth.Identity,
			Group:       &deploymentGroupNotificationsEmailAuth,
			YAML:        "identity",
			UseInstead:  serpent.OptionSet{emailAuthIdentity},
		},
		{
			Name:        "Notifications: Email Auth: Username",
			Description: "Username to use with PLAIN/LOGIN authentication.",
			Flag:        "notifications-email-auth-username",
			Env:         "CODER_NOTIFICATIONS_EMAIL_AUTH_USERNAME",
			Value:       &c.Notifications.SMTP.Auth.Username,
			Group:       &deploymentGroupNotificationsEmailAuth,
			YAML:        "username",
			UseInstead:  serpent.OptionSet{emailAuthUsername},
		},
		{
			Name:        "Notifications: Email Auth: Password",
			Description: "Password to use with PLAIN/LOGIN authentication.",
			Flag:        "notifications-email-auth-password",
			Env:         "CODER_NOTIFICATIONS_EMAIL_AUTH_PASSWORD",
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
			Value:       &c.Notifications.SMTP.Auth.Password,
			Group:       &deploymentGroupNotificationsEmailAuth,
			UseInstead:  serpent.OptionSet{emailAuthPassword},
		},
		{
			Name:        "Notifications: Email Auth: Password File",
			Description: "File from which to load password for use with PLAIN/LOGIN authentication.",
			Flag:        "notifications-email-auth-password-file",
			Env:         "CODER_NOTIFICATIONS_EMAIL_AUTH_PASSWORD_FILE",
			Value:       &c.Notifications.SMTP.Auth.PasswordFile,
			Group:       &deploymentGroupNotificationsEmailAuth,
			YAML:        "passwordFile",
			UseInstead:  serpent.OptionSet{emailAuthPasswordFile},
		},
		{
			Name:        "Notifications: Email TLS: StartTLS",
			Description: "Enable STARTTLS to upgrade insecure SMTP connections using TLS.",
			Flag:        "notifications-email-tls-starttls",
			Env:         "CODER_NOTIFICATIONS_EMAIL_TLS_STARTTLS",
			Value:       &c.Notifications.SMTP.TLS.StartTLS,
			Group:       &deploymentGroupNotificationsEmailTLS,
			YAML:        "startTLS",
			UseInstead:  serpent.OptionSet{emailTLSStartTLS},
		},
		{
			Name:        "Notifications: Email TLS: Server Name",
			Description: "Server name to verify against the target certificate.",
			Flag:        "notifications-email-tls-server-name",
			Env:         "CODER_NOTIFICATIONS_EMAIL_TLS_SERVERNAME",
			Value:       &c.Notifications.SMTP.TLS.ServerName,
			Group:       &deploymentGroupNotificationsEmailTLS,
			YAML:        "serverName",
			UseInstead:  serpent.OptionSet{emailTLSServerName},
		},
		{
			Name:        "Notifications: Email TLS: Skip Certificate Verification (Insecure)",
			Description: "Skip verification of the target server's certificate (insecure).",
			Flag:        "notifications-email-tls-skip-verify",
			Env:         "CODER_NOTIFICATIONS_EMAIL_TLS_SKIPVERIFY",
			Value:       &c.Notifications.SMTP.TLS.InsecureSkipVerify,
			Group:       &deploymentGroupNotificationsEmailTLS,
			YAML:        "insecureSkipVerify",
			UseInstead:  serpent.OptionSet{emailTLSSkipCertVerify},
		},
		{
			Name:        "Notifications: Email TLS: Certificate Authority File",
			Description: "CA certificate file to use.",
			Flag:        "notifications-email-tls-ca-cert-file",
			Env:         "CODER_NOTIFICATIONS_EMAIL_TLS_CACERTFILE",
			Value:       &c.Notifications.SMTP.TLS.CAFile,
			Group:       &deploymentGroupNotificationsEmailTLS,
			YAML:        "caCertFile",
			UseInstead:  serpent.OptionSet{emailTLSCertAuthorityFile},
		},
		{
			Name:        "Notifications: Email TLS: Certificate File",
			Description: "Certificate file to use.",
			Flag:        "notifications-email-tls-cert-file",
			Env:         "CODER_NOTIFICATIONS_EMAIL_TLS_CERTFILE",
			Value:       &c.Notifications.SMTP.TLS.CertFile,
			Group:       &deploymentGroupNotificationsEmailTLS,
			YAML:        "certFile",
			UseInstead:  serpent.OptionSet{emailTLSCertFile},
		},
		{
			Name:        "Notifications: Email TLS: Certificate Key File",
			Description: "Certificate key file to use.",
			Flag:        "notifications-email-tls-cert-key-file",
			Env:         "CODER_NOTIFICATIONS_EMAIL_TLS_CERTKEYFILE",
			Value:       &c.Notifications.SMTP.TLS.KeyFile,
			Group:       &deploymentGroupNotificationsEmailTLS,
			YAML:        "certKeyFile",
			UseInstead:  serpent.OptionSet{emailTLSCertKeyFile},
		},
		{
			Name:        "Notifications: Webhook: Endpoint",
			Description: "The endpoint to which to send webhooks.",
			Flag:        "notifications-webhook-endpoint",
			Env:         "CODER_NOTIFICATIONS_WEBHOOK_ENDPOINT",
			Value:       &c.Notifications.Webhook.Endpoint,
			Group:       &deploymentGroupNotificationsWebhook,
			YAML:        "endpoint",
		},
		{
			Name:        "Notifications: Inbox: Enabled",
			Description: "Enable Coder Inbox.",
			Flag:        "notifications-inbox-enabled",
			Env:         "CODER_NOTIFICATIONS_INBOX_ENABLED",
			Value:       &c.Notifications.Inbox.Enabled,
			Default:     "true",
			Group:       &deploymentGroupInbox,
			YAML:        "enabled",
		},
		{
			Name:        "Notifications: Max Send Attempts",
			Description: "The upper limit of attempts to send a notification.",
			Flag:        "notifications-max-send-attempts",
			Env:         "CODER_NOTIFICATIONS_MAX_SEND_ATTEMPTS",
			Value:       &c.Notifications.MaxSendAttempts,
			Default:     "5",
			Group:       &deploymentGroupNotifications,
			YAML:        "maxSendAttempts",
		},
		{
			Name:        "Notifications: Retry Interval",
			Description: "The minimum time between retries.",
			Flag:        "notifications-retry-interval",
			Env:         "CODER_NOTIFICATIONS_RETRY_INTERVAL",
			Value:       &c.Notifications.RetryInterval,
			Default:     (time.Minute * 5).String(),
			Group:       &deploymentGroupNotifications,
			YAML:        "retryInterval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			Hidden:      true, // Hidden because most operators should not need to modify this.
		},
		{
			Name: "Notifications: Store Sync Interval",
			Description: "The notifications system buffers message updates in memory to ease pressure on the database. " +
				"This option controls how often it synchronizes its state with the database. The shorter this value the " +
				"lower the change of state inconsistency in a non-graceful shutdown - but it also increases load on the " +
				"database. It is recommended to keep this option at its default value.",
			Flag:        "notifications-store-sync-interval",
			Env:         "CODER_NOTIFICATIONS_STORE_SYNC_INTERVAL",
			Value:       &c.Notifications.StoreSyncInterval,
			Default:     (time.Second * 2).String(),
			Group:       &deploymentGroupNotifications,
			YAML:        "storeSyncInterval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			Hidden:      true, // Hidden because most operators should not need to modify this.
		},
		{
			Name: "Notifications: Store Sync Buffer Size",
			Description: "The notifications system buffers message updates in memory to ease pressure on the database. " +
				"This option controls how many updates are kept in memory. The lower this value the " +
				"lower the change of state inconsistency in a non-graceful shutdown - but it also increases load on the " +
				"database. It is recommended to keep this option at its default value.",
			Flag:    "notifications-store-sync-buffer-size",
			Env:     "CODER_NOTIFICATIONS_STORE_SYNC_BUFFER_SIZE",
			Value:   &c.Notifications.StoreSyncBufferSize,
			Default: "50",
			Group:   &deploymentGroupNotifications,
			YAML:    "storeSyncBufferSize",
			Hidden:  true, // Hidden because most operators should not need to modify this.
		},
		{
			Name: "Notifications: Lease Period",
			Description: "How long a notifier should lease a message. This is effectively how long a notification is 'owned' " +
				"by a notifier, and once this period expires it will be available for lease by another notifier. Leasing " +
				"is important in order for multiple running notifiers to not pick the same messages to deliver concurrently. " +
				"This lease period will only expire if a notifier shuts down ungracefully; a dispatch of the notification " +
				"releases the lease.",
			Flag:        "notifications-lease-period",
			Env:         "CODER_NOTIFICATIONS_LEASE_PERIOD",
			Value:       &c.Notifications.LeasePeriod,
			Default:     (time.Minute * 2).String(),
			Group:       &deploymentGroupNotifications,
			YAML:        "leasePeriod",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			Hidden:      true, // Hidden because most operators should not need to modify this.
		},
		{
			Name:        "Notifications: Lease Count",
			Description: "How many notifications a notifier should lease per fetch interval.",
			Flag:        "notifications-lease-count",
			Env:         "CODER_NOTIFICATIONS_LEASE_COUNT",
			Value:       &c.Notifications.LeaseCount,
			Default:     "20",
			Group:       &deploymentGroupNotifications,
			YAML:        "leaseCount",
			Hidden:      true, // Hidden because most operators should not need to modify this.
		},
		{
			Name:        "Notifications: Fetch Interval",
			Description: "How often to query the database for queued notifications.",
			Flag:        "notifications-fetch-interval",
			Env:         "CODER_NOTIFICATIONS_FETCH_INTERVAL",
			Value:       &c.Notifications.FetchInterval,
			Default:     (time.Second * 15).String(),
			Group:       &deploymentGroupNotifications,
			YAML:        "fetchInterval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			Hidden:      true, // Hidden because most operators should not need to modify this.
		},

		// Workspace Prebuilds Options
		{
			Name:        "Reconciliation Interval",
			Description: "How often to reconcile workspace prebuilds state.",
			Flag:        "workspace-prebuilds-reconciliation-interval",
			Env:         "CODER_WORKSPACE_PREBUILDS_RECONCILIATION_INTERVAL",
			Value:       &c.Prebuilds.ReconciliationInterval,
			Default:     time.Minute.String(),
			Group:       &deploymentGroupPrebuilds,
			YAML:        "reconciliation_interval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Reconciliation Backoff Interval",
			Description: "Interval to increase reconciliation backoff by when prebuilds fail, after which a retry attempt is made.",
			Flag:        "workspace-prebuilds-reconciliation-backoff-interval",
			Env:         "CODER_WORKSPACE_PREBUILDS_RECONCILIATION_BACKOFF_INTERVAL",
			Value:       &c.Prebuilds.ReconciliationBackoffInterval,
			Default:     time.Minute.String(),
			Group:       &deploymentGroupPrebuilds,
			YAML:        "reconciliation_backoff_interval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			Hidden:      true,
		},
		{
			Name:        "Reconciliation Backoff Lookback Period",
			Description: "Interval to look back to determine number of failed prebuilds, which influences backoff.",
			Flag:        "workspace-prebuilds-reconciliation-backoff-lookback-period",
			Env:         "CODER_WORKSPACE_PREBUILDS_RECONCILIATION_BACKOFF_LOOKBACK_PERIOD",
			Value:       &c.Prebuilds.ReconciliationBackoffLookback,
			Default:     (time.Hour).String(), // TODO: use https://pkg.go.dev/github.com/jackc/pgtype@v1.12.0#Interval
			Group:       &deploymentGroupPrebuilds,
			YAML:        "reconciliation_backoff_lookback_period",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			Hidden:      true,
		},
		{
			Name:        "Failure Hard Limit",
			Description: "Maximum number of consecutive failed prebuilds before a preset hits the hard limit; disabled when set to zero.",
			Flag:        "workspace-prebuilds-failure-hard-limit",
			Env:         "CODER_WORKSPACE_PREBUILDS_FAILURE_HARD_LIMIT",
			Value:       &c.Prebuilds.FailureHardLimit,
			Default:     "3",
			Group:       &deploymentGroupPrebuilds,
			YAML:        "failure_hard_limit",
			Hidden:      true,
		},
		// Chat Options
		{
			Name:        "Chat: Acquire Batch Size",
			Description: "How many pending chats a worker should acquire per polling cycle.",
			Flag:        "chat-acquire-batch-size",
			Env:         "CODER_CHAT_ACQUIRE_BATCH_SIZE",
			Value:       &c.AI.Chat.AcquireBatchSize,
			Default:     "10",
			Group:       &deploymentGroupChat,
			YAML:        "acquireBatchSize",
			Hidden:      true, // Hidden because most operators should not need to modify this.
		},
		{
			Name:        "Chat: Debug Logging Enabled",
			Description: "Force chat debug logging on for every chat, bypassing the runtime admin and user opt-in settings.",
			Flag:        "chat-debug-logging-enabled",
			Env:         "CODER_CHAT_DEBUG_LOGGING_ENABLED",
			Value:       &c.AI.Chat.DebugLoggingEnabled,
			Default:     "false",
			Group:       &deploymentGroupChat,
			YAML:        "debugLoggingEnabled",
		},
		{
			Name:        "Chat: Hook URL",
			Description: "HTTPS URL to receive chat agent lifecycle hook events (plain HTTP requires --chat-hook-allow-insecure). Hooks are disabled when unset. Requires the agent-lifecycle-hooks experiment.",
			Flag:        "chat-hook-url",
			Hidden:      true,
			Env:         "CODER_CHAT_HOOK_URL",
			Value:       &c.AI.Chat.HookURL,
			Default:     "",
			Group:       &deploymentGroupChat,
			YAML:        "hookURL",
		},
		{
			Name:        "Chat: Hook Secret",
			Description: "Shared secret used to sign chat agent lifecycle hook JWTs.",
			Flag:        "chat-hook-secret",
			Hidden:      true,
			Env:         "CODER_CHAT_HOOK_SECRET",
			Value:       &c.AI.Chat.HookSecret,
			Default:     "",
			Group:       &deploymentGroupChat,
			Annotations: serpent.Annotations{}.Mark(annotationSecretKey, "true"),
		},
		{
			Name:        "Chat: Hook Timeout",
			Description: "Maximum time to wait for a chat agent lifecycle hook response.",
			Flag:        "chat-hook-timeout",
			Hidden:      true,
			Env:         "CODER_CHAT_HOOK_TIMEOUT",
			Value:       &c.AI.Chat.HookTimeout,
			Default:     (1500 * time.Millisecond).String(),
			Group:       &deploymentGroupChat,
			YAML:        "hookTimeout",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Chat: Hook Enabled",
			Description: "Whether to dispatch chat agent lifecycle hooks when a hook URL is configured. Requires the agent-lifecycle-hooks experiment.",
			Flag:        "chat-hook-enabled",
			Hidden:      true,
			Env:         "CODER_CHAT_HOOK_ENABLED",
			Value:       &c.AI.Chat.HookEnabled,
			Default:     "true",
			Group:       &deploymentGroupChat,
			YAML:        "hookEnabled",
		},
		{
			Name:        "Chat: Hook Allow Insecure",
			Description: "Allow the chat hook URL to use plain HTTP for any host. Plain HTTP exposes sensitive chat data and lets an on-path attacker forge hook responses that control agent execution, so only enable this on a network you fully trust.",
			Flag:        "chat-hook-allow-insecure",
			Hidden:      true,
			Env:         "CODER_CHAT_HOOK_ALLOW_INSECURE",
			Value:       &c.AI.Chat.HookAllowInsecure,
			Default:     "false",
			Group:       &deploymentGroupChat,
			YAML:        "hookAllowInsecure",
		},
		{
			Name:        "Chat: Max Steps Per Turn",
			Description: "Maximum number of steps in a chat turn. Each model response is one step; compaction summaries, advisor calls, and retried attempts do not count. A turn that reaches the limit runs the tools from the last response, then ends without an error. Must be at least 1.",
			Flag:        "chat-max-steps-per-turn",
			Env:         "CODER_CHAT_MAX_STEPS_PER_TURN",
			Value:       &c.AI.Chat.MaxStepsPerTurn,
			Default:     strconv.Itoa(DefaultChatMaxStepsPerTurn),
			Group:       &deploymentGroupChat,
			YAML:        "maxStepsPerTurn",
		},
		{
			Name:        "Chat: Max Generation Retries",
			Description: "Maximum number of consecutive retries after a model generation fails with a transient error, such as a rate limit, an overloaded provider, or a stream that stops sending data. The count resets after each successful step. When the retries run out, the chat moves to the error state and shows the provider error. Advisor calls and the generation of chat titles, summaries, and turn status labels use the same limit. Must be at least 1.",
			Flag:        "chat-max-generation-retries",
			Env:         "CODER_CHAT_MAX_GENERATION_RETRIES",
			Value:       &c.AI.Chat.MaxGenerationRetries,
			Default:     strconv.Itoa(DefaultChatMaxGenerationRetries),
			Group:       &deploymentGroupChat,
			YAML:        "maxGenerationRetries",
		},
		{
			Name:        "Chat: Max Queued Messages Per Chat",
			Description: "Maximum number of messages that can be queued in a chat. Sending a message that would make a full queue longer fails with HTTP 429. Must be at least 1.",
			Flag:        "chat-max-queued-messages-per-chat",
			Env:         "CODER_CHAT_MAX_QUEUED_MESSAGES_PER_CHAT",
			Value:       &c.AI.Chat.MaxQueuedMessagesPerChat,
			Default:     strconv.Itoa(DefaultChatMaxQueuedMessagesPerChat),
			Group:       &deploymentGroupChat,
			YAML:        "maxQueuedMessagesPerChat",
		},
		{
			Name:        "Chat: Max Attachments Per Chat",
			Description: "Maximum number of files linked to a chat, including user uploads, files the agent attaches, and desktop recordings and their thumbnails. Linking a file beyond the limit permanently deletes the chat's earliest-uploaded files, and earlier messages show them as expired. A message that includes more files than the limit is rejected with HTTP 400. Must be at least 1.",
			Flag:        "chat-max-attachments-per-chat",
			Env:         "CODER_CHAT_MAX_ATTACHMENTS_PER_CHAT",
			Value:       &c.AI.Chat.MaxAttachmentsPerChat,
			Default:     strconv.Itoa(DefaultChatMaxAttachmentsPerChat),
			Group:       &deploymentGroupChat,
			YAML:        "maxAttachmentsPerChat",
		},
		{
			Name:        "Chat: Max Prompt Bytes",
			Description: "Maximum size in bytes of the deployment system prompt, the plan mode instructions, and each user's custom prompt. Saving a longer prompt fails with HTTP 400. Lowering the limit does not affect prompts that are already saved. Must be at least 1.",
			Flag:        "chat-max-prompt-bytes",
			Env:         "CODER_CHAT_MAX_PROMPT_BYTES",
			Value:       &c.AI.Chat.MaxPromptBytes,
			Default:     strconv.Itoa(DefaultChatMaxPromptBytes),
			Group:       &deploymentGroupChat,
			YAML:        "maxPromptBytes",
		},
		{
			Name:        "Chat: Max Concurrent Recording Uploads",
			Description: "Maximum number of virtual desktop recordings that each Coder server stores at the same time. Each upload holds the recording and its thumbnail in memory, up to 110 MB. Additional recordings wait for a free slot and are discarded if none frees up within 90 seconds. Must be at least 1.",
			Flag:        "chat-max-concurrent-recording-uploads",
			Env:         "CODER_CHAT_MAX_CONCURRENT_RECORDING_UPLOADS",
			Value:       &c.AI.Chat.MaxConcurrentRecordingUploads,
			Default:     strconv.Itoa(DefaultChatMaxConcurrentRecordingUploads),
			Group:       &deploymentGroupChat,
			YAML:        "maxConcurrentRecordingUploads",
		},
		{
			Name:        "Chat: AI Gateway Routing Enabled",
			Description: "Deprecated: AI Gateway routing is now the only routing path. Setting this value has no effect. This option will be removed in a future release.",
			Flag:        "chat-ai-gateway-routing-enabled",
			Env:         "CODER_CHAT_AI_GATEWAY_ROUTING_ENABLED",
			Value:       &c.AI.Chat.AIGatewayRoutingEnabled,
			Default:     "true",
			Group:       &deploymentGroupChat,
			YAML:        "aiGatewayRoutingEnabled",
			Hidden:      true,
		},
		{
			Name:        "Chat: Stream Silence Timeout",
			Description: "Maximum time to wait for the next streamed part from the chat model before the attempt is canceled and retried. This also bounds the time to first token. Set to 0 to disable. Must be no more than 24h.",
			Flag:        "chat-stream-silence-timeout",
			Env:         "CODER_CHAT_STREAM_SILENCE_TIMEOUT",
			Value:       &c.AI.Chat.StreamSilenceTimeout,
			Default:     (10 * time.Minute).String(),
			Group:       &deploymentGroupChat,
			YAML:        "streamSilenceTimeout",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		// AI Bridge Options (deprecated in favor of AI Gateway options)
		{
			Name:        "AI Bridge Enabled",
			Description: "Deprecated: use --ai-gateway-enabled or CODER_AI_GATEWAY_ENABLED instead. Whether to start an in-memory aibridged instance.",
			Flag:        "aibridge-enabled",
			Env:         "CODER_AIBRIDGE_ENABLED",
			Value:       &c.AI.BridgeConfig.Enabled,
			Default:     "true",
			Group:       &deploymentGroupAIBridge,
			YAML:        "enabled",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayEnabled},
		},
		aiGatewayEnabled,
		aiGatewayEmbeddedEnabled,
		{
			Name:        "AI Bridge Inject Coder MCP tools",
			Description: "Deprecated: Injected MCP in AI Gateway is deprecated and will be removed in a future release. This option is an alias for --ai-gateway-inject-coder-mcp-tools.",
			Flag:        "aibridge-inject-coder-mcp-tools",
			Env:         "CODER_AIBRIDGE_INJECT_CODER_MCP_TOOLS",
			Value:       &c.AI.BridgeConfig.InjectCoderMCPTools,
			Default:     "false",
			Group:       &deploymentGroupAIBridge,
			YAML:        "inject_coder_mcp_tools",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayInjectCoderMCPTools},
		},
		aiGatewayInjectCoderMCPTools,
		{
			Name:        "AI Bridge Data Retention Duration",
			Description: "Deprecated: use --ai-gateway-retention or CODER_AI_GATEWAY_RETENTION instead. Length of time to retain data such as interceptions and all related records (token, prompt, tool use).",
			Flag:        "aibridge-retention",
			Env:         "CODER_AIBRIDGE_RETENTION",
			Value:       &c.AI.BridgeConfig.Retention,
			Default:     "60d",
			Group:       &deploymentGroupAIBridge,
			YAML:        "retention",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayRetention},
		},
		aiGatewayRetention,
		{
			Name:        "AI Bridge Max Concurrency",
			Description: "Deprecated: use --ai-gateway-max-concurrency or CODER_AI_GATEWAY_MAX_CONCURRENCY instead. Maximum number of concurrent AI Bridge requests per replica. Set to 0 to disable (unlimited).",
			Flag:        "aibridge-max-concurrency",
			Env:         "CODER_AIBRIDGE_MAX_CONCURRENCY",
			Value:       &c.AI.BridgeConfig.MaxConcurrency,
			Default:     "0",
			Group:       &deploymentGroupAIBridge,
			YAML:        "max_concurrency",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayMaxConcurrency},
		},
		aiGatewayMaxConcurrency,
		{
			Name:        "AI Bridge Rate Limit",
			Description: "Deprecated: use --ai-gateway-rate-limit or CODER_AI_GATEWAY_RATE_LIMIT instead. Maximum number of AI Bridge requests per second per replica. Set to 0 to disable (unlimited).",
			Flag:        "aibridge-rate-limit",
			Env:         "CODER_AIBRIDGE_RATE_LIMIT",
			Value:       &c.AI.BridgeConfig.RateLimit,
			Default:     "0",
			Group:       &deploymentGroupAIBridge,
			YAML:        "rate_limit",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayRateLimit},
		},
		aiGatewayRateLimit,
		{
			Name:        "AI Bridge Structured Logging",
			Description: "Deprecated: use --ai-gateway-structured-logging or CODER_AI_GATEWAY_STRUCTURED_LOGGING instead. Emit structured logs for AI Bridge interception records. Use this for exporting these records to external SIEM or observability systems.",
			Flag:        "aibridge-structured-logging",
			Env:         "CODER_AIBRIDGE_STRUCTURED_LOGGING",
			Value:       &c.AI.BridgeConfig.StructuredLogging,
			Default:     "false",
			Group:       &deploymentGroupAIBridge,
			YAML:        "structured_logging",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayStructuredLogging},
		},
		aiGatewayStructuredLogging,
		aiGatewayStructuredLoggingSource,
		aiGatewayDisableContentRecording,
		aiGatewayAllowAnyScope,
		aiGatewayAllowAnyOAuth2Audience,
		{
			Name: "AI Bridge Send Actor Headers",
			Description: "Deprecated: use --ai-gateway-send-actor-headers or CODER_AI_GATEWAY_SEND_ACTOR_HEADERS instead. Once enabled, extra headers will be added to upstream requests to identify the user (actor) making requests to AI Bridge. " +
				"This is only needed if you are using a proxy between AI Bridge and an upstream AI provider. " +
				"This will send X-Ai-Bridge-Actor-Id (the ID of the user making the request) and X-Ai-Bridge-Actor-Metadata-Username (their username).",
			Flag:       "aibridge-send-actor-headers",
			Env:        "CODER_AIBRIDGE_SEND_ACTOR_HEADERS",
			Value:      &c.AI.BridgeConfig.SendActorHeaders,
			Default:    "false",
			Group:      &deploymentGroupAIBridge,
			YAML:       "send_actor_headers",
			Hidden:     true,
			UseInstead: serpent.OptionSet{aiGatewaySendActorHeaders},
		},
		aiGatewaySendActorHeaders,
		aiGatewayActorHeaderID,
		aiGatewayActorHeaderUsername,
		aiGatewayActorHeaderEmail,
		aiGatewayAPIDumpDir,
		{
			Name:        "AI Bridge Allow BYOK",
			Description: "Deprecated: use --ai-gateway-allow-byok or CODER_AI_GATEWAY_ALLOW_BYOK instead. Allow users to provide their own LLM API keys or subscriptions. When disabled, only centralized key authentication is permitted.",
			Flag:        "aibridge-allow-byok",
			Env:         "CODER_AIBRIDGE_ALLOW_BYOK",
			Value:       &c.AI.BridgeConfig.AllowBYOK,
			Default:     "true",
			Group:       &deploymentGroupAIBridge,
			YAML:        "allow_byok",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayAllowBYOK},
		},
		aiGatewayAllowBYOK,
		{
			Name:        "AI Bridge Circuit Breaker Enabled",
			Description: "Deprecated: use --ai-gateway-circuit-breaker-enabled or CODER_AI_GATEWAY_CIRCUIT_BREAKER_ENABLED instead. Enable the circuit breaker to protect against cascading failures from upstream AI provider overload (503, 529).",
			Flag:        "aibridge-circuit-breaker-enabled",
			Env:         "CODER_AIBRIDGE_CIRCUIT_BREAKER_ENABLED",
			Value:       &c.AI.BridgeConfig.CircuitBreakerEnabled,
			Default:     "false",
			Group:       &deploymentGroupAIBridge,
			YAML:        "circuit_breaker_enabled",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayCircuitBreakerEnabled},
		},
		aiGatewayCircuitBreakerEnabled,
		{
			Name:        "AI Bridge Circuit Breaker Failure Threshold",
			Description: "Deprecated: use --ai-gateway-circuit-breaker-failure-threshold or CODER_AI_GATEWAY_CIRCUIT_BREAKER_FAILURE_THRESHOLD instead. Number of consecutive failures that triggers the circuit breaker to open.",
			Flag:        "aibridge-circuit-breaker-failure-threshold",
			Env:         "CODER_AIBRIDGE_CIRCUIT_BREAKER_FAILURE_THRESHOLD",
			Value:       serpent.Validate(&c.AI.BridgeConfig.CircuitBreakerFailureThreshold, validateCircuitBreakerPercent),
			Default:     "5",
			Hidden:      true,
			Group:       &deploymentGroupAIBridge,
			YAML:        "circuit_breaker_failure_threshold",
			UseInstead:  serpent.OptionSet{aiGatewayCircuitBreakerFailureThreshold},
		},
		aiGatewayCircuitBreakerFailureThreshold,
		{
			Name:        "AI Bridge Circuit Breaker Interval",
			Description: "Deprecated: use --ai-gateway-circuit-breaker-interval or CODER_AI_GATEWAY_CIRCUIT_BREAKER_INTERVAL instead. Cyclic period of the closed state for clearing internal failure counts.",
			Flag:        "aibridge-circuit-breaker-interval",
			Env:         "CODER_AIBRIDGE_CIRCUIT_BREAKER_INTERVAL",
			Value:       &c.AI.BridgeConfig.CircuitBreakerInterval,
			Default:     "10s",
			Hidden:      true,
			Group:       &deploymentGroupAIBridge,
			YAML:        "circuit_breaker_interval",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			UseInstead:  serpent.OptionSet{aiGatewayCircuitBreakerInterval},
		},
		aiGatewayCircuitBreakerInterval,
		{
			Name:        "AI Bridge Circuit Breaker Timeout",
			Description: "Deprecated: use --ai-gateway-circuit-breaker-timeout or CODER_AI_GATEWAY_CIRCUIT_BREAKER_TIMEOUT instead. How long the circuit breaker stays open before transitioning to half-open state.",
			Flag:        "aibridge-circuit-breaker-timeout",
			Env:         "CODER_AIBRIDGE_CIRCUIT_BREAKER_TIMEOUT",
			Value:       &c.AI.BridgeConfig.CircuitBreakerTimeout,
			Default:     "30s",
			Hidden:      true,
			Group:       &deploymentGroupAIBridge,
			YAML:        "circuit_breaker_timeout",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
			UseInstead:  serpent.OptionSet{aiGatewayCircuitBreakerTimeout},
		},
		aiGatewayCircuitBreakerTimeout,
		{
			Name:        "AI Bridge Circuit Breaker Max Requests",
			Description: "Deprecated: use --ai-gateway-circuit-breaker-max-requests or CODER_AI_GATEWAY_CIRCUIT_BREAKER_MAX_REQUESTS instead. Maximum number of requests allowed in half-open state before deciding to close or re-open the circuit.",
			Flag:        "aibridge-circuit-breaker-max-requests",
			Env:         "CODER_AIBRIDGE_CIRCUIT_BREAKER_MAX_REQUESTS",
			Value:       serpent.Validate(&c.AI.BridgeConfig.CircuitBreakerMaxRequests, validateCircuitBreakerPercent),
			Default:     "3",
			Hidden:      true,
			Group:       &deploymentGroupAIBridge,
			YAML:        "circuit_breaker_max_requests",
			UseInstead:  serpent.OptionSet{aiGatewayCircuitBreakerMaxRequests},
		},
		aiGatewayCircuitBreakerMaxRequests,
		{
			Name:        "AI Budget Policy",
			Description: "Determines the effective group when a user belongs to multiple groups with AI budgets. \"highest\" selects the group with the largest spend limit, and is currently the only supported value.",
			Flag:        "ai-budget-policy",
			Env:         "CODER_AI_BUDGET_POLICY",
			Value:       serpent.EnumOf(&c.AI.BridgeConfig.BudgetPolicy, AIBudgetPolicies...),
			Default:     string(AIBudgetPolicyHighest),
			Group:       &deploymentGroupAIGateway,
			YAML:        "budget_policy",
		},
		{
			Name:        "AI Budget Period",
			Description: "Determines when accumulated AI spend resets to zero, aligned to UTC calendar boundaries. Only \"month\" is currently supported.",
			Flag:        "ai-budget-period",
			Env:         "CODER_AI_BUDGET_PERIOD",
			Value:       serpent.EnumOf(&c.AI.BridgeConfig.BudgetPeriod, AIBudgetPeriods...),
			Default:     string(AIBudgetPeriodMonth),
			Group:       &deploymentGroupAIGateway,
			YAML:        "budget_period",
		},

		// AI Gateway Proxy Options
		{
			Name:        "AI Bridge Proxy Enabled",
			Description: "Deprecated: use --ai-gateway-proxy-enabled or CODER_AI_GATEWAY_PROXY_ENABLED instead. Enable the AI Bridge MITM Proxy for intercepting and decrypting AI provider requests.",
			Flag:        "aibridge-proxy-enabled",
			Env:         "CODER_AIBRIDGE_PROXY_ENABLED",
			Value:       &c.AI.BridgeProxyConfig.Enabled,
			Default:     "false",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "enabled",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyEnabled},
		},
		aiGatewayProxyEnabled,
		{
			Name:        "AI Bridge Proxy Listen Address",
			Description: "Deprecated: use --ai-gateway-proxy-listen-addr or CODER_AI_GATEWAY_PROXY_LISTEN_ADDR instead. The address the AI Bridge Proxy will listen on.",
			Flag:        "aibridge-proxy-listen-addr",
			Env:         "CODER_AIBRIDGE_PROXY_LISTEN_ADDR",
			Value:       &c.AI.BridgeProxyConfig.ListenAddr,
			Default:     ":8888",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "listen_addr",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyListenAddr},
		},
		aiGatewayProxyListenAddr,
		aiGatewayProxyTarget,
		{
			Name:        "AI Bridge Proxy TLS Certificate File",
			Description: "Deprecated: use --ai-gateway-proxy-tls-cert-file or CODER_AI_GATEWAY_PROXY_TLS_CERT_FILE instead. Path to the TLS certificate file for the AI Bridge Proxy listener. Must be set together with AI Bridge Proxy TLS Key File.",
			Flag:        "aibridge-proxy-tls-cert-file",
			Env:         "CODER_AIBRIDGE_PROXY_TLS_CERT_FILE",
			Value:       &c.AI.BridgeProxyConfig.TLSCertFile,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "tls_cert_file",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyTLSCertFile},
		},
		aiGatewayProxyTLSCertFile,
		{
			Name:        "AI Bridge Proxy TLS Key File",
			Description: "Deprecated: use --ai-gateway-proxy-tls-key-file or CODER_AI_GATEWAY_PROXY_TLS_KEY_FILE instead. Path to the TLS private key file for the AI Bridge Proxy listener. Must be set together with AI Bridge Proxy TLS Certificate File.",
			Flag:        "aibridge-proxy-tls-key-file",
			Env:         "CODER_AIBRIDGE_PROXY_TLS_KEY_FILE",
			Value:       &c.AI.BridgeProxyConfig.TLSKeyFile,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "tls_key_file",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyTLSKeyFile},
		},
		aiGatewayProxyTLSKeyFile,
		{
			Name:        "AI Bridge Proxy MITM CA Certificate File",
			Description: "Deprecated: use --ai-gateway-proxy-cert-file or CODER_AI_GATEWAY_PROXY_CERT_FILE instead. Path to the CA certificate file used to intercept (MITM) HTTPS traffic from AI clients. This CA must be trusted by AI clients for the proxy to decrypt their requests.",
			Flag:        "aibridge-proxy-cert-file",
			Env:         "CODER_AIBRIDGE_PROXY_CERT_FILE",
			Value:       &c.AI.BridgeProxyConfig.MITMCertFile,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "cert_file",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyMITMCertFile},
		},
		aiGatewayProxyMITMCertFile,
		{
			Name:        "AI Bridge Proxy MITM CA Key File",
			Description: "Deprecated: use --ai-gateway-proxy-key-file or CODER_AI_GATEWAY_PROXY_KEY_FILE instead. Path to the CA private key file used to intercept (MITM) HTTPS traffic from AI clients.",
			Flag:        "aibridge-proxy-key-file",
			Env:         "CODER_AIBRIDGE_PROXY_KEY_FILE",
			Value:       &c.AI.BridgeProxyConfig.MITMKeyFile,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "key_file",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyMITMKeyFile},
		},
		aiGatewayProxyMITMKeyFile,
		{
			Name:        "AI Bridge Proxy Domain Allowlist",
			Description: "Deprecated: This value is now derived automatically from the configured AI providers' base URLs. Setting this value has no effect. This option will be removed in a future release.",
			Flag:        "aibridge-proxy-domain-allowlist",
			Env:         "CODER_AIBRIDGE_PROXY_DOMAIN_ALLOWLIST",
			Value:       &c.AI.BridgeProxyConfig.DomainAllowlist,
			Default:     "",
			Hidden:      true,
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "domain_allowlist",
			UseInstead:  serpent.OptionSet{aiGatewayProxyDomainAllowlist},
		},
		aiGatewayProxyDomainAllowlist,
		{
			Name:        "AI Bridge Proxy Upstream Proxy",
			Description: "Deprecated: use --ai-gateway-proxy-upstream or CODER_AI_GATEWAY_PROXY_UPSTREAM instead. URL of an upstream HTTP proxy to chain tunneled (non-allowlisted) requests through. Format: http://[user:pass@]host:port or https://[user:pass@]host:port.",
			Flag:        "aibridge-proxy-upstream",
			Env:         "CODER_AIBRIDGE_PROXY_UPSTREAM",
			Value:       &c.AI.BridgeProxyConfig.UpstreamProxy,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "upstream_proxy",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyUpstreamProxy},
		},
		aiGatewayProxyUpstreamProxy,
		{
			Name:        "AI Bridge Proxy Upstream Proxy CA",
			Description: "Deprecated: use --ai-gateway-proxy-upstream-ca or CODER_AI_GATEWAY_PROXY_UPSTREAM_CA instead. Path to a PEM-encoded CA certificate to trust for the upstream proxy's TLS connection. Only needed for HTTPS upstream proxies with certificates not trusted by the system. If not provided, the system certificate pool is used.",
			Flag:        "aibridge-proxy-upstream-ca",
			Env:         "CODER_AIBRIDGE_PROXY_UPSTREAM_CA",
			Value:       &c.AI.BridgeProxyConfig.UpstreamProxyCA,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "upstream_proxy_ca",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyUpstreamProxyCA},
		},
		aiGatewayProxyUpstreamProxyCA,
		{
			Name:        "AI Bridge Proxy Allowed Private CIDRs",
			Description: "Deprecated: use --ai-gateway-proxy-allowed-private-cidrs or CODER_AI_GATEWAY_PROXY_ALLOWED_PRIVATE_CIDRS instead. Comma-separated list of CIDR ranges that are permitted even though they fall within blocked private/reserved IP ranges. By default all private ranges are blocked to prevent SSRF attacks. Use this to allow access to specific internal networks.",
			Flag:        "aibridge-proxy-allowed-private-cidrs",
			Env:         "CODER_AIBRIDGE_PROXY_ALLOWED_PRIVATE_CIDRS",
			Value:       &c.AI.BridgeProxyConfig.AllowedPrivateCIDRs,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "allowed_private_cidrs",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyAllowedPrivateCIDRs},
		},
		aiGatewayProxyAllowedPrivateCIDRs,
		{
			Name:        "AI Bridge Proxy API Dump Directory",
			Description: "Deprecated: use --ai-gateway-proxy-dump-dir or CODER_AI_GATEWAY_PROXY_DUMP_DIR instead. Directory for dumping MITM request/response pairs to disk for debugging. When set, each proxied request produces .req.txt and .resp.txt files organized by provider. Sensitive headers are redacted. Leave empty to disable.",
			Flag:        "aibridge-proxy-dump-dir",
			Env:         "CODER_AIBRIDGE_PROXY_DUMP_DIR",
			Value:       &c.AI.BridgeProxyConfig.APIDumpDir,
			Default:     "",
			Group:       &deploymentGroupAIBridgeProxy,
			YAML:        "api_dump_dir",
			Hidden:      true,
			UseInstead:  serpent.OptionSet{aiGatewayProxyAPIDumpDir},
		},
		aiGatewayProxyAPIDumpDir,

		// Retention settings
		{
			Name:        "Audit Logs Retention",
			Description: "How long audit log entries are retained. Set to 0 to disable (keep indefinitely). We advise keeping audit logs for at least a year, and in accordance with your compliance requirements.",
			Flag:        "audit-logs-retention",
			Env:         "CODER_AUDIT_LOGS_RETENTION",
			Value:       &c.Retention.AuditLogs,
			Default:     "0",
			Group:       &deploymentGroupRetention,
			YAML:        "audit_logs",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Connection Logs Retention",
			Description: "How long connection log entries are retained. Set to 0 to disable (keep indefinitely).",
			Flag:        "connection-logs-retention",
			Env:         "CODER_CONNECTION_LOGS_RETENTION",
			Value:       &c.Retention.ConnectionLogs,
			Default:     "0",
			Group:       &deploymentGroupRetention,
			YAML:        "connection_logs",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "API Keys Retention",
			Description: "How long expired API keys are retained before being deleted. Keeping expired keys allows the backend to return a more helpful error when a user tries to use an expired key. Set to 0 to disable automatic deletion of expired keys.",
			Flag:        "api-keys-retention",
			Env:         "CODER_API_KEYS_RETENTION",
			Value:       &c.Retention.APIKeys,
			Default:     "7d",
			Group:       &deploymentGroupRetention,
			YAML:        "api_keys",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Workspace Agent Logs Retention",
			Description: "How long workspace agent logs are retained. Logs from non-latest builds are deleted if the agent hasn't connected within this period. Logs from the latest build are always retained. Set to 0 to disable automatic deletion.",
			Flag:        "workspace-agent-logs-retention",
			Env:         "CODER_WORKSPACE_AGENT_LOGS_RETENTION",
			Value:       &c.Retention.WorkspaceAgentLogs,
			Default:     "7d",
			Group:       &deploymentGroupRetention,
			YAML:        "workspace_agent_logs",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name:        "Boundary Log Retention",
			Description: "How long boundary audit log entries are retained. Boundary logs record HTTP requests processed by a Boundary confinement proxy. Set to 0 to disable automatic deletion (keep indefinitely). Adjust to match your organization's regulatory requirements.",
			Flag:        "boundary-log-retention",
			Env:         "CODER_BOUNDARY_LOG_RETENTION",
			Value:       &c.Retention.BoundaryLogs,
			Default:     "0",
			Group:       &deploymentGroupRetention,
			YAML:        "boundary_logs",
			Annotations: serpent.Annotations{}.Mark(annotationFormatDuration, "true"),
		},
		{
			Name: "Enable Authorization Recordings",
			Description: "All api requests will have a header including all authorization calls made during the request. " +
				"This is used for debugging purposes and only available for dev builds.",
			Required: false,
			Flag:     "enable-authz-recordings",
			Env:      "CODER_ENABLE_AUTHZ_RECORDINGS",
			Default:  "false",
			Value:    &c.EnableAuthzRecording,
			// Do not show this option ever. It is a developer tool only, and not to be
			// used externally.
			Hidden: true,
		},
		{
			Name:        "Disable Template Builder",
			Description: "Disable the template builder feature for guided template creation. When disabled, all /api/v2/templatebuilder/* endpoints return 404.",
			Flag:        "disable-template-builder",
			Env:         "CODER_DISABLE_TEMPLATE_BUILDER",
			Value:       &c.TemplateBuilder.Disabled,
			Group:       &deploymentGroupTemplateBuilder,
			YAML:        "disabled",
		},
		{
			Name:        "Template Builder Registry URL",
			Description: "The module registry host the template builder uses for module source paths (for example, \"registry.coder.com\" or \"mirror.internal:8443\"). An http(s):// scheme and trailing slash are stripped; a path, query, fragment, or credentials is rejected.",
			Flag:        "template-builder-registry-url",
			Env:         "CODER_TEMPLATE_BUILDER_REGISTRY_URL",
			Value:       &c.TemplateBuilder.RegistryURL,
			Default:     "registry.coder.com",
			Group:       &deploymentGroupTemplateBuilder,
			YAML:        "registryURL",
		},
	}

	return opts
}

type AIBridgeConfig struct {
	Enabled serpent.Bool `json:"enabled" typescript:",notnull"`
	// EmbeddedEnabled controls whether coderd starts the in-memory AI
	// Gateway. It only takes effect when Enabled is true.
	EmbeddedEnabled serpent.Bool `json:"embedded_enabled" typescript:",notnull"`
	// Deprecated: Injected MCP in AI Bridge is deprecated and will be removed in a future release.
	InjectCoderMCPTools serpent.Bool     `json:"inject_coder_mcp_tools" typescript:",notnull"`
	Retention           serpent.Duration `json:"retention" typescript:",notnull"`
	MaxConcurrency      serpent.Int64    `json:"max_concurrency" typescript:",notnull"`
	RateLimit           serpent.Int64    `json:"rate_limit" typescript:",notnull"`
	StructuredLogging   serpent.Bool     `json:"structured_logging" typescript:",notnull"`
	// Selects which process emits the records that `structured_logging` enables.
	// See AIStructuredLoggingSource.
	StructuredLoggingSource string         `json:"structured_logging_source,omitempty" typescript:",notnull"`
	SendActorHeaders        serpent.Bool   `json:"send_actor_headers" typescript:",notnull"`
	ActorHeaderID           serpent.String `json:"actor_header_id" typescript:",notnull"`
	ActorHeaderUsername     serpent.String `json:"actor_header_username" typescript:",notnull"`
	ActorHeaderEmail        serpent.String `json:"actor_header_email" typescript:",notnull"`
	AllowBYOK               serpent.Bool   `json:"allow_byok" typescript:",notnull"`
	// Budget settings for AI Governance cost controls.
	BudgetPolicy string `json:"budget_policy,omitempty" typescript:",notnull"`
	BudgetPeriod string `json:"budget_period,omitempty" typescript:",notnull"`
	// Circuit breaker protects against cascading failures from upstream AI
	// provider overload (503, 529).
	CircuitBreakerEnabled          serpent.Bool     `json:"circuit_breaker_enabled" typescript:",notnull"`
	CircuitBreakerFailureThreshold serpent.Int64    `json:"circuit_breaker_failure_threshold" typescript:",notnull"`
	CircuitBreakerInterval         serpent.Duration `json:"circuit_breaker_interval" typescript:",notnull"`
	CircuitBreakerTimeout          serpent.Duration `json:"circuit_breaker_timeout" typescript:",notnull"`
	CircuitBreakerMaxRequests      serpent.Int64    `json:"circuit_breaker_max_requests" typescript:",notnull"`
	// The base directory under which each provider's request/response dumps are
	// written, in a subdirectory named after the provider. Empty disables dumping.
	APIDumpDir serpent.String `json:"api_dump_dir" typescript:",notnull"`
	// Stops user prompts, tool calls and model reasoning from being recorded,
	// including tool names and their arguments. Interceptions and token usage are
	// still recorded, so cost controls, budget enforcement and spend reporting are
	// unaffected.
	DisableContentRecording serpent.Bool `json:"disable_content_recording" typescript:",notnull"`
	// Lets API keys without the coder:all, user:* or user:read_personal scope
	// use AI Gateway, including keys with the coder:application_connect scope.
	AllowAnyScope serpent.Bool `json:"allow_any_scope" typescript:",notnull"`
	// Lets OAuth2 provider app tokens whose audience is not the deployment's
	// access URL use AI Gateway.
	AllowAnyOAuth2Audience serpent.Bool `json:"allow_any_oauth2_audience" typescript:",notnull"`
}

// EmitsStructuredLogs reports whether source should emit AI Gateway
// interception records. Both processes consult this, so that exactly the
// configured one emits and a record is not reported twice by accident.
func (c AIBridgeConfig) EmitsStructuredLogs(source AIStructuredLoggingSource) bool {
	if !c.StructuredLogging.Value() {
		return false
	}
	configured := NewAIStructuredLoggingSourceFromString(c.StructuredLoggingSource)
	return configured == source || configured == AIStructuredLoggingSourceBoth
}

type AIBridgeProxyConfig struct {
	Enabled             serpent.Bool        `json:"enabled" typescript:",notnull"`
	ListenAddr          serpent.String      `json:"listen_addr" typescript:",notnull"`
	Target              serpent.String      `json:"target" typescript:",notnull"`
	TLSCertFile         serpent.String      `json:"tls_cert_file" typescript:",notnull"`
	TLSKeyFile          serpent.String      `json:"tls_key_file" typescript:",notnull"`
	MITMCertFile        serpent.String      `json:"cert_file" typescript:",notnull"`
	MITMKeyFile         serpent.String      `json:"key_file" typescript:",notnull"`
	DomainAllowlist     serpent.StringArray `json:"domain_allowlist" typescript:",notnull"`
	UpstreamProxy       serpent.String      `json:"upstream_proxy" typescript:",notnull"`
	UpstreamProxyCA     serpent.String      `json:"upstream_proxy_ca" typescript:",notnull"`
	AllowedPrivateCIDRs serpent.StringArray `json:"allowed_private_cidrs" typescript:",notnull"`
	APIDumpDir          serpent.String      `json:"api_dump_dir" typescript:",notnull"`
}

// ChatConfig configures Coder Agents chats.
type ChatConfig struct {
	AcquireBatchSize     serpent.Int64    `json:"acquire_batch_size" typescript:",notnull"`
	DebugLoggingEnabled  serpent.Bool     `json:"debug_logging_enabled" typescript:",notnull"`
	HookURL              serpent.URL      `json:"hook_url" typescript:",notnull"`
	HookSecret           serpent.String   `json:"hook_secret" typescript:",notnull"`
	HookTimeout          serpent.Duration `json:"hook_timeout" typescript:",notnull"`
	HookEnabled          serpent.Bool     `json:"hook_enabled" typescript:",notnull"`
	HookAllowInsecure    serpent.Bool     `json:"hook_allow_insecure" typescript:",notnull"`
	StreamSilenceTimeout serpent.Duration `json:"stream_silence_timeout" typescript:",notnull"`
	// The maximum number of steps in a chat turn.
	MaxStepsPerTurn serpent.Int64 `json:"max_steps_per_turn" typescript:",notnull"`
	// The maximum number of consecutive retries after a model generation fails
	// with a transient error.
	MaxGenerationRetries serpent.Int64 `json:"max_generation_retries" typescript:",notnull"`
	// The maximum number of messages that can be queued in a chat.
	MaxQueuedMessagesPerChat serpent.Int64 `json:"max_queued_messages_per_chat" typescript:",notnull"`
	// The maximum number of files linked to a chat.
	MaxAttachmentsPerChat serpent.Int64 `json:"max_attachments_per_chat" typescript:",notnull"`
	// The maximum size in bytes of the deployment system prompt, the plan mode
	// instructions, and each user's custom prompt.
	MaxPromptBytes serpent.Int64 `json:"max_prompt_bytes" typescript:",notnull"`
	// The maximum number of virtual desktop recordings that each Coder server
	// stores at the same time.
	MaxConcurrentRecordingUploads serpent.Int64 `json:"max_concurrent_recording_uploads" typescript:",notnull"`
	// Deprecated: AI Gateway routing is now the only routing path. Setting this
	// value has no effect. This option will be removed in a future release.
	AIGatewayRoutingEnabled serpent.Bool `json:"ai_gateway_routing_enabled" typescript:",notnull" swaggerignore:"true"`
}

type AIConfig struct {
	BridgeConfig      AIBridgeConfig      `json:"bridge,omitempty"`
	BridgeProxyConfig AIBridgeProxyConfig `json:"aibridge_proxy,omitempty"`
	Chat              ChatConfig          `json:"chat,omitempty" typescript:",notnull"`
}

type TemplateBuilderConfig struct {
	Disabled    serpent.Bool   `json:"disabled,omitempty"`
	RegistryURL serpent.String `json:"registry_url,omitempty"`
}

// NormalizeTemplateBuilderRegistryURL canonicalizes a configured template
// builder registry value into the bare host used verbatim in a Terraform module
// source. An empty value returns empty (the caller defaults it). An accidental
// http(s):// scheme and trailing slashes are stripped so a value pasted as a URL
// still resolves to a host; any other scheme, a path, query, fragment, or
// embedded credentials is rejected so a misconfiguration fails at server start
// rather than rendering broken or unsafe module sources. It does not otherwise
// canonicalize the host.
func NormalizeTemplateBuilderRegistryURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	v = strings.TrimPrefix(v, "https://")
	v = strings.TrimPrefix(v, "http://")
	v = strings.TrimRight(v, "/")
	// net/url isolates a bare host:port only in authority form. Requiring the
	// parsed host to equal the whole remainder rejects a leftover path, query,
	// fragment, non-http scheme, or embedded credentials, and never echoes the
	// input.
	u, err := url.Parse("//" + v)
	if err != nil || u.Host != v || u.Hostname() == "" || u.User != nil {
		return "", xerrors.New(`template builder registry URL must be a bare host such as "registry.coder.com", optionally with a port`)
	}
	return v, nil
}

type SupportConfig struct {
	Links serpent.Struct[[]LinkConfig] `json:"links" typescript:",notnull"`
}

type LinkConfig struct {
	Name   string `json:"name" yaml:"name"`
	Target string `json:"target" yaml:"target"`
	Icon   string `json:"icon" yaml:"icon" enums:"bug,chat,docs,star"`

	Location string `json:"location,omitempty" yaml:"location,omitempty" enums:"navbar,dropdown"`
}

// ValidateActorHeaderNames checks the configurable destinations for trusted
// actor identity before any upstream requests can be sent.
func (c AIBridgeConfig) ValidateActorHeaderNames() error {
	headers := []struct {
		env      string
		name     string
		standard string
	}{
		{"CODER_AI_GATEWAY_ACTOR_HEADER_ID", c.ActorHeaderID.Value(), "X-AI-Bridge-Actor-ID"},
		{"CODER_AI_GATEWAY_ACTOR_HEADER_USERNAME", c.ActorHeaderUsername.Value(), "X-AI-Bridge-Actor-Metadata-Username"},
		{"CODER_AI_GATEWAY_ACTOR_HEADER_EMAIL", c.ActorHeaderEmail.Value(), "X-AI-Bridge-Actor-Metadata-Email"},
	}
	seen := make(map[string]string, len(headers))
	for _, header := range headers {
		if header.name == "" {
			continue
		}
		if !httpguts.ValidHeaderFieldName(header.name) {
			return xerrors.Errorf("invalid AI Gateway actor header name %q for %s", header.name, header.env)
		}
		canonical := http.CanonicalHeaderKey(header.name)
		if prior, ok := seen[canonical]; ok {
			return xerrors.Errorf("duplicate AI Gateway actor header name %q for %s and %s", header.name, prior, header.env)
		}
		seen[canonical] = header.env
		if strings.EqualFold(header.name, header.standard) {
			continue
		}
		switch canonical {
		case "Authorization", "X-Api-Key", "Proxy-Authorization", "Proxy-Authenticate",
			"Cookie", "Set-Cookie", "Host", "User-Agent", "Content-Length", "Content-Type", "Content-Encoding", "Accept-Encoding",
			"Connection", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
			"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port",
			"Coder-Session-Token", "X-Coder-Ai-Governance-Token", "X-Coder-Ai-Governance-Request-Id",
			"X-Coder-Agent-Firewall-Session-Id", "X-Coder-Agent-Firewall-Sequence-Number":
			return xerrors.Errorf("reserved AI Gateway actor header name %q", header.name)
		}
		if strings.HasPrefix(canonical, "X-Ai-Bridge-Actor") {
			return xerrors.Errorf("reserved AI Gateway actor header name %q", header.name)
		}
	}
	return nil
}

// Validate checks cross-field constraints for deployment values.
// It must be called after all values are loaded from flags/env/YAML.
func (c *DeploymentValues) Validate() error {
	if err := c.AI.BridgeConfig.ValidateActorHeaderNames(); err != nil {
		return err
	}
	// For OAuth2, access tokens (API keys) issued via the authorization code/refresh flows
	// use Sessions.DefaultDuration as their lifetime, while refresh tokens use
	// Sessions.RefreshDefaultDuration (falling back to DefaultDuration when set to 0).
	// Enforce that refresh token lifetime is strictly greater than the access token lifetime.
	access := c.Sessions.DefaultDuration.Value()
	refresh := c.Sessions.RefreshDefaultDuration.Value()

	// Check if values appear uninitialized
	if access == 0 {
		return xerrors.New("developer error: sessions configuration appears uninitialized - ensure all values are loaded before validation")
	}

	if refresh <= access {
		return xerrors.Errorf(
			"default OAuth refresh lifetime (%s) must be strictly greater than session duration (%s); set --default-oauth-refresh-lifetime to a value greater than --session-duration",
			refresh, access,
		)
	}

	// Disabled hooks must not validate inert settings.
	if c.AI.Chat.HookEnabled.Value() {
		if c.AI.Chat.HookURL.String() != "" {
			hookURL := c.AI.Chat.HookURL.Value()
			allowInsecure := c.AI.Chat.HookAllowInsecure.Value()
			switch {
			case hookURL.Scheme == "https":
			case hookURL.Scheme == "http" && allowInsecure:
			default:
				return xerrors.New("chat hook URL must use HTTPS; set --chat-hook-url to an HTTPS URL, or set --chat-hook-allow-insecure to allow plain HTTP")
			}
			// Hostname() instead of Host: a URL like http://:8080/hooks has a
			// non-empty Host (":8080") but no hostname, and the dispatcher
			// rejects it on every dispatch.
			if hookURL.Hostname() == "" {
				return xerrors.New("chat hook URL must include a host; set --chat-hook-url to a complete URL")
			}
			// The configured string is signed verbatim as the JWT audience,
			// and neither component is ever transmitted, so a consumer
			// configured with the URL it actually serves would never match.
			if hookURL.Fragment != "" || hookURL.RawFragment != "" || hookURL.User != nil {
				return xerrors.New("chat hook URL must not contain a fragment or userinfo; set --chat-hook-url to a URL without a fragment or userinfo")
			}
			if c.AI.Chat.HookSecret.Value() == "" {
				return xerrors.New("chat hook secret is required when chat hook URL is set; set --chat-hook-secret")
			}
			// The hook SDK rejects HS256 secrets shorter than 32 bytes.
			if len(c.AI.Chat.HookSecret.Value()) < 32 {
				return xerrors.New("chat hook secret must be at least 32 bytes of cryptographically random data; set --chat-hook-secret to a longer value")
			}

			hookTimeout := c.AI.Chat.HookTimeout.Value()
			if hookTimeout <= 0 || hookTimeout > 5*time.Second {
				return xerrors.Errorf("chat hook timeout (%s) must be greater than zero and no more than 5s; set --chat-hook-timeout to a valid duration", hookTimeout)
			}
		}
	}

	if timeout := c.AI.Chat.StreamSilenceTimeout.Value(); timeout < 0 || timeout > 24*time.Hour {
		return xerrors.Errorf("chat stream silence timeout (%s) must be between 0 and 24h; set --chat-stream-silence-timeout to a valid duration", timeout)
	}

	for _, limit := range []struct {
		flag  string
		value int64
	}{
		{"chat-max-steps-per-turn", c.AI.Chat.MaxStepsPerTurn.Value()},
		{"chat-max-generation-retries", c.AI.Chat.MaxGenerationRetries.Value()},
		{"chat-max-queued-messages-per-chat", c.AI.Chat.MaxQueuedMessagesPerChat.Value()},
		{"chat-max-attachments-per-chat", c.AI.Chat.MaxAttachmentsPerChat.Value()},
		{"chat-max-prompt-bytes", c.AI.Chat.MaxPromptBytes.Value()},
		{"chat-max-concurrent-recording-uploads", c.AI.Chat.MaxConcurrentRecordingUploads.Value()},
	} {
		if limit.value < 1 || limit.value > math.MaxInt32 {
			return xerrors.Errorf("--%s (%d) must be between 1 and %d", limit.flag, limit.value, math.MaxInt32)
		}
	}

	// Gated on the builder being enabled and run here rather than as a per-option
	// serpent validator, which only fires in Set and so misses the YAML path.
	if !c.TemplateBuilder.Disabled.Value() {
		if _, err := NormalizeTemplateBuilderRegistryURL(c.TemplateBuilder.RegistryURL.Value()); err != nil {
			return err
		}
	}

	return nil
}

// DeploymentOptionsWithoutSecrets returns a copy of the OptionSet with secret values omitted.
func DeploymentOptionsWithoutSecrets(set serpent.OptionSet) serpent.OptionSet {
	cpy := make(serpent.OptionSet, 0, len(set))
	for _, opt := range set {
		cpyOpt := opt
		if IsSecretDeploymentOption(cpyOpt) {
			cpyOpt.Value = nil
		}
		cpy = append(cpy, cpyOpt)
	}
	return cpy
}

// WithoutSecrets returns a copy of the config without secret values.
func (c *DeploymentValues) WithoutSecrets() (*DeploymentValues, error) {
	var ff DeploymentValues

	// Create copy via JSON.
	byt, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(byt, &ff)
	if err != nil {
		return nil, err
	}

	for _, opt := range ff.Options() {
		if !IsSecretDeploymentOption(opt) {
			continue
		}

		// This only works with string values for now.
		switch v := opt.Value.(type) {
		case *serpent.String, *serpent.StringArray:
			err := v.Set("")
			if err != nil {
				panic(err)
			}
		default:
			return nil, xerrors.Errorf("unsupported type %T", v)
		}
	}

	return &ff, nil
}

// DeploymentConfig returns the deployment config for the coder server.
func (c *Client) DeploymentConfig(ctx context.Context) (*DeploymentConfig, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/deployment/config", nil)
	if err != nil {
		return nil, xerrors.Errorf("execute request: %w", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}

	conf := &DeploymentValues{}
	resp := &DeploymentConfig{
		Values:  conf,
		Options: conf.Options(),
	}
	return resp, ReadBodyAsJSON(res, resp)
}

func (c *Client) DeploymentStats(ctx context.Context) (DeploymentStats, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/deployment/stats", nil)
	if err != nil {
		return DeploymentStats{}, xerrors.Errorf("execute request: %w", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return DeploymentStats{}, ReadBodyAsError(res)
	}

	var df DeploymentStats
	return df, ReadBodyAsJSON(res, &df)
}

type AppearanceConfig struct {
	ApplicationName string `json:"application_name"`
	LogoURL         string `json:"logo_url"`
	DocsURL         string `json:"docs_url"`
	// Deprecated: ServiceBanner has been replaced by AnnouncementBanners.
	ServiceBanner       BannerConfig   `json:"service_banner"`
	AnnouncementBanners []BannerConfig `json:"announcement_banners"`
	SupportLinks        []LinkConfig   `json:"support_links,omitempty"`
	CodernautsEnabled   bool           `json:"codernauts_enabled"`
}

type UpdateAppearanceConfig struct {
	ApplicationName string `json:"application_name"`
	LogoURL         string `json:"logo_url"`
	// Deprecated: ServiceBanner has been replaced by AnnouncementBanners.
	ServiceBanner       BannerConfig   `json:"service_banner"`
	AnnouncementBanners []BannerConfig `json:"announcement_banners"`
	CodernautsEnabled   bool           `json:"codernauts_enabled"`
}

// Deprecated: ServiceBannerConfig has been renamed to BannerConfig.
type ServiceBannerConfig = BannerConfig

type BannerConfig struct {
	Enabled         bool   `json:"enabled"`
	Message         string `json:"message,omitempty"`
	BackgroundColor string `json:"background_color,omitempty"`
}

// Appearance returns the configuration that modifies the visual
// display of the dashboard.
func (c *Client) Appearance(ctx context.Context) (AppearanceConfig, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/appearance", nil)
	if err != nil {
		return AppearanceConfig{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AppearanceConfig{}, ReadBodyAsError(res)
	}
	var cfg AppearanceConfig
	return cfg, ReadBodyAsJSON(res, &cfg)
}

func (c *Client) UpdateAppearance(ctx context.Context, appearance UpdateAppearanceConfig) error {
	res, err := c.Request(ctx, http.MethodPut, "/api/v2/appearance", appearance)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ReadBodyAsError(res)
	}
	return nil
}

// BuildInfoResponse contains build information for this instance of Coder.
type BuildInfoResponse struct {
	// References the current Coder version. For production builds, this will link
	// directly to a release. For development builds, this will link to a commit.
	ExternalURL string `json:"external_url"`
	// Returns the semantic version of the build.
	Version string `json:"version"`
	// The URL to hit the deployment's dashboard. For external workspace proxies,
	// this is the coderd they are connected to.
	DashboardURL string `json:"dashboard_url"`
	// A boolean that indicates whether telemetry is enabled.
	Telemetry bool `json:"telemetry"`
	// Whether the OAuth 2.1 authorization server is enabled. The dashboard uses it
	// to show or hide OAuth2 navigation.
	OAuth2Provider bool `json:"oauth2_provider"`

	WorkspaceProxy bool `json:"workspace_proxy"`

	// The current version of the Agent API (back versions MAY still be supported).
	AgentAPIVersion string `json:"agent_api_version"`
	// The current version of the Provisioner API
	ProvisionerAPIVersion string `json:"provisioner_api_version"`

	// The message displayed to users when an outdated client is detected.
	UpgradeMessage string `json:"upgrade_message"`

	// The unique identifier for this deployment.
	DeploymentID string `json:"deployment_id"`

	// The public key for push notifications via Web Push.
	WebPushPublicKey string `json:"webpush_public_key,omitempty"`
}

type WorkspaceProxyBuildInfo struct {
	// TODO: @emyrk what should we include here?

	WorkspaceProxy bool `json:"workspace_proxy"`
	// The URL of the coderd this proxy is connected to.
	DashboardURL string `json:"dashboard_url"`
}

// CanonicalVersion trims build information from the version.
// E.g. 'v0.7.4-devel+11573034' -> 'v0.7.4'.
func (b BuildInfoResponse) CanonicalVersion() string {
	// We do a little hack here to massage the string into a form
	// that works well with semver.
	trimmed := strings.ReplaceAll(b.Version, "-devel+", "+devel-")
	return semver.Canonical(trimmed)
}

// BuildInfo returns build information for this instance of Coder.
func (c *Client) BuildInfo(ctx context.Context) (BuildInfoResponse, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/buildinfo", nil)
	if err != nil {
		return BuildInfoResponse{}, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK || ExpectJSONMime(res) != nil {
		return BuildInfoResponse{}, ReadBodyAsError(res)
	}

	var buildInfo BuildInfoResponse
	return buildInfo, ReadBodyAsJSON(res, &buildInfo)
}

type Experiment string

const (
	// Add new experiments here!
	ExperimentExample                   Experiment = "example"                     // This isn't used for anything.
	ExperimentNotifications             Experiment = "notifications"               // Sends notifications via SMTP and webhooks following certain events.
	ExperimentWorkspaceUsage            Experiment = "workspace-usage"             // Enables the new workspace usage tracking.
	ExperimentMCPServerHTTP             Experiment = "mcp-server-http"             // Enables the MCP HTTP server functionality.
	ExperimentWorkspaceBuildUpdates     Experiment = "workspace-build-updates"     // Enables publishing workspace build updates to the all builds pubsub channel.
	ExperimentNoNATSPubsub              Experiment = "no_nats_pubsub"              // Disables the embedded NATS pubsub, falling back to PostgreSQL pubsub.
	ExperimentWorkspaceCapableLicensing Experiment = "workspace-capable-licensing" // Counts only users holding the workspace-create permission toward the license seat limit.
	ExperimentAIGatewaySeatExclusion    Experiment = "ai-gateway-seat-exclusion"   // Excludes AI Gateway (AI Bridge) usage from AI Governance seat consumption.
	ExperimentAIGatewayReverseProxy     Experiment = "ai-gateway-reverse-proxy"    // Uses stateless reverse proxy routing when MCP injection is not configured.
	ExperimentChatProjectSharing        Experiment = "chat-project-sharing"        // Enables sharing agent chat projects with other users and groups.
	ExperimentChatVirtualDesktop        Experiment = "chat-virtual-desktop"        // Enables virtual desktop and computer use for agents.
	ExperimentAgentLifecycleHooks       Experiment = "agent-lifecycle-hooks"       // Enables chat lifecycle hook webhooks for agent chats.
	ExperimentChatInlineMCPServers      Experiment = "chat-inline-mcp-servers"     // Enables inline MCP servers declared on POST /chats.
	ExperimentEnableAIWorkspaceDebug    Experiment = "enable-ai-workspace-debug"   // Enables debugging failed workspace builds with Coder Agents.
	ExperimentChatStageMetrics          Experiment = "chat-stage-metrics"          // Exposes chat lifecycle stage durations as Prometheus metrics.
	ExperimentChatACPSubagents          Experiment = "chat-acp-subagents"          // Enables workspace-local ACP subagent tools in root chats.
	ExperimentChatAutomations           Experiment = "chat-automations"            // Enables webhook and scheduled automations that deliver prompts to agent chats.
	ExperimentAgentPlugins              Experiment = "agent-plugins"               // Enables skills and MCP servers from Agent Plugins (agent-plugins.org) in workspaces.
	ExperimentOpenPreview               Experiment = "open-preview"                // Enables workspace previews in Coder Agents.
	ExperimentMCPServerProducerEvents   Experiment = "mcp-server-producer-events"  // Enables MCP Events produced by the Coder MCP server.
)

func (e Experiment) DisplayName() string {
	switch e {
	case ExperimentExample:
		return "Example Experiment"
	case ExperimentNotifications:
		return "SMTP and Webhook Notifications"
	case ExperimentWorkspaceUsage:
		return "Workspace Usage Tracking"
	case ExperimentMCPServerHTTP:
		return "MCP HTTP Server Functionality"
	case ExperimentWorkspaceBuildUpdates:
		return "Workspace Build Updates Channel"
	case ExperimentNoNATSPubsub:
		return "No NATS Pubsub"
	case ExperimentWorkspaceCapableLicensing:
		return "Workspace-Capable Licensing"
	case ExperimentAIGatewaySeatExclusion:
		return "AI Gateway Seat Exclusion"
	case ExperimentAIGatewayReverseProxy:
		return "AI Gateway Reverse Proxy"
	case ExperimentChatProjectSharing:
		return "Chat Project Sharing"
	case ExperimentChatVirtualDesktop:
		return "Chat Virtual Desktop"
	case ExperimentAgentLifecycleHooks:
		return "Agent Lifecycle Hooks"
	case ExperimentChatInlineMCPServers:
		return "Chat Inline MCP Servers"
	case ExperimentEnableAIWorkspaceDebug:
		return "AI Workspace Debugging"
	case ExperimentChatACPSubagents:
		return "Chat ACP Subagents"
	case ExperimentChatAutomations:
		return "Chat Automations"
	case ExperimentAgentPlugins:
		return "Agent Plugins"
	case ExperimentOpenPreview:
		return "Open Preview"
	case ExperimentMCPServerProducerEvents:
		return "MCP Server Producer Events"
	default:
		// Split on hyphen and convert to title case
		// e.g. "mcp-server-http" -> "Mcp Server Http"
		caser := cases.Title(language.English)
		return caser.String(strings.ReplaceAll(string(e), "-", " "))
	}
}

// ExperimentsKnown should include all experiments defined above.
var ExperimentsKnown = Experiments{
	ExperimentExample,
	ExperimentNotifications,
	ExperimentWorkspaceUsage,
	ExperimentMCPServerHTTP,
	ExperimentNoNATSPubsub,
	ExperimentWorkspaceBuildUpdates,
	ExperimentWorkspaceCapableLicensing,
	ExperimentAIGatewaySeatExclusion,
	ExperimentAIGatewayReverseProxy,
	ExperimentChatProjectSharing,
	ExperimentChatVirtualDesktop,
	ExperimentAgentLifecycleHooks,
	ExperimentChatInlineMCPServers,
	ExperimentEnableAIWorkspaceDebug,
	ExperimentChatStageMetrics,
	ExperimentChatACPSubagents,
	ExperimentChatAutomations,
	ExperimentAgentPlugins,
	ExperimentOpenPreview,
	ExperimentMCPServerProducerEvents,
}

// ExperimentsSafe should include all experiments that are safe for
// users to opt-in to via --experimental='*'.
// Experiments that are not ready for consumption by all users should
// not be included here and will be essentially hidden.
var ExperimentsSafe = Experiments{
	ExperimentChatStageMetrics,
	ExperimentChatProjectSharing,
}

// ExperimentsUserScoped lists the experiments that accept runtime rules
// evaluated per user. Experiments not listed here are read only from the
// startup list and need a restart to change.
var ExperimentsUserScoped = Experiments{
	ExperimentExample,
	ExperimentChatAutomations,
}

// Experiments is a list of experiments.
// Multiple experiments may be enabled at the same time.
// Experiments are not safe for production use, and are not guaranteed to
// be backwards compatible. They may be removed or renamed at any time.
// The below typescript-ignore annotation allows our typescript generator
// to generate an enum list, which is used in the frontend.
// @typescript-ignore Experiments
type Experiments []Experiment

// Enabled returns a list of experiments that are enabled for the deployment.
func (e Experiments) Enabled(ex Experiment) bool {
	return slices.Contains(e, ex)
}

func (c *Client) Experiments(ctx context.Context) (Experiments, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/experiments", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var exp []Experiment
	return exp, ReadBodyAsJSON(res, &exp)
}

// AvailableExperiments is an expandable type that returns all safe experiments
// available to be used with a deployment.
type AvailableExperiments struct {
	Safe []Experiment `json:"safe"`
}

func (c *Client) SafeExperiments(ctx context.Context) (AvailableExperiments, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/experiments/available", nil)
	if err != nil {
		return AvailableExperiments{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AvailableExperiments{}, ReadBodyAsError(res)
	}
	var exp AvailableExperiments
	return exp, ReadBodyAsJSON(res, &exp)
}

type DAUsResponse struct {
	Entries      []DAUEntry `json:"entries"`
	TZHourOffset int        `json:"tz_hour_offset"`
}

type DAUEntry struct {
	// A string formatted as 2024-01-31. Timezone and time information is not
	// included.
	Date   string `json:"date"`
	Amount int    `json:"amount"`
}

type DAURequest struct {
	TZHourOffset int
}

func (d DAURequest) asRequestOption() RequestOption {
	return func(r *http.Request) {
		q := r.URL.Query()
		q.Set("tz_offset", strconv.Itoa(d.TZHourOffset))
		r.URL.RawQuery = q.Encode()
	}
}

// TimezoneOffsetHourWithTime is implemented to match the javascript 'getTimezoneOffset()' function.
// This is the amount of time between this date evaluated in UTC and evaluated in the 'loc'
// The trivial case of times being on the same day is:
// 'time.Now().UTC().Hour() - time.Now().In(loc).Hour()'
func TimezoneOffsetHourWithTime(now time.Time, loc *time.Location) int {
	if loc == nil {
		// Default to UTC time to be consistent across all callers.
		loc = time.UTC
	}
	_, offsetSec := now.In(loc).Zone()
	// Convert to hours and flip the sign
	return -1 * offsetSec / 60 / 60
}

func TimezoneOffsetHour(loc *time.Location) int {
	return TimezoneOffsetHourWithTime(time.Now(), loc)
}

func (c *Client) DeploymentDAUsLocalTZ(ctx context.Context) (*DAUsResponse, error) {
	return c.DeploymentDAUs(ctx, TimezoneOffsetHour(time.Local))
}

// DeploymentDAUs requires a tzOffset in hours. Use 0 for UTC, and TimezoneOffsetHour(time.Local) for the
// local timezone.
func (c *Client) DeploymentDAUs(ctx context.Context, tzOffset int) (*DAUsResponse, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/insights/daus", nil, DAURequest{
		TZHourOffset: tzOffset,
	}.asRequestOption())
	if err != nil {
		return nil, xerrors.Errorf("execute request: %w", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}

	var resp DAUsResponse
	return &resp, ReadBodyAsJSON(res, &resp)
}

type AppHostResponse struct {
	// The externally accessible URL for the Coder instance.
	Host string `json:"host"`
}

// AppHost returns the site-wide application wildcard hostname
// e.g. "*--apps.coder.com". Apps are accessible at:
// "<app-name>--<agent-name>--<workspace-name>--<username><app-host>", e.g.
// "my-app--agent--workspace--username--apps.coder.com".
//
// If the app host is not set, the response will contain an empty string.
func (c *Client) AppHost(ctx context.Context) (AppHostResponse, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/applications/host", nil)
	if err != nil {
		return AppHostResponse{}, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return AppHostResponse{}, ReadBodyAsError(res)
	}

	var host AppHostResponse
	return host, ReadBodyAsJSON(res, &host)
}

type WorkspaceConnectionLatencyMS struct {
	P50 float64
	P95 float64
}

type WorkspaceDeploymentStats struct {
	Pending  int64 `json:"pending"`
	Building int64 `json:"building"`
	Running  int64 `json:"running"`
	Failed   int64 `json:"failed"`
	Stopped  int64 `json:"stopped"`

	ConnectionLatencyMS WorkspaceConnectionLatencyMS `json:"connection_latency_ms"`
	RxBytes             int64                        `json:"rx_bytes"`
	TxBytes             int64                        `json:"tx_bytes"`
}

type SessionCountDeploymentStats struct {
	// Holds one entry per reported app name, each carrying the family it totals
	// under. The fields below duplicate those totals for one release.
	Apps map[string]SessionCountApp `json:"apps"`
	// Deprecated: total Apps by Family instead.
	VSCode int64 `json:"vscode"`
	// Deprecated: total Apps by Family instead.
	SSH int64 `json:"ssh"`
	// Deprecated: total Apps by Family instead.
	JetBrains int64 `json:"jetbrains"`
	// Deprecated: total Apps by Family instead.
	ReconnectingPTY int64 `json:"reconnecting_pty"`
}

type DeploymentStats struct {
	// The time in which stats are aggregated from. This might be back in time a
	// specific duration or interval.
	AggregatedFrom time.Time `json:"aggregated_from" format:"date-time"`
	// The time in which stats are collected at.
	CollectedAt time.Time `json:"collected_at" format:"date-time"`
	// The time when the next batch of stats will be updated.
	NextUpdateAt time.Time `json:"next_update_at" format:"date-time"`

	Workspaces   WorkspaceDeploymentStats    `json:"workspaces"`
	SessionCount SessionCountDeploymentStats `json:"session_count"`
}

type SSHConfigResponse struct {
	// The prefix we append to workspace names for SSH hostnames.
	//
	// Deprecated: use `hostname_suffix` instead.
	HostnamePrefix string `json:"hostname_prefix"`

	// The suffix to append to workspace names for SSH hostnames.
	HostnameSuffix   string            `json:"hostname_suffix"`
	SSHConfigOptions map[string]string `json:"ssh_config_options"`
}

// Validate checks that the deployment-provided SSH configuration is safe to
// write into a user's local SSH config. Validating here ensures a deployment
// can never serve config that the client would reject.
func (r SSHConfigResponse) Validate() error {
	if r.HostnamePrefix != "" {
		if err := ValidateWorkspaceHostnamePrefix(r.HostnamePrefix); err != nil {
			return err
		}
	}
	if r.HostnameSuffix != "" {
		if err := ValidateWorkspaceHostnameSuffix(r.HostnameSuffix); err != nil {
			return err
		}
	}
	return ValidateSSHConfigOptions(r.SSHConfigOptions)
}

// SSHConfiguration returns information about the SSH configuration for the
// Coder instance.
func (c *Client) SSHConfiguration(ctx context.Context) (SSHConfigResponse, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/deployment/ssh", nil)
	if err != nil {
		return SSHConfigResponse{}, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return SSHConfigResponse{}, ReadBodyAsError(res)
	}

	var sshConfig SSHConfigResponse
	return sshConfig, ReadBodyAsJSON(res, &sshConfig)
}

type CryptoKeyFeature string

const (
	CryptoKeyFeatureWorkspaceAppsAPIKey CryptoKeyFeature = "workspace_apps_api_key"
	//nolint:gosec // This denotes a type of key, not a literal.
	CryptoKeyFeatureWorkspaceAppsToken CryptoKeyFeature = "workspace_apps_token"
	CryptoKeyFeatureOIDCConvert        CryptoKeyFeature = "oidc_convert"
	CryptoKeyFeatureChatFilesToken     CryptoKeyFeature = "chat_files_token"
	CryptoKeyFeatureTailnetResume      CryptoKeyFeature = "tailnet_resume"
	// CryptoKeyFeatureNATSCA is the CA that signs NATS cluster mTLS leaf
	// certificates. Its secret is a PEM cert+key bundle (not a hex secret like
	// the other features) and contains a private key, so it must never be
	// served over the API. It is deliberately excluded from
	// whitelistedCryptoKeyFeatures in enterprise/coderd/workspaceproxy.go.
	CryptoKeyFeatureNATSCA CryptoKeyFeature = "nats_ca"
)

type CryptoKey struct {
	Feature   CryptoKeyFeature `json:"feature"`
	Secret    string           `json:"secret"`
	DeletesAt time.Time        `json:"deletes_at" format:"date-time"`
	Sequence  int32            `json:"sequence"`
	StartsAt  time.Time        `json:"starts_at" format:"date-time"`
}

func (c CryptoKey) CanSign(now time.Time) bool {
	now = now.UTC()
	isAfterStartsAt := !c.StartsAt.IsZero() && !now.Before(c.StartsAt)
	return isAfterStartsAt && c.CanVerify(now)
}

func (c CryptoKey) CanVerify(now time.Time) bool {
	now = now.UTC()
	hasSecret := c.Secret != ""
	beforeDelete := c.DeletesAt.IsZero() || now.Before(c.DeletesAt)
	return hasSecret && beforeDelete
}

// ComputeMaxIdleConns calculates the effective maxIdleConns value. If
// configuredIdle is "auto", it returns maxOpen/3 with a minimum of 1. If
// configuredIdle exceeds maxOpen, it returns an error.
func ComputeMaxIdleConns(maxOpen int, configuredIdle string) (int, error) {
	configuredIdle = strings.TrimSpace(configuredIdle)
	if configuredIdle == PostgresConnMaxIdleAuto {
		computed := maxOpen / 3
		if computed < 1 {
			return 1, nil
		}
		return computed, nil
	}
	idle, err := strconv.Atoi(configuredIdle)
	if err != nil {
		return 0, xerrors.Errorf("invalid max idle connections %q: must be %q or >= 0", configuredIdle, PostgresConnMaxIdleAuto)
	}
	if idle < 0 {
		return 0, xerrors.Errorf("max idle connections must be %q or >= 0", PostgresConnMaxIdleAuto)
	}
	if idle > maxOpen {
		return 0, xerrors.Errorf("max idle connections (%d) cannot exceed max open connections (%d)", idle, maxOpen)
	}
	return idle, nil
}
