import {
	displayNameValidator,
	iconValidator,
	maxCharacters,
	nameValidator,
} from "#/utils/formUtils";

// uuid.Parse also reads 32 hex digits with no dashes. A dashed UUID is longer
// than a name can be.
const undashedUUIDPattern = /^[0-9a-f]{32}$/i;

/** The longest description a foundation takes. */
export const foundationDescriptionMaxLength = 128;

/** Validation of the fields of a foundation's create and settings forms. */
export const foundationFieldsSchema = {
	name: nameValidator("Name").test(
		"not-uuid",
		"The name can't parse as a UUID.",
		(name = "") => !undashedUUIDPattern.test(name),
	),
	display_name: displayNameValidator("Display name"),
	description: maxCharacters("Description", foundationDescriptionMaxLength),
	icon: iconValidator,
};
