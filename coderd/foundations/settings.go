package foundations

import (
	"maps"
	"slices"
	"strings"

	"github.com/coder/coder/v2/provisionersdk"
)

// CheckTexts refuses, with a NULCharacterError that names the field, a
// display name, a description or an icon of a foundation that holds a NUL
// character.
func CheckTexts(displayName, description, icon string) error {
	for _, text := range []struct {
		field string
		value string
	}{
		{field: "display_name", value: displayName},
		{field: "description", value: description},
		{field: "icon", value: icon},
	} {
		if holdsNUL(text.value) {
			return NULCharacterError{Field: text.field}
		}
	}
	return nil
}

// CheckVersionMessage refuses, with a NULCharacterError that names the
// field, a message of a version that holds a NUL character.
func CheckVersionMessage(message string) error {
	if holdsNUL(message) {
		return NULCharacterError{Field: "message"}
	}
	return nil
}

// CheckProvisionerTags refuses provisioner tags of a foundation. It refuses
// with:
//   - ReservedTagsError when the tags hold the scope key or the owner key.
//   - NULCharacterError when a key or a value holds a NUL character.
//   - EmptyTagError when a key or a value is empty.
//
// The tags are checked in the order of their keys.
func CheckProvisionerTags(tags map[string]string) error {
	var keys []string
	for _, key := range []string{provisionersdk.TagScope, provisionersdk.TagOwner} {
		if _, ok := tags[key]; ok {
			keys = append(keys, key)
		}
	}
	if len(keys) > 0 {
		return ReservedTagsError{Keys: keys}
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		value := tags[key]
		if holdsNUL(key) || holdsNUL(value) {
			return NULCharacterError{Field: "provisioner_tags"}
		}
		if key == "" || value == "" {
			return EmptyTagError{Key: key}
		}
	}
	return nil
}

func holdsNUL(s string) bool {
	return strings.ContainsRune(s, 0)
}
