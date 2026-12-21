package rbac

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/rbac/policy"
)

// policyBenchCase is one authorization request measured against every
// authorizer implementation.
type policyBenchCase struct {
	name    string
	subject Subject
	action  policy.Action
	object  Object
	// allow is the decision every implementation must reach for object,
	// both from a direct Authorize and from the prepared authorizer.
	allow bool
}

// BenchmarkPolicy compares identical requests with pre-expanded subjects.
// Use benchstat -col /impl to compare implementations.
func BenchmarkPolicy(b *testing.B) {
	ctx := b.Context()
	for _, c := range policyBenchCases(b) {
		b.Run("case="+c.name, func(b *testing.B) {
			for _, impl := range []struct {
				name string
				auth Authorizer
			}{
				{"native", NewAuthorizer(prometheus.NewRegistry())},
				{"rego", newRegoAuthorizer(prometheus.NewRegistry())},
			} {
				subject := c.subject
				if impl.name == "rego" {
					subject.Roles = regoBenchmarkRoles{Roles: subject.cached.Roles, value: must(subject.regoValue())}
				}
				auth := impl.auth
				prepared := must(auth.Prepare(ctx, subject, c.action, c.object.Type))
				cached := Cacher(auth)
				// Keep the original subject for cache keys. Wrapping its roles to supply
				// a precomputed Rego input would change the JSON used for hashing.
				c.requireDecision(b, "direct", auth.Authorize(ctx, subject, c.action, c.object))
				c.requireDecision(b, "prepared", prepared.Authorize(ctx, c.object))
				c.requireDecision(b, "cached", cached.Authorize(ctx, c.subject, c.action, c.object))
				run := func(op string, fn func(*testing.B)) { b.Run("op="+op+"/impl="+impl.name, fn) }
				run("Authorize", func(b *testing.B) {
					for b.Loop() {
						c.checkDecision(b, auth.Authorize(ctx, subject, c.action, c.object))
					}
				})
				run("Prepare", func(b *testing.B) {
					for b.Loop() {
						if _, err := auth.Prepare(ctx, subject, c.action, c.object.Type); err != nil {
							b.Fatal(err)
						}
					}
				})
				run("PreparedAuthorize", func(b *testing.B) {
					for b.Loop() {
						c.checkDecision(b, prepared.Authorize(ctx, c.object))
					}
				})
				run("CompileToSQL", func(b *testing.B) {
					for b.Loop() {
						if _, err := prepared.CompileToSQL(ctx, ConfigWorkspaces()); err != nil {
							b.Fatal(err)
						}
					}
				})
				run("PrepareAndSQL", func(b *testing.B) {
					for b.Loop() {
						p, err := auth.Prepare(ctx, subject, c.action, c.object.Type)
						if err != nil {
							b.Fatal(err)
						}
						if _, err := p.CompileToSQL(ctx, ConfigWorkspaces()); err != nil {
							b.Fatal(err)
						}
					}
				})
				run("CachedAuthorize", func(b *testing.B) {
					for b.Loop() {
						c.checkDecision(b, cached.Authorize(ctx, c.subject, c.action, c.object))
					}
				})
			}
		})
	}
}

// policyBenchCases builds the benchmark inputs. Every role and scope is
// checked with Valid so the benchmark never measures a malformed policy.
func policyBenchCases(b *testing.B) []policyBenchCase {
	b.Helper()

	newOrgs := func(n int) []uuid.UUID {
		orgs := make([]uuid.UUID, n)
		for i := range orgs {
			orgs[i] = uuid.New()
		}
		return orgs
	}

	// memberRoles returns the roles of a regular user in orgs: the site
	// member role plus, per org, the organization-member system role and the
	// default organization-workspace-access role.
	memberRoles := func(orgs []uuid.UUID) Roles {
		roles := Roles{must(RoleByName(RoleMember()))}
		for _, org := range orgs {
			roles = append(roles,
				orgMemberRole(org),
				must(RoleByName(ScopedRoleOrgWorkspaceAccess(org))),
			)
		}
		return roles
	}

	// everyoneGroups returns the "Everyone" group of each org, whose ID is the
	// org ID.
	everyoneGroups := func(orgs []uuid.UUID) []string {
		groups := make([]string, 0, len(orgs))
		for _, org := range orgs {
			groups = append(groups, org.String())
		}
		return groups
	}

	newSubject := func(id uuid.UUID, roles Roles, groups []string, scope ExpandableScope) Subject {
		for _, r := range roles {
			require.NoError(b, r.Valid(), "role %s", r.Identifier)
		}
		expanded, err := scope.Expand()
		require.NoError(b, err, "expand scope")
		require.NoError(b, expanded.Valid(), "scope %s", expanded.Identifier)
		return Subject{
			ID:     id.String(),
			Roles:  roles,
			Groups: groups,
			Scope:  scope,
		}.WithCachedASTValue()
	}

	otherUser := uuid.NewString()
	var cases []policyBenchCase

	// Owner reading another user's workspace: allowed by the site-wide
	// owner permission, so Prepare is unconditionally true.
	{
		userID := uuid.New()
		orgs := newOrgs(1)
		roles := memberRoles(orgs)
		roles = append(roles, must(RoleByName(RoleOwner())))
		cases = append(cases, policyBenchCase{
			name:    "owner",
			subject: newSubject(userID, roles, everyoneGroups(orgs), ScopeAll),
			action:  policy.ActionRead,
			object:  ResourceWorkspace.WithID(uuid.New()).InOrg(orgs[0]).WithOwner(otherUser),
			allow:   true,
		})
	}

	// Member reading their own workspace in the last of n orgs: allowed by
	// the org member permission from organization-workspace-access.
	for _, n := range []int{1, 10, 100} {
		userID := uuid.New()
		orgs := newOrgs(n)
		cases = append(cases, policyBenchCase{
			name:    fmt.Sprintf("member-%dorgs", n),
			subject: newSubject(userID, memberRoles(orgs), everyoneGroups(orgs), ScopeAll),
			action:  policy.ActionRead,
			object:  ResourceWorkspace.WithID(uuid.New()).InOrg(orgs[n-1]).WithOwner(userID.String()),
			allow:   true,
		})
	}

	// Member of 10 orgs reading another user's workspace in one of those
	// orgs without an ACL entry: every rule is evaluated and none allows.
	{
		userID := uuid.New()
		orgs := newOrgs(10)
		cases = append(cases, policyBenchCase{
			name:    "deny",
			subject: newSubject(userID, memberRoles(orgs), everyoneGroups(orgs), ScopeAll),
			action:  policy.ActionRead,
			object:  ResourceWorkspace.WithID(uuid.New()).InOrg(orgs[9]).WithOwner(otherUser),
			allow:   false,
		})
	}

	// Org member reading another user's workspace shared with them through
	// the user ACL, using a workspace:read token scope allow-listed to that
	// single workspace. Roles grant nothing here, so the decision rests on
	// the ACL rule and the scope allow list.
	{
		userID := uuid.New()
		orgs := newOrgs(1)
		workspaceID := uuid.New()
		scope := must(ExpandScope(ScopeName(ResourceWorkspace.Type + ":" + string(policy.ActionRead))))
		scope.AllowIDList = []AllowListElement{{Type: ResourceWorkspace.Type, ID: workspaceID.String()}}
		cases = append(cases, policyBenchCase{
			name:    "acl-scoped",
			subject: newSubject(userID, memberRoles(orgs), everyoneGroups(orgs), scope),
			action:  policy.ActionRead,
			object: ResourceWorkspace.WithID(workspaceID).InOrg(orgs[0]).WithOwner(otherUser).
				WithACLUserList(map[string][]policy.Action{
					userID.String(): {policy.ActionRead},
				}),
			allow: true,
		})
	}

	return cases
}

// requireDecision fails unless err matches the expected decision.
// A denial must be an authorization failure, not some other error.
func (c *policyBenchCase) requireDecision(b *testing.B, desc string, err error) {
	b.Helper()
	if c.allow {
		require.NoError(b, err, "%s: expected allow", desc)
		return
	}
	require.Error(b, err, "%s: expected deny", desc)
	require.True(b, IsUnauthorizedError(err), "%s: expected unauthorized error, got %v", desc, err)
}

// checkDecision is the hot-loop form of requireDecision.
// It only compares the outcome so the check adds negligible cost per
// iteration.
func (c *policyBenchCase) checkDecision(b *testing.B, err error) {
	if (err == nil) == c.allow {
		return
	}
	b.Helper()
	b.Fatalf("decision mismatch: expected allow=%t, got err=%v", c.allow, err)
}
