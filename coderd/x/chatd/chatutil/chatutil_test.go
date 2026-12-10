package chatutil_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chatutil"
)

func TestChatUtil(t *testing.T) {
	t.Parallel()

	s := func(v string) *string { return &v }
	require.Nil(t, chatutil.NormalizedStringPointer(nil))
	require.Nil(t, chatutil.NormalizedStringPointer(s("")))
	require.Nil(t, chatutil.NormalizedStringPointer(s(" \t\n ")))
	require.Equal(t, s("value"), chatutil.NormalizedStringPointer(s(" value ")))

	require.Equal(t, s("Medium"), chatutil.NormalizedEnumValue("medium", "Low", "Medium", "High"))
	require.Nil(t, chatutil.NormalizedEnumValue("maximum", "Low", "Medium", "High"))
}
