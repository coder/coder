package foundation_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/foundation"
)

func TestParseStateHeader(t *testing.T) {
	t.Parallel()

	t.Run("Valid", func(t *testing.T) {
		t.Parallel()
		header, err := foundation.ParseStateHeader([]byte(`{
			"version": 4,
			"terraform_version": "1.9.0",
			"serial": 7,
			"lineage": "8f2c0d6e-1d4b-4e55-9a1e-0f5b3c2a7d10",
			"outputs": {},
			"resources": []
		}`))
		require.NoError(t, err)
		assert.Equal(t, foundation.StateHeader{
			Version: 4,
			Lineage: "8f2c0d6e-1d4b-4e55-9a1e-0f5b3c2a7d10",
			Serial:  7,
		}, header)
	})

	for name, state := range map[string]string{
		"NotJSON":       `terraform`,
		"Array":         `[]`,
		"Null":          `null`,
		"NoVersion":     `{"lineage": "abc"}`,
		"ZeroVersion":   `{"version": 0, "lineage": "abc"}`,
		"StringVersion": `{"version": "4", "lineage": "abc"}`,
		"NoLineage":     `{"version": 4}`,
		"EmptyLineage":  `{"version": 4, "lineage": ""}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := foundation.ParseStateHeader([]byte(state))
			require.Error(t, err)
			assert.True(t, foundation.IsStateError(err), "error should reject the state: %v", err)
		})
	}
}

func TestSameTemplateIDs(t *testing.T) {
	t.Parallel()

	a, b, c := uuid.New(), uuid.New(), uuid.New()
	assert.True(t, foundation.SameTemplateIDs(nil, []uuid.UUID{}))
	assert.True(t, foundation.SameTemplateIDs([]uuid.UUID{a, b}, []uuid.UUID{b, a}))
	assert.True(t, foundation.SameTemplateIDs([]uuid.UUID{a, a, b}, []uuid.UUID{b, a}))
	assert.False(t, foundation.SameTemplateIDs([]uuid.UUID{a, b}, []uuid.UUID{a, c}))
	assert.False(t, foundation.SameTemplateIDs([]uuid.UUID{a}, []uuid.UUID{a, b}))

	sorted := foundation.SortedTemplateIDs([]uuid.UUID{c, a, b, a})
	assert.Len(t, sorted, 3)
	assert.ElementsMatch(t, []uuid.UUID{a, b, c}, sorted)
	assert.Equal(t, sorted, foundation.SortedTemplateIDs([]uuid.UUID{b, c, a}), "order is stable")
	assert.NotNil(t, foundation.SortedTemplateIDs(nil))
}
