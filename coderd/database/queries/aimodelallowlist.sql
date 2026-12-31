-- name: GetAIModelByIDForUpdate :one
-- Returns one AI Governance model in any state and locks its row until the
-- transaction ends. Allowlist writes take this lock first, so concurrent
-- changes to one model's allowlist run one after the other, and the model
-- cannot be retired while its allowlist is being changed.
SELECT *
FROM ai_models
WHERE id = @id::uuid
FOR UPDATE;

-- name: GetAIModelAllowedGroups :many
-- Returns the groups on a model's allowlist, with when each was added.
SELECT
	ai_model_allowed_groups.created_at AS added_at,
	sqlc.embed(groups)
FROM ai_model_allowed_groups
JOIN groups ON groups.id = ai_model_allowed_groups.group_id
WHERE ai_model_allowed_groups.ai_model_id = @ai_model_id::uuid
ORDER BY groups.name ASC;

-- name: InsertAIModelAllowedGroups :exec
-- Adds groups to the allowlist of an active model. Groups already on it keep
-- their entry. The organization is taken from the model, so a group of another
-- organization fails the group foreign key. Nothing is inserted for a retired
-- or unknown model, and no error is returned, so callers that need to report
-- that must check the model with GetAIModelByIDForUpdate first.
INSERT INTO ai_model_allowed_groups (ai_model_id, group_id, organization_id)
SELECT ai_models.id, group_ids.group_id, ai_models.organization_id
FROM ai_models
CROSS JOIN unnest(@group_ids::uuid[]) AS group_ids(group_id)
WHERE ai_models.id = @ai_model_id::uuid
	AND ai_models.state = 'active'
ON CONFLICT (ai_model_id, group_id) DO NOTHING;

-- name: DeleteAIModelAllowedGroup :exec
-- Removes one group from a model's allowlist. Removing a group that is not on
-- it succeeds without a change.
DELETE FROM ai_model_allowed_groups
WHERE ai_model_id = @ai_model_id::uuid
	AND group_id = @group_id::uuid;

-- name: DeleteAIModelAllowedGroups :exec
-- Clears a model's allowlist.
DELETE FROM ai_model_allowed_groups
WHERE ai_model_id = @ai_model_id::uuid;

-- name: GetAIModelsAllowedForGroup :many
-- Returns the active models whose allowlist includes the group, on providers
-- that are not deleted, with when the group was added.
SELECT
	ai_model_allowed_groups.created_at AS added_at,
	sqlc.embed(ai_models),
	providers.name AS provider_name,
	providers.display_name AS provider_display_name
FROM ai_model_allowed_groups
JOIN ai_models ON ai_models.id = ai_model_allowed_groups.ai_model_id
JOIN ai_providers AS providers ON providers.id = ai_models.provider_id
WHERE ai_model_allowed_groups.group_id = @group_id::uuid
	AND ai_models.state = 'active'
	AND NOT providers.deleted
ORDER BY providers.name ASC, ai_models.model ASC, ai_models.id ASC;
