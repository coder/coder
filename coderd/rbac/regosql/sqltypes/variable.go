package sqltypes

import (
	"golang.org/x/xerrors"
)

// Variable identifies an object field referenced by an authorization
// condition. Field is one of "id", "org_owner", "owner", "acl_user_list", or
// "acl_group_list".
type Variable struct {
	Field string
	// Index selects an entry of an ACL mapping field. It is either a String
	// literal or a resolved variable Node, such as the org_owner column. It is
	// nil for non-ACL fields.
	Index Node
}

type VariableMatcher interface {
	ConvertVariable(v Variable) (Node, bool)
}

type VariableConverter struct {
	converters []VariableMatcher
}

func NewVariableConverter() *VariableConverter {
	return &VariableConverter{}
}

func (vc *VariableConverter) RegisterMatcher(m ...VariableMatcher) *VariableConverter {
	vc.converters = append(vc.converters, m...)
	// Returns the VariableConverter for easier instantiation
	return vc
}

func (vc *VariableConverter) ConvertVariable(v Variable) (Node, bool) {
	for _, c := range vc.converters {
		if n, ok := c.ConvertVariable(v); ok {
			return n, true
		}
	}
	return nil, false
}

var (
	_ VariableMatcher = astStringVar{}
	_ Node            = astStringVar{}
)

// astStringVar is any variable that represents a string.
type astStringVar struct {
	Field        string
	ColumnString string
}

func StringVarMatcher(sqlString string, field string) VariableMatcher {
	return astStringVar{Field: field, ColumnString: sqlString}
}

func (astStringVar) UseAs() Node { return AstString{} }

// ConvertVariable will return a new astStringVar Node if the given variable
// matches this astStringVar.
func (s astStringVar) ConvertVariable(v Variable) (Node, bool) {
	if v.Field == s.Field && v.Index == nil {
		return astStringVar{
			Field:        s.Field,
			ColumnString: s.ColumnString,
		}, true
	}

	return nil, false
}

func (s astStringVar) SQLString(_ *SQLGenerator) string {
	return s.ColumnString
}

func (s astStringVar) EqualsSQLString(cfg *SQLGenerator, not bool, other Node) (string, error) {
	switch other.UseAs().(type) {
	case AstString:
		return basicSQLEquality(cfg, not, s, other), nil
	default:
		return "", xerrors.Errorf("unsupported equality: %T %s %T", s, equalsOp(not), other)
	}
}
