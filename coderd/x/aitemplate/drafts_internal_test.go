package aitemplate

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisionersdk"
)

func TestCheckJobTags(t *testing.T) {
	t.Parallel()

	actor := uuid.New()
	otherUser := uuid.New()

	t.Run("UserScopeGetsTheActorAsOwner", func(t *testing.T) {
		t.Parallel()
		active := map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeUser,
			provisionersdk.TagOwner: otherUser.String(),
			"region":                "eu",
		}
		tags := checkJobTags(actor, active)
		require.Equal(t, map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeUser,
			provisionersdk.TagOwner: actor.String(),
			"region":                "eu",
		}, tags)
		require.Equal(t, otherUser.String(), active[provisionersdk.TagOwner], "the active version's tags are not changed")
	})

	t.Run("OrganizationScopeHasNoOwner", func(t *testing.T) {
		t.Parallel()
		tags := checkJobTags(actor, map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			provisionersdk.TagOwner: "",
			"region":                "eu",
		})
		require.Equal(t, map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			provisionersdk.TagOwner: "",
			"region":                "eu",
		}, tags)
	})
}
