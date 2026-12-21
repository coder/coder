package regosql

import (
	"fmt"

	"github.com/lib/pq"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/rbac/regosql/sqltypes"
)

var (
	_ sqltypes.VariableMatcher = ACLMappingVar{}
	_ sqltypes.Node            = ACLMappingVar{}
)

// ACLMappingVar is a variable matcher that matches ACL map variables to their
// SQL storage. Usually the actual backing implementation is a pair of `jsonb`
// columns named `group_acl` and `user_acl`. Each column contains an object that
// looks like...
//
// ```json
//
//	{
//	  "<actor_id>": ["<action>", "<action>"]
//	}
//
// ```
type ACLMappingVar struct {
	// SelectSQL is used to `SELECT` the ACL mapping from the table for the
	// given resource. ie. if the full query might look like `SELECT group_acl
	// FROM things;` then you would want this to be `"group_acl"`.
	SelectSQL string
	// Used if the action list isn't directly in the ACL entry. For example, in
	// the `workspaces.group_acl` and `workspaces.user_acl` columns they're stored
	// under a `"permissions"` key.
	Subfield string

	// Field is the object field this mapping represents, ie. "acl_group_list".
	Field string

	// Instance fields
	GroupNode sqltypes.Node
}

func ACLMappingMatcher(selectSQL string, field string) ACLMappingVar {
	return ACLMappingVar{SelectSQL: selectSQL, Field: field}
}

func (g ACLMappingVar) UsingSubfield(subfield string) ACLMappingVar {
	g.Subfield = subfield
	return g
}

func (ACLMappingVar) UseAs() sqltypes.Node { return ACLMappingVar{} }

// ConvertVariable matches an indexed reference into the ACL mapping. The
// index is the key that maps the actor's id to the actions they are allowed
// to take, and must already be resolved to a String literal or a variable
// Node by the caller.
func (g ACLMappingVar) ConvertVariable(v sqltypes.Variable) (sqltypes.Node, bool) {
	if v.Field != g.Field || v.Index == nil {
		return nil, false
	}

	return ACLMappingVar{
		SelectSQL: g.SelectSQL,
		Subfield:  g.Subfield,
		Field:     g.Field,
		GroupNode: v.Index,
	}, true
}

func (g ACLMappingVar) SQLString(cfg *sqltypes.SQLGenerator) string {
	if g.Subfield != "" {
		// We can't use subsequent -> operators because the first one might return
		// NULL, which would result in an error like "column does not exist"' from
		// the second.
		return fmt.Sprintf("%s#>array[%s, %s]", g.SelectSQL, g.GroupNode.SQLString(cfg), pq.QuoteLiteral(g.Subfield))
	}
	return fmt.Sprintf("%s->%s", g.SelectSQL, g.GroupNode.SQLString(cfg))
}

func (g ACLMappingVar) ContainsSQL(cfg *sqltypes.SQLGenerator, other sqltypes.Node) (string, error) {
	switch other.UseAs().(type) {
	// Only supports containing other strings.
	case sqltypes.AstString:
		return fmt.Sprintf("%s ? %s", g.SQLString(cfg), other.SQLString(cfg)), nil
	default:
		return "", xerrors.Errorf("unsupported acl group contains %T", other)
	}
}
