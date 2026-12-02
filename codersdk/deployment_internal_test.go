package codersdk

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAllowedSSHConfigOptionsListsEveryConstant(t *testing.T) {
	t.Parallel()

	file, err := parser.ParseFile(token.NewFileSet(), "deployment.go", nil, 0)
	require.NoError(t, err)
	var constants []AllowedSSHConfigOption
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if typ, ok := spec.Type.(*ast.Ident); !ok || typ.Name != "AllowedSSHConfigOption" {
			return true
		}
		for _, value := range spec.Values {
			lit, ok := value.(*ast.BasicLit)
			require.True(t, ok, "AllowedSSHConfigOption constants must be string literals")
			option, err := strconv.Unquote(lit.Value)
			require.NoError(t, err)
			require.Equal(t, strings.ToLower(option), option, "FilterSSHConfigOptions compares lowercase keys")
			constants = append(constants, AllowedSSHConfigOption(option))
		}
		return true
	})
	require.ElementsMatch(t, constants, allowedSSHConfigOptions)
}

func TestRemoveTrailingVersionInfo(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		Version                    string
		ExpectedAfterStrippingInfo string
	}{
		{
			Version:                    "v2.16.0+683a720",
			ExpectedAfterStrippingInfo: "v2.16.0",
		},
		{
			Version:                    "v2.16.0-devel+683a720",
			ExpectedAfterStrippingInfo: "v2.16.0",
		},
		{
			Version:                    "v2.16.0+683a720-devel",
			ExpectedAfterStrippingInfo: "v2.16.0",
		},
		// RC versions: preserve the -rc.X suffix, strip build metadata.
		{
			Version:                    "v2.32.0-rc.1+abc123",
			ExpectedAfterStrippingInfo: "v2.32.0-rc.1",
		},
		{
			Version:                    "v2.32.0-rc.0",
			ExpectedAfterStrippingInfo: "v2.32.0-rc.0",
		},
		{
			Version:                    "v2.32.0-rc.1+683a720-devel",
			ExpectedAfterStrippingInfo: "v2.32.0-rc.1",
		},
		// Bare devel suffix, no build metadata.
		{
			Version:                    "v2.32.0-devel",
			ExpectedAfterStrippingInfo: "v2.32.0",
		},
		// Plain release, identity case.
		{
			Version:                    "v2.16.0",
			ExpectedAfterStrippingInfo: "v2.16.0",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Version, func(t *testing.T) {
			t.Parallel()
			stripped := removeTrailingVersionInfo(tc.Version)
			require.Equal(t, tc.ExpectedAfterStrippingInfo, stripped)
		})
	}
}
