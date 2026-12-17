package rbac

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/testutil"
)

// Fixed identifiers keep differential failures reproducible.
const (
	diffMe    = "differential-me"
	diffOther = "differential-other"
	diffGroup = "differential-group"
)

var (
	diffOrgA = uuid.MustParse("00000000-0000-4000-8000-0000000000a1")
	diffOrgB = uuid.MustParse("00000000-0000-4000-8000-0000000000b2")
	// diffOrgC is never an organization membership of any subject.
	diffOrgC      = uuid.MustParse("00000000-0000-4000-8000-0000000000c3")
	diffAllowedID = uuid.MustParse("00000000-0000-4000-8000-0000000000d4")
	diffOtherID   = uuid.MustParse("00000000-0000-4000-8000-0000000000e5")
)

var diffActions = []policy.Action{
	policy.ActionCreate,
	policy.ActionRead,
	policy.ActionUpdate,
	policy.ActionDelete,
}

var diffTypes = []string{ResourceWorkspace.Type, ResourceTemplate.Type}

type diffSubject struct {
	name    string
	subject Subject
}

// TestNativeAuthorizerMatchesRego checks that the native authorizer makes the
// same decision as the Rego policy across a deterministic matrix of subjects,
// actions, and objects. Each subject targets a policy rule or an interaction
// between rules: vote levels, negation, organization membership, ACLs,
// any_org, and scopes.
func TestNativeAuthorizerMatchesRego(t *testing.T) {
	t.Parallel()

	var (
		nativeAuthz Authorizer = NewAuthorizer(prometheus.NewRegistry())
		regoAuthz   Authorizer = newRegoAuthorizer(prometheus.NewRegistry())
	)
	objects := diffObjects()
	for _, s := range diffSubjects() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			for _, action := range diffActions {
				for _, typ := range diffTypes {
					reference, err := regoAuthz.Prepare(ctx, s.subject, action, typ)
					require.NoError(t, err)
					prepared, err := nativeAuthz.Prepare(ctx, s.subject, action, typ)
					require.NoError(t, err)
					for _, o := range objects {
						if o.Type != typ {
							continue
						}
						check := func(path string, want, got error) {
							t.Helper()
							if want != nil {
								require.True(t, IsUnauthorizedError(want), "Rego %s %s %+v: %v", path, action, o, want)
							}
							if got != nil {
								require.True(t, IsUnauthorizedError(got), "native %s %s %+v: %v", path, action, o, got)
							}
							require.Equal(t, want == nil, got == nil, "%s %s %+v", path, action, o)
						}
						check("direct", regoAuthz.Authorize(ctx, s.subject, action, o), nativeAuthz.Authorize(ctx, s.subject, action, o))
						// AnyOrgOwner is a question about the subject, not a row predicate.
						if !o.AnyOrgOwner {
							check("prepared", reference.Authorize(ctx, o), prepared.Authorize(ctx, o))
						}
					}
				}
			}
		})
	}
}

func TestPreparedPolicySnapshot(t *testing.T) {
	t.Parallel()
	auth := NewAuthorizer(prometheus.NewRegistry())
	scope := must(ScopeAll.Expand())
	scope.AllowIDList = []AllowListElement{{Type: ResourceWorkspace.Type, ID: diffAllowedID.String()}}
	roles := Roles{{ByOrgID: map[string]OrgPermissions{diffOrgA.String(): {}}}}
	subject := Subject{ID: diffMe, Groups: []string{diffGroup}, Roles: roles, Scope: scope}
	o := ResourceWorkspace.InOrg(diffOrgA).WithID(diffAllowedID).WithGroupACL(map[string][]policy.Action{diffGroup: {policy.ActionRead}})
	ctx := t.Context()
	prepared, err := auth.Prepare(ctx, subject, policy.ActionRead, o.Type)
	require.NoError(t, err)
	filter, err := prepared.CompileToSQL(ctx, ConfigWorkspaces())
	require.NoError(t, err)
	subject.Groups[0] = diffOther
	scope.AllowIDList[0].ID = diffOtherID.String()
	delete(roles[0].ByOrgID, o.OrgID)
	require.True(t, IsUnauthorizedError(auth.Authorize(ctx, subject, policy.ActionRead, o)))
	require.NoError(t, prepared.Authorize(ctx, o))
	after, err := prepared.CompileToSQL(ctx, ConfigWorkspaces())
	require.NoError(t, err)
	require.Equal(t, filter, after)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, prepared.Authorize(canceled, o), context.Canceled)
	_, err = prepared.CompileToSQL(canceled, ConfigWorkspaces())
	require.ErrorIs(t, err, context.Canceled)
	_, err = auth.Prepare(canceled, subject, policy.ActionRead, o.Type)
	require.ErrorIs(t, err, context.Canceled)
}

// TestNativeAuthorizerRejectsInvalidInput checks that the native authorizer
// rejects the inputs Rego rejects, even when the subject's roles would
// otherwise allow the request.
func TestNativeAuthorizerRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	authorizers := []struct {
		name  string
		authz Authorizer
	}{
		{name: "native", authz: NewAuthorizer(prometheus.NewRegistry())},
		{name: "rego", authz: newRegoAuthorizer(prometheus.NewRegistry())},
	}
	siteAll := Roles{{
		Identifier: RoleIdentifier{Name: "differential-site-all"},
		Site:       []Permission{{ResourceType: policy.WildcardSymbol, Action: policy.WildcardSymbol}},
	}}
	scopeAll := must(ExpandScope(ScopeAll))
	inOrg := ResourceWorkspace.InOrg(diffOrgA).WithOwner(diffMe)

	tests := []struct {
		name    string
		subject Subject
		object  Object
		// prepare is set when Prepare must also reject the subject.
		prepare bool
	}{
		{
			name:    "NilRoles",
			subject: Subject{ID: diffMe, Scope: scopeAll},
			object:  inOrg,
			prepare: true,
		},
		{
			name:    "NilScope",
			subject: Subject{ID: diffMe, Roles: siteAll},
			object:  inOrg,
			prepare: true,
		},
		{
			name:    "AnyOrgWithOrgID",
			subject: Subject{ID: diffMe, Roles: siteAll, Scope: scopeAll},
			object: Object{
				Type:        ResourceWorkspace.Type,
				Owner:       diffMe,
				OrgID:       diffOrgA.String(),
				AnyOrgOwner: true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			for _, a := range authorizers {
				err := a.authz.Authorize(ctx, tt.subject, policy.ActionRead, tt.object)
				assert.Error(t, err, "%s authorize", a.name)
				if tt.prepare {
					_, err = a.authz.Prepare(ctx, tt.subject, policy.ActionRead, tt.object.Type)
					assert.Error(t, err, "%s prepare", a.name)
				}
			}
		})
	}
}

// Cross ownership with membership, then vary ACLs and scope IDs separately
// rather than evaluating every redundant permutation in the interpreter.
func diffObjects() []Object {
	var objects []Object
	for _, resource := range []Object{ResourceWorkspace, ResourceTemplate} {
		base := resource.InOrg(diffOrgA)
		for _, o := range []Object{resource, base, resource.InOrg(diffOrgB), resource.InOrg(diffOrgC), {Type: resource.Type, AnyOrgOwner: true}} {
			objects = append(objects, o, o.WithOwner(diffMe), o.WithOwner(diffOther))
		}
		objects = append(objects,
			Object{Type: resource.Type, OrgID: uuid.Nil.String(), Owner: diffMe},
			Object{Type: resource.Type, OrgID: uuid.Nil.String(), Owner: diffMe, AnyOrgOwner: true},
			base.WithID(diffAllowedID), base.WithID(diffOtherID),
			base.WithACLUserList(map[string][]policy.Action{diffMe: {policy.ActionRead}}),
			base.WithACLUserList(map[string][]policy.Action{diffMe: {policy.WildcardSymbol}}),
			base.WithACLUserList(map[string][]policy.Action{diffOther: {policy.WildcardSymbol}}),
			base.WithGroupACL(map[string][]policy.Action{diffGroup: {policy.ActionUpdate}}),
			base.WithGroupACL(map[string][]policy.Action{diffOrgA.String(): {policy.ActionRead}}),
			resource.InOrg(diffOrgC).WithACLUserList(map[string][]policy.Action{diffMe: {policy.WildcardSymbol}}),
			Object{Type: resource.Type, AnyOrgOwner: true, ACLGroupList: map[string][]policy.Action{"": {policy.ActionRead}}},
		)
	}
	return objects
}

func diffSubjects() []diffSubject {
	allow := func(resourceType string, action policy.Action) Permission {
		return Permission{ResourceType: resourceType, Action: action}
	}
	deny := func(resourceType string, action policy.Action) Permission {
		return Permission{Negate: true, ResourceType: resourceType, Action: action}
	}
	orgRole := func(name string, orgID uuid.UUID, perms OrgPermissions) Role {
		return Role{
			Identifier: RoleIdentifier{Name: name, OrganizationID: orgID},
			ByOrgID:    map[string]OrgPermissions{orgID.String(): perms},
		}
	}
	// membership grants nothing, but makes the subject a member of the org,
	// which ACLs and org-level votes depend on.
	membership := func(orgID uuid.UUID) Role {
		return orgRole("differential-membership", orgID, OrgPermissions{})
	}
	siteAll := Role{
		Identifier: RoleIdentifier{Name: "differential-site-all"},
		Site:       []Permission{allow(policy.WildcardSymbol, policy.WildcardSymbol)},
	}
	scopeAll := must(ExpandScope(ScopeAll))
	scopeSiteAll := func(name string, allowList []AllowListElement) Scope {
		return Scope{
			Role: Role{
				Identifier: RoleIdentifier{Name: name},
				Site:       []Permission{allow(policy.WildcardSymbol, policy.WildcardSymbol)},
			},
			AllowIDList: allowList,
		}
	}

	return []diffSubject{
		{
			// No memberships, so ACLs never apply and any_org votes are over
			// an empty set.
			name: "NoRoles",
			subject: Subject{
				ID:     diffMe,
				Roles:  Roles{},
				Groups: []string{diffGroup},
				Scope:  scopeAll,
			},
		},
		{
			// An empty subject ID equals an empty object owner at the user
			// level, but the member level requires a non-empty owner.
			name: "EmptySubjectID",
			subject: Subject{
				ID: "",
				Roles: Roles{
					{
						Identifier: RoleIdentifier{Name: "differential-user-read"},
						User:       []Permission{allow(ResourceWorkspace.Type, policy.ActionRead)},
					},
					orgRole("differential-member-read", diffOrgA, OrgPermissions{
						Member: []Permission{allow(ResourceWorkspace.Type, policy.ActionRead)},
					}),
				},
				Scope: scopeAll,
			},
		},
		{
			name: "SiteGrants",
			subject: Subject{
				ID: diffMe,
				Roles: Roles{{
					Identifier: RoleIdentifier{Name: "differential-site-grants"},
					Site: []Permission{
						allow(ResourceWorkspace.Type, policy.ActionRead),
						allow(policy.WildcardSymbol, policy.ActionUpdate),
					},
				}},
				Scope: scopeAll,
			},
		},
		{
			// A site-level deny blocks every role level but not ACLs.
			name: "SiteDenyKeepsACL",
			subject: Subject{
				ID:     diffMe,
				Groups: []string{diffGroup},
				Roles: Roles{
					{
						Identifier: RoleIdentifier{Name: "differential-site-deny"},
						Site:       []Permission{deny(ResourceWorkspace.Type, policy.WildcardSymbol)},
					},
					{
						Identifier: RoleIdentifier{Name: "differential-user-all"},
						User:       []Permission{allow(policy.WildcardSymbol, policy.WildcardSymbol)},
					},
					orgRole("differential-org-all", diffOrgA, OrgPermissions{
						Org:    []Permission{allow(policy.WildcardSymbol, policy.WildcardSymbol)},
						Member: []Permission{allow(policy.WildcardSymbol, policy.WildcardSymbol)},
					}),
				},
				Scope: scopeAll,
			},
		},
		{
			// Wildcard resource deny wins over wildcard allows at lower levels
			// for one action only.
			name: "WildcardSiteDeny",
			subject: Subject{
				ID: diffMe,
				Roles: Roles{
					{
						Identifier: RoleIdentifier{Name: "differential-site-deny-read"},
						Site:       []Permission{deny(policy.WildcardSymbol, policy.ActionRead)},
					},
					{
						Identifier: RoleIdentifier{Name: "differential-user-all"},
						User:       []Permission{allow(policy.WildcardSymbol, policy.WildcardSymbol)},
					},
					orgRole("differential-org-all", diffOrgA, OrgPermissions{
						Org: []Permission{allow(policy.WildcardSymbol, policy.WildcardSymbol)},
					}),
				},
				Scope: scopeAll,
			},
		},
		{
			// User-level allows and denies split across roles; a deny in any
			// role wins for the actions it names.
			name: "UserLevelNegation",
			subject: Subject{
				ID: diffMe,
				Roles: Roles{
					{
						Identifier: RoleIdentifier{Name: "differential-user-a"},
						User: []Permission{
							allow(ResourceWorkspace.Type, policy.WildcardSymbol),
							deny(ResourceWorkspace.Type, policy.ActionDelete),
						},
					},
					{
						Identifier: RoleIdentifier{Name: "differential-user-b"},
						User: []Permission{
							allow(ResourceTemplate.Type, policy.ActionRead),
							allow(policy.WildcardSymbol, policy.ActionUpdate),
						},
					},
				},
				Scope: scopeAll,
			},
		},
		{
			// Known-org asymmetry: org-level deny blocks member-level allow
			// in the same org, member-level deny wins within an org, and
			// permissions for one org never leak into another.
			name: "OrgAndMemberLevels",
			subject: Subject{
				ID: diffMe,
				Roles: Roles{
					orgRole("differential-a-1", diffOrgA, OrgPermissions{
						Org:    []Permission{allow(ResourceWorkspace.Type, policy.ActionRead)},
						Member: []Permission{allow(ResourceWorkspace.Type, policy.WildcardSymbol)},
					}),
					orgRole("differential-a-2", diffOrgA, OrgPermissions{
						Member: []Permission{deny(ResourceWorkspace.Type, policy.ActionDelete)},
					}),
					orgRole("differential-b-1", diffOrgB, OrgPermissions{
						Org: []Permission{deny(ResourceWorkspace.Type, policy.ActionUpdate)},
						Member: []Permission{
							allow(ResourceWorkspace.Type, policy.ActionRead),
							allow(ResourceWorkspace.Type, policy.ActionUpdate),
						},
					}),
					orgRole("differential-b-2", diffOrgB, OrgPermissions{
						Org: []Permission{allow(ResourceTemplate.Type, policy.WildcardSymbol)},
					}),
				},
				Scope: scopeAll,
			},
		},
		{
			// any_org takes the highest vote across orgs: read is denied in
			// both orgs, create is denied in one org and abstained in the
			// other, so the member-level allow applies. Known orgs still
			// apply the org-level deny.
			name: "AnyOrgVotes",
			subject: Subject{
				ID: diffMe,
				Roles: Roles{
					orgRole("differential-a", diffOrgA, OrgPermissions{
						Org: []Permission{
							deny(ResourceWorkspace.Type, policy.ActionCreate),
							deny(ResourceWorkspace.Type, policy.ActionRead),
						},
						Member: []Permission{
							allow(ResourceWorkspace.Type, policy.ActionCreate),
							allow(ResourceWorkspace.Type, policy.ActionRead),
							allow(ResourceWorkspace.Type, policy.ActionUpdate),
						},
					}),
					orgRole("differential-b", diffOrgB, OrgPermissions{
						Org: []Permission{deny(ResourceWorkspace.Type, policy.ActionRead)},
					}),
				},
				Scope: scopeAll,
			},
		},
		{
			// Memberships without permissions: only ACLs can allow.
			name: "MembershipACLOnly",
			subject: Subject{
				ID:     diffMe,
				Groups: []string{diffGroup},
				Roles:  Roles{membership(diffOrgA), membership(diffOrgB)},
				Scope:  scopeAll,
			},
		},
		{
			// Built-in roles a regular org member holds, crossed with the
			// whole object matrix.
			name: "BuiltinOrgMember",
			subject: Subject{
				ID:     diffMe,
				Groups: []string{diffGroup},
				Roles: Roles{
					must(RoleByName(RoleMember())),
					orgMemberRole(diffOrgA),
					must(RoleByName(ScopedRoleOrgWorkspaceAccess(diffOrgA))),
				},
				Scope: scopeAll,
			},
		},
		{
			// The scope applies the same levels as roles. Scope org
			// permissions only count for orgs the roles make the subject a
			// member of, so the diffOrgC scope grant never applies.
			name: "ScopeLevels",
			subject: Subject{
				ID:     diffMe,
				Groups: []string{diffGroup},
				Roles:  Roles{siteAll, membership(diffOrgA), membership(diffOrgB)},
				Scope: Scope{
					Role: Role{
						Identifier: RoleIdentifier{Name: "differential-scope-levels"},
						Site:       []Permission{deny(ResourceTemplate.Type, policy.WildcardSymbol)},
						User:       []Permission{allow(ResourceWorkspace.Type, policy.ActionRead)},
						ByOrgID: map[string]OrgPermissions{
							diffOrgA.String(): {
								Org:    []Permission{allow(ResourceWorkspace.Type, policy.ActionUpdate)},
								Member: []Permission{allow(ResourceWorkspace.Type, policy.ActionDelete)},
							},
							diffOrgB.String(): {
								Org: []Permission{deny(ResourceWorkspace.Type, policy.ActionDelete)},
								Member: []Permission{
									allow(ResourceWorkspace.Type, policy.ActionDelete),
									allow(ResourceWorkspace.Type, policy.ActionCreate),
								},
							},
							diffOrgC.String(): {
								Org: []Permission{allow(ResourceWorkspace.Type, policy.WildcardSymbol)},
							},
						},
					},
					AllowIDList: []AllowListElement{AllowListAll()},
				},
			},
		},
		{
			// The scope must also allow requests granted only by ACLs.
			name: "ScopeLimitsACL",
			subject: Subject{
				ID:     diffMe,
				Groups: []string{diffGroup},
				Roles:  Roles{membership(diffOrgA)},
				Scope: Scope{
					Role: Role{
						Identifier: RoleIdentifier{Name: "differential-scope-read"},
						Site:       []Permission{allow(ResourceWorkspace.Type, policy.ActionRead)},
					},
					AllowIDList: []AllowListElement{AllowListAll()},
				},
			},
		},
		{
			// A specific ID, plus the empty ID used for create.
			name: "ScopeAllowListIDs",
			subject: Subject{
				ID:    diffMe,
				Roles: Roles{siteAll},
				Scope: scopeSiteAll("differential-allow-ids", []AllowListElement{
					{Type: ResourceWorkspace.Type, ID: diffAllowedID.String()},
					{Type: ResourceWorkspace.Type, ID: ""},
				}),
			},
		},
		{
			name: "ScopeAllowListWildcardType",
			subject: Subject{
				ID:    diffMe,
				Roles: Roles{siteAll},
				Scope: scopeSiteAll("differential-allow-any-type", []AllowListElement{
					{Type: policy.WildcardSymbol, ID: diffAllowedID.String()},
				}),
			},
		},
		{
			name: "ScopeAllowListWildcardID",
			subject: Subject{
				ID:    diffMe,
				Roles: Roles{siteAll},
				Scope: scopeSiteAll("differential-allow-any-id", []AllowListElement{
					{Type: ResourceTemplate.Type, ID: policy.WildcardSymbol},
					{Type: ResourceWorkspace.Type, ID: diffOtherID.String()},
				}),
			},
		},
		{
			// An empty allow list puts nothing in scope.
			name: "ScopeAllowListEmpty",
			subject: Subject{
				ID:    diffMe,
				Roles: Roles{siteAll},
				Scope: scopeSiteAll("differential-allow-none", nil),
			},
		},
	}
}
