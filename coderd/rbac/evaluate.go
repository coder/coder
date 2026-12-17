package rbac

import (
	"context"
	"maps"
	"slices"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/rbac/policy"
)

func (s Subject) expand() (authSubject, error) {
	if s.Roles == nil {
		return authSubject{}, xerrors.New("subject must have roles")
	}
	if s.Scope == nil {
		return authSubject{}, xerrors.New("subject must have a scope")
	}
	if s.cached != nil {
		return *s.cached, nil
	}
	roles, err := s.Roles.Expand()
	if err != nil {
		return authSubject{}, xerrors.Errorf("expand roles: %w", err)
	}
	scope, err := s.Scope.Expand()
	if err != nil {
		return authSubject{}, xerrors.Errorf("expand scope: %w", err)
	}
	return authSubject{ID: s.ID, Groups: s.Groups, Roles: roles, Scope: scope}, nil
}

// WithCachedASTValue snapshots the effective permissions of a static subject.
// A cached subject must not be reused for a different actor or scope.
func (s Subject) WithCachedASTValue() Subject {
	if s.cached != nil {
		return s
	}
	expanded, err := s.expand()
	if err != nil {
		return s
	}
	expanded.Groups = slices.Clone(expanded.Groups)
	expanded.Roles = slices.Clone(expanded.Roles)
	for i, r := range expanded.Roles {
		expanded.Roles[i] = cloneRole(r)
	}
	expanded.Scope.Role = cloneRole(expanded.Scope.Role)
	expanded.Scope.AllowIDList = slices.Clone(expanded.Scope.AllowIDList)
	s.cached = &expanded
	return s
}

func cloneRole(r Role) Role {
	r.Site = slices.Clone(r.Site)
	r.User = slices.Clone(r.User)
	r.ByOrgID = maps.Clone(r.ByOrgID)
	for id, p := range r.ByOrgID {
		r.ByOrgID[id] = OrgPermissions{Org: slices.Clone(p.Org), Member: slices.Clone(p.Member)}
	}
	return r
}

type vote int8

const (
	deny    vote = -1
	abstain vote = 0
	allow   vote = 1
)

type request struct {
	resource string
	action   policy.Action
}

// A matching negative permission wins within its level, regardless of role order.
func (q request) collect(v vote, perms []Permission) vote {
	if v == deny {
		return deny
	}
	for _, p := range perms {
		if p.ResourceType != q.resource && p.ResourceType != policy.WildcardSymbol {
			continue
		}
		if p.Action != q.action && p.Action != policy.WildcardSymbol {
			continue
		}
		if p.Negate {
			return deny
		}
		v = allow
	}
	return v
}

type orgVotes struct{ org, member vote }

func (q request) collectOrg(v orgVotes, p OrgPermissions) orgVotes {
	return orgVotes{q.collect(v.org, p.Org), q.collect(v.member, p.Member)}
}

type votes struct {
	site, user vote
	orgVotes
}

// The only ownership predicates left after voting are all, self and none.
// They are nested, so min intersects a permission with the token's scope.
type access uint8

const (
	none access = iota
	self
	everyone
)

type ownership struct {
	orgless bool
	member  bool
	hasID   bool
}

func (v votes) access(o ownership) access {
	if v.site == allow {
		return everyone
	}
	if v.site == deny {
		return none
	}
	if v.org == allow {
		return everyone
	}
	if (o.orgless && v.user == allow) || (o.hasID && v.org != deny && v.member == allow) {
		return self
	}
	return none
}

type grant struct{ role, acl access }

func resolve(roles, scope votes, o ownership) grant {
	limit := scope.access(o)
	g := grant{role: min(roles.access(o), limit)}
	// ACLs are an independent source of permission, even after a role denial.
	if o.member && g.role < limit {
		g.acl = limit
	}
	return g
}

// A prepared policy contains only object-dependent tests. SQL and in-memory
// filtering consume the same grants; neither recomputes permission precedence.
type preparedPolicy struct {
	subject Subject // diagnostic context only
	request
	id     string
	groups []string
	allIDs bool
	ids    []string
	all    bool
	orgs   map[string]grant
	single grant // direct authorization, including AnyOrgOwner
}

// evaluate aggregates each role once. For a known object we need only one
// map lookup per role, not votes for every organization the subject belongs to.
func evaluate(ctx context.Context, subject Subject, action policy.Action, resource string, object *Object) (preparedPolicy, error) {
	if err := ctx.Err(); err != nil {
		return preparedPolicy{}, err
	}
	s, err := subject.expand()
	if err != nil {
		return preparedPolicy{}, err
	}
	q := request{resource, action}
	p := preparedPolicy{subject: subject, request: q, id: s.ID, groups: s.Groups}
	for _, entry := range s.Scope.AllowIDList {
		if entry.Type != resource && entry.Type != policy.WildcardSymbol {
			continue
		}
		if entry.ID == policy.WildcardSymbol {
			p.allIDs = true
			break
		}
		p.ids = append(p.ids, entry.ID)
	}
	if !p.allIDs && len(p.ids) == 0 {
		return p, nil
	}
	scope := votes{site: q.collect(abstain, s.Scope.Site)}
	if scope.site == deny {
		return p, nil
	}
	var roles votes
	for _, r := range s.Roles {
		roles.site = q.collect(roles.site, r.Site)
	}
	if roles.site == allow && scope.site == allow {
		p.all = true
		return p, nil
	}
	if object == nil || (object.OrgID == "" && !object.AnyOrgOwner) {
		for _, r := range s.Roles {
			roles.user = q.collect(roles.user, r.User)
		}
		scope.user = q.collect(abstain, s.Scope.User)
	}
	if object != nil && !object.AnyOrgOwner {
		member := false
		for _, r := range s.Roles {
			if perms, ok := r.ByOrgID[object.OrgID]; ok {
				member = true
				roles.orgVotes = q.collectOrg(roles.orgVotes, perms)
			}
		}
		if member {
			scope.orgVotes = q.collectOrg(orgVotes{}, s.Scope.ByOrgID[object.OrgID])
		}
		p.single = resolve(roles, scope, ownership{
			orgless: object.OrgID == "", member: member && object.OrgID != "", hasID: s.ID != "",
		})
		return p, nil
	}
	// Membership comes solely from roles, including entries with no permissions.
	byOrg := make(map[string]orgVotes)
	for _, r := range s.Roles {
		for id, perms := range r.ByOrgID {
			byOrg[id] = q.collectOrg(byOrg[id], perms)
		}
	}
	if object != nil {
		// AnyOrgOwner takes independent maxima, not the union of per-org grants.
		// An abstention in one organization can outweigh a denial in another.
		roles.orgVotes = orgVotes{deny, deny}
		scope.orgVotes = orgVotes{deny, deny}
		for id, v := range byOrg {
			roles.orgVotes = roles.max(v)
			scope.orgVotes = scope.max(q.collectOrg(orgVotes{}, s.Scope.ByOrgID[id]))
		}
		p.single = resolve(roles, scope, ownership{member: len(byOrg) > 0, hasID: s.ID != ""})
		return p, nil
	}
	p.groups = slices.Clone(s.Groups)
	p.orgs = make(map[string]grant, len(byOrg)+1)
	p.orgs[""] = resolve(roles, scope, ownership{orgless: true, hasID: s.ID != ""})
	for id, v := range byOrg {
		roles.orgVotes = v
		scope.orgVotes = q.collectOrg(orgVotes{}, s.Scope.ByOrgID[id])
		p.orgs[id] = resolve(roles, scope, ownership{orgless: id == "", member: id != "", hasID: s.ID != ""})
	}
	return p, nil
}

func (v orgVotes) max(other orgVotes) orgVotes {
	return orgVotes{max(v.org, other.org), max(v.member, other.member)}
}

func (p *preparedPolicy) allows(o Object) bool {
	if !p.allIDs && !slices.Contains(p.ids, o.ID) {
		return false
	}
	if p.all {
		return true
	}
	g := p.single
	if p.orgs != nil {
		g = p.orgs[o.OrgID]
	}
	required := everyone
	if o.Owner == p.id {
		required = self
	}
	if g.role >= required {
		return true
	}
	if g.acl < required {
		return false
	}
	matches := func(actions []policy.Action) bool {
		return slices.Contains(actions, p.action) || slices.Contains(actions, policy.WildcardSymbol)
	}
	if matches(o.ACLUserList[p.id]) || matches(o.ACLGroupList[o.OrgID]) {
		return true
	}
	for _, group := range p.groups {
		if matches(o.ACLGroupList[group]) {
			return true
		}
	}
	return false
}

var errDisallowed = xerrors.New("policy disallows request")

func (p *preparedPolicy) Authorize(ctx context.Context, o Object) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !p.allows(o) {
		return ForbiddenWithInternal(errDisallowed, p.subject, p.action, o)
	}
	return nil
}
