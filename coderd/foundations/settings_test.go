package foundations_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/foundations"
)

func TestCheckProvisionerTags(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		tags map[string]string
		// wantErr is the refusal. It is nil when the tags are accepted.
		wantErr error
	}{
		{name: "None", tags: nil},
		{name: "Empty", tags: map[string]string{}},
		{name: "OtherKeys", tags: map[string]string{"cluster": "a", "scoped": "b", "Owner": "c"}},
		{name: "Scope", tags: map[string]string{"cluster": "a", "scope": "organization"}, wantErr: foundations.ReservedTagsError{Keys: []string{"scope"}}},
		{name: "Owner", tags: map[string]string{"owner": ""}, wantErr: foundations.ReservedTagsError{Keys: []string{"owner"}}},
		{name: "Both", tags: map[string]string{"owner": "a", "scope": "user"}, wantErr: foundations.ReservedTagsError{Keys: []string{"scope", "owner"}}},
		{name: "NULInKey", tags: map[string]string{"clu\x00ster": "a"}, wantErr: foundations.NULCharacterError{Field: "provisioner_tags"}},
		{name: "NULInValue", tags: map[string]string{"cluster": "a", "region": "\x00"}, wantErr: foundations.NULCharacterError{Field: "provisioner_tags"}},
		{name: "EmptyKey", tags: map[string]string{"": "a", "cluster": "b"}, wantErr: foundations.EmptyTagError{}},
		{name: "EmptyValue", tags: map[string]string{"cluster": "a", "region": ""}, wantErr: foundations.EmptyTagError{Key: "region"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := foundations.CheckProvisionerTags(tc.tags)
			if tc.wantErr == nil {
				require.NoError(t, err)
				return
			}
			require.Equal(t, tc.wantErr, err)
		})
	}
}
