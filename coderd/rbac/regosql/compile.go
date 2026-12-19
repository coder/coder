package regosql

import (
	"github.com/coder/coder/v2/coderd/rbac/regosql/sqltypes"
)

// ConvertConfig is required to generate SQL from authorization conditions.
type ConvertConfig struct {
	// VariableConverter is called each time an object field is encountered.
	// This creates the SQL ast for the variable. Without this, the SQL
	// generator does not know how to convert object fields into SQL columns.
	VariableConverter sqltypes.VariableMatcher
}
