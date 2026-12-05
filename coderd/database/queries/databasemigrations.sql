-- name: GetDatabaseMigrationAttempts :many
SELECT * FROM database_migration_attempts;

-- name: GetDatabaseMigrationVersions :many
SELECT * FROM database_migration_versions;
