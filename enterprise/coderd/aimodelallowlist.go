package coderd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// errAIModelAllowlistNotFound means the model is not an active model of the
// organization, or the group cannot be found.
var errAIModelAllowlistNotFound = xerrors.New("ai model allowlist not found")

// aiModelAllowlistValidationError reports groups that cannot be put on an
// allowlist. Some problems, such as a group in another organization, are only
// found inside the transaction.
type aiModelAllowlistValidationError struct {
	validations []codersdk.ValidationError
}

func (*aiModelAllowlistValidationError) Error() string {
	return "invalid ai model allowlist"
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Get AI Governance model allowlist
// @Description Returns the groups whose members may use the model. An empty allowlist means only users with the unrestricted organization role can use the model. A retired model keeps its allowlist.
// @ID get-organization-ai-model-allowlist
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param aimodel path string true "AI Governance model ID" format(uuid)
// @Success 200 {object} codersdk.AIModelAllowlist
// @Router /api/experimental/organizations/{organization}/ai/models/{aimodel}/allowlist [get]
// @x-apidocgen {"skip": true}
func (api *API) organizationAIModelAllowlist(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	if !api.Authorize(r, policy.ActionRead, rbac.ResourceAIModelConfig.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}
	id, ok := httpmw.ParseUUIDParam(rw, r, "aimodel")
	if !ok {
		return
	}

	model, err := api.Database.GetAIModelByID(ctx, id)
	if httpapi.Is404Error(err) || (err == nil && model.OrganizationID != org.ID) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "failed to get ai model", slog.F("ai_model_id", id), slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	allowlist, err := aiModelAllowlist(ctx, api.Database, model)
	if err != nil {
		api.Logger.Error(ctx, "failed to get ai model allowlist", slog.F("ai_model_id", id), slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, allowlist)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Replace AI Governance model allowlist
// @Description Replaces the allowlist of an active model. An empty list clears it. Groups that stay on the allowlist keep the time they were added.
// @ID update-organization-ai-model-allowlist
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param aimodel path string true "AI Governance model ID" format(uuid)
// @Param request body codersdk.UpdateAIModelAllowlistRequest true "Allowlist"
// @Success 200 {object} codersdk.AIModelAllowlist
// @Router /api/experimental/organizations/{organization}/ai/models/{aimodel}/allowlist [put]
// @x-apidocgen {"skip": true}
func (api *API) putOrganizationAIModelAllowlist(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org, id, ok := api.authorizeAIModelUpdate(rw, r)
	if !ok {
		return
	}
	var req codersdk.UpdateAIModelAllowlistRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if validations := validateAIModelAllowlistGroupIDs(req.GroupIDs); len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid allowlist.",
			Validations: validations,
		})
		return
	}

	var allowlist codersdk.AIModelAllowlist
	err := api.Database.InTx(func(tx database.Store) error {
		model, err := lockActiveAIModel(ctx, tx, org.ID, id)
		if err != nil {
			return err
		}
		if validations, err := validateAIModelAllowlistGroups(ctx, tx, org.ID, req.GroupIDs); err != nil {
			return err
		} else if len(validations) > 0 {
			return &aiModelAllowlistValidationError{validations: validations}
		}

		// Only the groups that leave the allowlist are removed, so the
		// groups that stay keep the time they were added.
		current, err := tx.GetAIModelAllowedGroups(ctx, model.ID)
		if err != nil {
			return xerrors.Errorf("get ai model allowed groups: %w", err)
		}
		wanted := make(map[uuid.UUID]struct{}, len(req.GroupIDs))
		for _, groupID := range req.GroupIDs {
			wanted[groupID] = struct{}{}
		}
		for _, row := range current {
			if _, ok := wanted[row.Group.ID]; ok {
				continue
			}
			if err := tx.DeleteAIModelAllowedGroup(ctx, database.DeleteAIModelAllowedGroupParams{
				AIModelID: model.ID,
				GroupID:   row.Group.ID,
			}); err != nil {
				return xerrors.Errorf("delete ai model allowed group: %w", err)
			}
		}
		if len(req.GroupIDs) > 0 {
			if err := tx.InsertAIModelAllowedGroups(ctx, database.InsertAIModelAllowedGroupsParams{
				AIModelID: model.ID,
				GroupIds:  req.GroupIDs,
			}); err != nil {
				return xerrors.Errorf("insert ai model allowed groups: %w", err)
			}
		}
		allowlist, err = aiModelAllowlist(ctx, tx, model)
		return err
	}, nil)
	if err != nil {
		api.writeAIModelAllowlistError(ctx, rw, id, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, allowlist)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Add group to AI Governance model allowlist
// @Description Adds a group of the organization to the allowlist of an active model. Adding a group that is already on the allowlist succeeds without a change.
// @ID add-group-to-organization-ai-model-allowlist
// @Security CoderSessionToken
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param aimodel path string true "AI Governance model ID" format(uuid)
// @Param group path string true "Group ID" format(uuid)
// @Success 204
// @Router /api/experimental/organizations/{organization}/ai/models/{aimodel}/allowlist/groups/{group} [put]
// @x-apidocgen {"skip": true}
func (api *API) putOrganizationAIModelAllowlistGroup(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org, id, ok := api.authorizeAIModelUpdate(rw, r)
	if !ok {
		return
	}
	groupID, ok := httpmw.ParseUUIDParam(rw, r, "group")
	if !ok {
		return
	}

	err := api.Database.InTx(func(tx database.Store) error {
		model, err := lockActiveAIModel(ctx, tx, org.ID, id)
		if err != nil {
			return err
		}
		group, err := tx.GetGroupByID(ctx, groupID)
		if httpapi.Is404Error(err) {
			return errAIModelAllowlistNotFound
		}
		if err != nil {
			return xerrors.Errorf("get group: %w", err)
		}
		if group.OrganizationID != org.ID {
			return &aiModelAllowlistValidationError{validations: []codersdk.ValidationError{{
				Field:  "group",
				Detail: "The group is not in this organization.",
			}}}
		}
		if err := tx.InsertAIModelAllowedGroups(ctx, database.InsertAIModelAllowedGroupsParams{
			AIModelID: model.ID,
			GroupIds:  []uuid.UUID{group.ID},
		}); err != nil {
			return xerrors.Errorf("insert ai model allowed group: %w", err)
		}
		return nil
	}, nil)
	if err != nil {
		api.writeAIModelAllowlistError(ctx, rw, id, err)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Remove group from AI Governance model allowlist
// @Description Removes a group from the allowlist of an active model. Removing a group that is not on the allowlist succeeds without a change.
// @ID remove-group-from-organization-ai-model-allowlist
// @Security CoderSessionToken
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param aimodel path string true "AI Governance model ID" format(uuid)
// @Param group path string true "Group ID" format(uuid)
// @Success 204
// @Router /api/experimental/organizations/{organization}/ai/models/{aimodel}/allowlist/groups/{group} [delete]
// @x-apidocgen {"skip": true}
func (api *API) deleteOrganizationAIModelAllowlistGroup(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org, id, ok := api.authorizeAIModelUpdate(rw, r)
	if !ok {
		return
	}
	groupID, ok := httpmw.ParseUUIDParam(rw, r, "group")
	if !ok {
		return
	}

	err := api.Database.InTx(func(tx database.Store) error {
		model, err := lockActiveAIModel(ctx, tx, org.ID, id)
		if err != nil {
			return err
		}
		if err := tx.DeleteAIModelAllowedGroup(ctx, database.DeleteAIModelAllowedGroupParams{
			AIModelID: model.ID,
			GroupID:   groupID,
		}); err != nil {
			return xerrors.Errorf("delete ai model allowed group: %w", err)
		}
		return nil
	}, nil)
	if err != nil {
		api.writeAIModelAllowlistError(ctx, rw, id, err)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary List AI Governance models allowed for a group
// @Description Returns the active models whose allowlist includes the group, on providers that are not deleted.
// @ID list-ai-models-allowed-for-group
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param groupName path string true "Group name"
// @Success 200 {array} codersdk.AIGroupAllowedModel
// @Router /api/experimental/organizations/{organization}/groups/{groupName}/ai/models [get]
// @x-apidocgen {"skip": true}
func (api *API) groupAIModels(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	group := httpmw.GroupParam(r)
	if !api.Authorize(r, policy.ActionRead, rbac.ResourceAIModelConfig.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	rows, err := api.Database.GetAIModelsAllowedForGroup(ctx, group.ID)
	if err != nil {
		api.Logger.Error(ctx, "failed to get ai models allowed for group", slog.F("group_id", group.ID), slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	models := make([]codersdk.AIGroupAllowedModel, 0, len(rows))
	for _, row := range rows {
		models = append(models, codersdk.AIGroupAllowedModel{
			AIModelID:    row.AIModel.ID,
			ProviderID:   row.AIModel.ProviderID,
			ProviderName: row.ProviderName,
			Model:        row.AIModel.Model,
			AddedAt:      row.AddedAt,
		})
	}
	httpapi.Write(ctx, rw, http.StatusOK, models)
}

// lockActiveAIModel locks the model row for an allowlist change, and returns
// errAIModelAllowlistNotFound unless it is an active model of the
// organization. A model the caller cannot read is reported as not found.
func lockActiveAIModel(ctx context.Context, tx database.Store, organizationID, id uuid.UUID) (database.AIModel, error) {
	model, err := tx.GetAIModelByIDForUpdate(ctx, id)
	if httpapi.Is404Error(err) {
		return database.AIModel{}, errAIModelAllowlistNotFound
	}
	if err != nil {
		return database.AIModel{}, xerrors.Errorf("lock ai model: %w", err)
	}
	if model.OrganizationID != organizationID || model.State != string(codersdk.AIModelStateActive) {
		return database.AIModel{}, errAIModelAllowlistNotFound
	}
	return model, nil
}

// validateAIModelAllowlistGroupIDs rejects a group listed more than once.
func validateAIModelAllowlistGroupIDs(groupIDs []uuid.UUID) []codersdk.ValidationError {
	var validations []codersdk.ValidationError
	seen := make(map[uuid.UUID]struct{}, len(groupIDs))
	for i, groupID := range groupIDs {
		if _, ok := seen[groupID]; ok {
			validations = append(validations, codersdk.ValidationError{
				Field:  fmt.Sprintf("group_ids[%d]", i),
				Detail: "The group is listed more than once.",
			})
			continue
		}
		seen[groupID] = struct{}{}
	}
	return validations
}

// validateAIModelAllowlistGroups checks that every group exists in the
// organization. Groups the caller cannot read are reported as not found.
func validateAIModelAllowlistGroups(ctx context.Context, tx database.Store, organizationID uuid.UUID, groupIDs []uuid.UUID) ([]codersdk.ValidationError, error) {
	if len(groupIDs) == 0 {
		return nil, nil
	}
	groups, err := tx.GetGroups(ctx, database.GetGroupsParams{GroupIds: groupIDs})
	if err != nil {
		return nil, xerrors.Errorf("get groups: %w", err)
	}
	orgByGroup := make(map[uuid.UUID]uuid.UUID, len(groups))
	for _, row := range groups {
		orgByGroup[row.Group.ID] = row.Group.OrganizationID
	}
	var validations []codersdk.ValidationError
	for i, groupID := range groupIDs {
		groupOrg, ok := orgByGroup[groupID]
		switch {
		case !ok:
			validations = append(validations, codersdk.ValidationError{
				Field:  fmt.Sprintf("group_ids[%d]", i),
				Detail: "The group was not found.",
			})
		case groupOrg != organizationID:
			validations = append(validations, codersdk.ValidationError{
				Field:  fmt.Sprintf("group_ids[%d]", i),
				Detail: "The group is not in this organization.",
			})
		}
	}
	return validations, nil
}

// aiModelAllowlist reads a model's allowlist. The groups are shown to anyone
// who can read the model, as group ACLs are.
func aiModelAllowlist(ctx context.Context, db database.Store, model database.AIModel) (codersdk.AIModelAllowlist, error) {
	rows, err := db.GetAIModelAllowedGroups(ctx, model.ID)
	if err != nil {
		return codersdk.AIModelAllowlist{}, xerrors.Errorf("get ai model allowed groups: %w", err)
	}
	groups := make([]codersdk.AIModelAllowlistGroup, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, codersdk.AIModelAllowlistGroup{
			ID:          row.Group.ID,
			Name:        row.Group.Name,
			DisplayName: row.Group.DisplayName,
			AvatarURL:   row.Group.AvatarURL,
			AddedAt:     row.AddedAt,
		})
	}
	return codersdk.AIModelAllowlist{
		AIModelID:      model.ID,
		OrganizationID: model.OrganizationID,
		Groups:         groups,
	}, nil
}

func (api *API) writeAIModelAllowlistError(ctx context.Context, rw http.ResponseWriter, id uuid.UUID, err error) {
	var validationErr *aiModelAllowlistValidationError
	switch {
	case errors.As(err, &validationErr):
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid allowlist.",
			Validations: validationErr.validations,
		})
	case errors.Is(err, errAIModelAllowlistNotFound), errors.Is(err, sql.ErrNoRows):
		httpapi.ResourceNotFound(rw)
	case database.IsForeignKeyViolation(err, database.ForeignKeyAIModelAllowedGroupsGroupIDOrganizationID):
		// A group was deleted after it was checked.
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid allowlist.",
			Detail:  "A group was deleted while the allowlist was being saved.",
		})
	case dbauthz.IsNotAuthorizedError(err):
		httpapi.Forbidden(rw)
	default:
		api.Logger.Error(ctx, "failed to change ai model allowlist", slog.F("ai_model_id", id), slog.Error(err))
		httpapi.InternalServerError(rw, err)
	}
}
