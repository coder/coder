package acl

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/codersdk"
)

// Role is the set of ACL role types Validate accepts.
type Role interface {
	codersdk.WorkspaceRole | codersdk.TemplateRole | codersdk.ChatRole | codersdk.ChatProjectRole | codersdk.MCPServerConfigRole | codersdk.OrganizationSkillRole
}

type UpdateValidator[R Role] interface {
	// Users should return a map from user UUIDs (as strings) to the role they
	// are being assigned. Additionally, it should return a string that will be
	// used as the field name for the ValidationErrors returned from Validate.
	Users() (map[string]R, string)
	// Groups should return a map from group UUIDs (as strings) to the role they
	// are being assigned. Additionally, it should return a string that will be
	// used as the field name for the ValidationErrors returned from Validate.
	Groups() (map[string]R, string)
	// ValidateRole should return an error that will be used in the
	// ValidationError if the role is invalid for the corresponding resource type.
	ValidateRole(role R) error
}

// ValidateUpdate validates v and returns its user and group roles keyed by
// canonical UUID strings (uuid.UUID.String()). Two spellings of the same ID
// within one map are reported as a validation error.
func ValidateUpdate[R Role](ctx context.Context, db database.Store, v UpdateValidator[R]) (userRoles, groupRoles map[string]R, validations []codersdk.ValidationError) {
	validations = Validate(ctx, db, v)
	users, usersField := v.Users()
	groups, groupsField := v.Groups()
	userRoles, dupErrs := CanonicalRoles(usersField, users)
	validations = append(validations, dupErrs...)
	groupRoles, dupErrs = CanonicalRoles(groupsField, groups)
	validations = append(validations, dupErrs...)
	return userRoles, groupRoles, validations
}

// CanonicalRoles rekeys roles by canonical UUID string, so noncanonical
// spellings hit the same keys RBAC reads. It reports a second spelling of an
// ID as a duplicate for field, because map order would otherwise decide which
// role wins. Keys that are not UUIDs are skipped, since Validate reports them.
func CanonicalRoles[R Role](field string, roles map[string]R) (map[string]R, []codersdk.ValidationError) {
	canonical := make(map[string]R, len(roles))
	var validErrs []codersdk.ValidationError
	for rawID, role := range roles {
		parsed, err := uuid.Parse(rawID)
		if err != nil {
			continue
		}
		id := parsed.String()
		if _, ok := canonical[id]; ok {
			validErrs = append(validErrs, codersdk.ValidationError{
				Field:  field,
				Detail: fmt.Sprintf("duplicate entries for ID %s", id),
			})
			continue
		}
		canonical[id] = role
	}
	return canonical, validErrs
}

// ApplyRoles applies roles to entries. A key in roles may use any spelling
// that uuid.Parse accepts; it is matched against and written to entries in
// canonical form (uuid.UUID.String()). For each updated ID, every stored
// spelling of that ID is removed, then a non-empty role writes a new entry and
// the empty role leaves the ID removed. Entries for other IDs are untouched.
//
// ApplyRoles returns an error and leaves entries unchanged if a key in roles
// is not a UUID or two keys name the same UUID.
func ApplyRoles[R Role, E any](entries map[string]E, roles map[string]R, entry func(R) E) error {
	if len(roles) == 0 {
		return nil
	}
	canonical := make(map[string]R, len(roles))
	for key, role := range roles {
		parsed, err := uuid.Parse(key)
		if err != nil {
			return xerrors.Errorf("ACL key %q is not a valid UUID: %w", key, err)
		}
		id := parsed.String()
		if _, ok := canonical[id]; ok {
			return xerrors.Errorf("duplicate ACL entries for ID %s", id)
		}
		canonical[id] = role
	}
	for key := range entries {
		parsed, err := uuid.Parse(key)
		if err != nil {
			continue
		}
		if _, updated := canonical[parsed.String()]; updated {
			delete(entries, key)
		}
	}
	for id, role := range canonical {
		if role != "" {
			entries[id] = entry(role)
		}
	}
	return nil
}

func Validate[R Role](
	ctx context.Context,
	db database.Store,
	v UpdateValidator[R],
) []codersdk.ValidationError {
	// nolint:gocritic // Validate requires full read access to users and groups
	ctx = dbauthz.AsSystemRestricted(ctx)
	var validErrs []codersdk.ValidationError

	groupRoles, groupsField := v.Groups()
	groupIDs := make([]uuid.UUID, 0, len(groupRoles))
	for idStr, role := range groupRoles {
		// Validate the provided role names
		if err := v.ValidateRole(role); err != nil {
			validErrs = append(validErrs, codersdk.ValidationError{
				Field:  groupsField,
				Detail: err.Error(),
			})
		}
		// Validate that the IDs are UUIDs
		id, err := uuid.Parse(idStr)
		if err != nil {
			validErrs = append(validErrs, codersdk.ValidationError{
				Field:  groupsField,
				Detail: fmt.Sprintf("%v is not a valid UUID.", idStr),
			})
			continue
		}
		// Don't check if the ID exists when setting the role to
		// WorkspaceRoleDeleted or TemplateRoleDeleted. They might've existing at
		// some point and got deleted. If we report that as an error here then they
		// can't be removed.
		if string(role) == "" {
			continue
		}
		groupIDs = append(groupIDs, id)
	}

	// Validate that the groups exist
	groupValidation, err := db.ValidateGroupIDs(ctx, groupIDs)
	if err != nil {
		validErrs = append(validErrs, codersdk.ValidationError{
			Field:  groupsField,
			Detail: fmt.Sprintf("failed to validate group IDs: %v", err.Error()),
		})
	}
	if !groupValidation.Ok {
		for _, id := range groupValidation.InvalidGroupIds {
			validErrs = append(validErrs, codersdk.ValidationError{
				Field:  groupsField,
				Detail: fmt.Sprintf("group with ID %v does not exist", id),
			})
		}
	}

	userRoles, usersField := v.Users()
	userIDs := make([]uuid.UUID, 0, len(userRoles))
	for idStr, role := range userRoles {
		// Validate the provided role names
		if err := v.ValidateRole(role); err != nil {
			validErrs = append(validErrs, codersdk.ValidationError{
				Field:  usersField,
				Detail: err.Error(),
			})
		}
		// Validate that the IDs are UUIDs
		id, err := uuid.Parse(idStr)
		if err != nil {
			validErrs = append(validErrs, codersdk.ValidationError{
				Field:  usersField,
				Detail: fmt.Sprintf("%v is not a valid UUID.", idStr),
			})
			continue
		}
		// Don't check if the ID exists when setting the role to
		// WorkspaceRoleDeleted or TemplateRoleDeleted. They might've existing at
		// some point and got deleted. If we report that as an error here then they
		// can't be removed.
		if string(role) == "" {
			continue
		}
		userIDs = append(userIDs, id)
	}

	// Validate that the groups exist
	userValidation, err := db.ValidateUserIDs(ctx, userIDs)
	if err != nil {
		validErrs = append(validErrs, codersdk.ValidationError{
			Field:  usersField,
			Detail: fmt.Sprintf("failed to validate user IDs: %v", err.Error()),
		})
	}
	if !userValidation.Ok {
		for _, id := range userValidation.InvalidUserIds {
			validErrs = append(validErrs, codersdk.ValidationError{
				Field:  usersField,
				Detail: fmt.Sprintf("user with ID %v does not exist", id),
			})
		}
	}

	return validErrs
}
