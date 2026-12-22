package acl_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/rbac/acl"
	"github.com/coder/coder/v2/codersdk"
)

func roleEntry(role codersdk.WorkspaceRole) string {
	return string(role)
}

// uuidSpellings returns spellings of id that uuid.Parse accepts but that
// differ from its canonical form.
func uuidSpellings(id uuid.UUID) map[string]string {
	s := id.String()
	return map[string]string{
		"Uppercase": strings.ToUpper(s),
		"Braced":    "{" + s + "}",
		"URN":       "urn:uuid:" + s,
		"NoDashes":  strings.ReplaceAll(s, "-", ""),
	}
}

func TestApplyRoles(t *testing.T) {
	t.Parallel()

	t.Run("NoncanonicalKeyRevokesStoredGrant", func(t *testing.T) {
		t.Parallel()
		id := uuid.New()
		other := uuid.NewString()
		for name, key := range uuidSpellings(id) {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				entries := map[string]string{
					id.String(): string(codersdk.WorkspaceRoleUse),
					other:       string(codersdk.WorkspaceRoleUse),
				}
				err := acl.ApplyRoles(entries, map[string]codersdk.WorkspaceRole{
					key: codersdk.WorkspaceRoleDeleted,
				}, roleEntry)
				require.NoError(t, err)
				require.Equal(t, map[string]string{
					other: string(codersdk.WorkspaceRoleUse),
				}, entries)
			})
		}
	})

	t.Run("NoncanonicalKeyReplacesStoredGrant", func(t *testing.T) {
		t.Parallel()
		id := uuid.New()
		other := uuid.NewString()
		for name, key := range uuidSpellings(id) {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				entries := map[string]string{
					id.String(): string(codersdk.WorkspaceRoleUse),
					other:       string(codersdk.WorkspaceRoleUse),
				}
				err := acl.ApplyRoles(entries, map[string]codersdk.WorkspaceRole{
					key: codersdk.WorkspaceRoleAdmin,
				}, roleEntry)
				require.NoError(t, err)
				// One entry for the ID, under the canonical key.
				require.Equal(t, map[string]string{
					id.String(): string(codersdk.WorkspaceRoleAdmin),
					other:       string(codersdk.WorkspaceRoleUse),
				}, entries)
			})
		}
	})

	t.Run("RemovesStoredNoncanonicalSpellings", func(t *testing.T) {
		t.Parallel()
		id := uuid.New()
		entries := map[string]string{}
		for _, key := range uuidSpellings(id) {
			entries[key] = string(codersdk.WorkspaceRoleUse)
		}
		entries["not-a-uuid"] = string(codersdk.WorkspaceRoleUse)

		err := acl.ApplyRoles(entries, map[string]codersdk.WorkspaceRole{
			id.String(): codersdk.WorkspaceRoleAdmin,
		}, roleEntry)
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			id.String():  string(codersdk.WorkspaceRoleAdmin),
			"not-a-uuid": string(codersdk.WorkspaceRoleUse),
		}, entries)
	})

	t.Run("InvalidKey", func(t *testing.T) {
		t.Parallel()
		id := uuid.NewString()
		entries := map[string]string{id: string(codersdk.WorkspaceRoleUse)}
		err := acl.ApplyRoles(entries, map[string]codersdk.WorkspaceRole{
			id:           codersdk.WorkspaceRoleDeleted,
			"not-a-uuid": codersdk.WorkspaceRoleAdmin,
		}, roleEntry)
		require.ErrorContains(t, err, "not a valid UUID")
		// Nothing was applied.
		require.Equal(t, map[string]string{id: string(codersdk.WorkspaceRoleUse)}, entries)
	})

	t.Run("DuplicateSpellings", func(t *testing.T) {
		t.Parallel()
		id := uuid.New()
		entries := map[string]string{id.String(): string(codersdk.WorkspaceRoleUse)}
		err := acl.ApplyRoles(entries, map[string]codersdk.WorkspaceRole{
			id.String():                  codersdk.WorkspaceRoleDeleted,
			strings.ToUpper(id.String()): codersdk.WorkspaceRoleAdmin,
		}, roleEntry)
		require.ErrorContains(t, err, "duplicate")
		require.Equal(t, map[string]string{id.String(): string(codersdk.WorkspaceRoleUse)}, entries)
	})

	t.Run("NoRoles", func(t *testing.T) {
		t.Parallel()
		entries := map[string]string{"not-a-uuid": "x"}
		require.NoError(t, acl.ApplyRoles(entries, map[string]codersdk.WorkspaceRole{}, roleEntry))
		require.Equal(t, map[string]string{"not-a-uuid": "x"}, entries)
	})
}

func TestCanonicalRoles(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	other := uuid.New()
	roles, errs := acl.CanonicalRoles("user_roles", map[string]codersdk.WorkspaceRole{
		"urn:uuid:" + id.String():       codersdk.WorkspaceRoleAdmin,
		strings.ToUpper(other.String()): codersdk.WorkspaceRoleDeleted,
		"not-a-uuid":                    codersdk.WorkspaceRoleUse,
	})
	require.Empty(t, errs)
	require.Equal(t, map[string]codersdk.WorkspaceRole{
		id.String():    codersdk.WorkspaceRoleAdmin,
		other.String(): codersdk.WorkspaceRoleDeleted,
	}, roles)

	_, errs = acl.CanonicalRoles("user_roles", map[string]codersdk.WorkspaceRole{
		id.String():             codersdk.WorkspaceRoleUse,
		"{" + id.String() + "}": codersdk.WorkspaceRoleAdmin,
	})
	require.Len(t, errs, 1)
	require.Equal(t, "user_roles", errs[0].Field)
	require.Contains(t, errs[0].Detail, "duplicate entries for ID "+id.String())
}
