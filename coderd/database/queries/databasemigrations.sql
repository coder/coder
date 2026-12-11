-- name: GetDatabaseMigrationAttempts :many
SELECT * FROM database_migration_attempts;

-- name: GetDatabaseMigrationVersions :many
SELECT * FROM database_migration_versions;

-- name: UpsertDatabaseMigrationAttempt :exec
-- Inserts the attempt, or updates it with the end of the attempt, and inserts
-- the durations of its migrations. It is one statement, so both tables are
-- saved or neither is.
WITH attempt AS (
	INSERT INTO database_migration_attempts (
		id, coder_version, initial_schema_version, target_schema_version,
		final_schema_version, started_at, finished_at, lock_wait_ms, applied,
		failed_version, failed_sqlstate, transaction_id, transaction_status,
		system_identifier
	)
	VALUES (
		@id, @coder_version, @initial_schema_version, @target_schema_version,
		@final_schema_version, @started_at, @finished_at, @lock_wait_ms, cardinality(@versions::bigint[]),
		@failed_version, @failed_sqlstate, (@transaction_id::text)::xid8, @transaction_status,
		(SELECT system_identifier FROM pg_control_system())
	)
	ON CONFLICT (id) DO UPDATE SET
		final_schema_version = EXCLUDED.final_schema_version,
		finished_at = EXCLUDED.finished_at,
		applied = EXCLUDED.applied,
		failed_version = EXCLUDED.failed_version,
		failed_sqlstate = EXCLUDED.failed_sqlstate,
		transaction_status = EXCLUDED.transaction_status
)
INSERT INTO database_migration_versions (attempt_id, version, name, duration_ms)
SELECT @id, unnest(@versions::bigint[]), unnest(@names::text[]), unnest(@durations_ms::bigint[]);

-- name: UpdateInterruptedDatabaseMigrationAttempts :exec
-- Sets transaction_status of attempts whose instance stopped before it saved
-- the end. It skips transactions that are still in progress.
UPDATE database_migration_attempts
SET transaction_status = pg_xact_status(transaction_id)
WHERE transaction_status IS NULL
	-- A transaction ID is only looked up on the server that ran the
	-- migration: on another server it belongs to an unrelated transaction,
	-- or is in the future, which pg_xact_status rejects.
	AND CASE WHEN system_identifier = (SELECT system_identifier FROM pg_control_system())
		THEN pg_xact_status(transaction_id) IN ('committed', 'aborted')
	END;
