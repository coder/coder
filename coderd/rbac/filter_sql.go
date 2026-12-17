package rbac

import (
	"context"
	"errors"
	"slices"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/rbac/regosql"
	"github.com/coder/coder/v2/coderd/rbac/regosql/sqltypes"
	"github.com/coder/coder/v2/coderd/tracing"
)

// CompileToSQL groups organizations with identical grants so the number of
// predicates is independent of the subject's organization count.
func (p *preparedPolicy) CompileToSQL(ctx context.Context, cfg regosql.ConvertConfig) (string, error) {
	_, span := tracing.StartSpanWithName(ctx, "rbac.preparedPolicy.CompileToSQL")
	defer span.End()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !p.allIDs && len(p.ids) == 0 {
		return "false", nil
	}
	if p.all && p.allIDs {
		return "true", nil
	}
	b := filterBuilder{converter: cfg.VariableConverter}
	var terms []sqltypes.BooleanNode
	if !p.all {
		var role, owned, acl, ownedACL []string
		for id, g := range p.orgs {
			switch g.role {
			case everyone:
				role = append(role, id)
			case self:
				owned = append(owned, id)
			}
			switch g.acl {
			case everyone:
				acl = append(acl, id)
			case self:
				ownedACL = append(ownedACL, id)
			}
		}
		if len(role)+len(owned)+len(acl)+len(ownedACL) == 0 {
			return "false", nil
		}
		org := b.variable("org_owner", nil)
		var owner sqltypes.BooleanNode
		if len(owned)+len(ownedACL) > 0 {
			owner = sqltypes.Equality(false, b.variable("owner", nil), sqltypes.String(p.id))
		}
		if len(role) > 0 {
			terms = append(terms, inSet(org, role))
		}
		if len(owned) > 0 {
			terms = append(terms, sqltypes.And("", owner, inSet(org, owned)))
		}
		if len(acl)+len(ownedACL) > 0 {
			var eligible []sqltypes.BooleanNode
			if len(acl) > 0 {
				eligible = append(eligible, inSet(org, acl))
			}
			if len(ownedACL) > 0 {
				eligible = append(eligible, sqltypes.And("", owner, inSet(org, ownedACL)))
			}
			terms = append(terms, sqltypes.And("", sqltypes.Or("", eligible...), b.acl(p, org)))
		}
	}
	root := sqltypes.Or("", terms...)
	if !p.allIDs {
		ids := inSet(b.variable("id", nil), slices.Clone(p.ids))
		if p.all {
			root = ids
		} else {
			root = sqltypes.And("", ids, root)
		}
	}
	if b.err != nil {
		return "", b.err
	}
	gen := sqltypes.NewSQLGenerator()
	sql := sqltypes.BoolParenthesis(root).SQLString(gen)
	if err := errors.Join(gen.Errors()...); err != nil {
		return "", xerrors.Errorf("generate authorization filter: %w", err)
	}
	return sql, nil
}

// inSet takes ownership of values. Sort for deterministic SQL, and use
// equality for singletons so absent UUIDs map to IS NULL.
func inSet(column sqltypes.Node, values []string) sqltypes.BooleanNode {
	if len(values) == 1 {
		return sqltypes.Equality(false, column, sqltypes.String(values[0]))
	}
	slices.Sort(values)
	nodes := make([]sqltypes.Node, len(values))
	for i, value := range values {
		nodes[i] = sqltypes.String(value)
	}
	return sqltypes.MemberOf(column, sqltypes.ASTArray{Value: nodes})
}

type filterBuilder struct {
	converter sqltypes.VariableMatcher
	err       error
}

func (b *filterBuilder) variable(field string, index sqltypes.Node) sqltypes.Node {
	if b.converter != nil {
		if n, ok := b.converter.ConvertVariable(sqltypes.Variable{Field: field, Index: index}); ok {
			return n
		}
	}
	b.err = xerrors.Errorf("no SQL mapping for %q", field)
	return nil
}

func (b *filterBuilder) acl(p *preparedPolicy, org sqltypes.Node) sqltypes.BooleanNode {
	var terms []sqltypes.BooleanNode
	add := func(column sqltypes.Node) {
		terms = append(terms, sqltypes.MemberOf(sqltypes.String(string(p.action)), column), sqltypes.MemberOf(sqltypes.String(policy.WildcardSymbol), column))
	}
	add(b.variable("acl_user_list", sqltypes.String(p.id)))
	add(b.variable("acl_group_list", org))
	for _, group := range p.groups {
		add(b.variable("acl_group_list", sqltypes.String(group)))
	}
	return sqltypes.Or("", terms...)
}
