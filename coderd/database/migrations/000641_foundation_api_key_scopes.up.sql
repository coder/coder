-- API key scopes for the foundation RBAC resource.
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:*';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:apply';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:create';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:delete';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:read';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:update';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'foundation:use';
