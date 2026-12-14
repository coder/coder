ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'ai_model_config:*';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'ai_model_config:create';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'ai_model_config:read';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'ai_model_config:update';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'ai_model_config:delete';

-- Keeps custom org roles' access to org prices now that they are authorized on ai_model_config.
-- ai_model_price:update covered both setting and removing a price, so it maps to create, update and delete.
WITH action_map(old_action, new_action) AS (
    VALUES
        ('read', 'read'),
        ('update', 'create'),
        ('update', 'update'),
        ('update', 'delete'),
        ('*', '*')
)
UPDATE custom_roles
SET org_permissions = custom_roles.org_permissions || (
        SELECT COALESCE(jsonb_agg(DISTINCT jsonb_build_object(
            'negate', perm->'negate',
            'resource_type', 'ai_model_config',
            'action', action_map.new_action
        )), '[]'::jsonb)
        FROM jsonb_array_elements(custom_roles.org_permissions) AS perm
        JOIN action_map ON action_map.old_action = perm->>'action'
        WHERE perm->>'resource_type' = 'ai_model_price'
    ),
    updated_at = NOW()
WHERE organization_id IS NOT NULL
    AND org_permissions @> '[{"resource_type": "ai_model_price"}]'::jsonb;
