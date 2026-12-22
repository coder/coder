-- API key scopes for the database_migration_attempt RBAC resource.
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'database_migration_attempt:*';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'database_migration_attempt:read';
ALTER TYPE api_key_scope ADD VALUE IF NOT EXISTS 'database_migration_attempt:update';
