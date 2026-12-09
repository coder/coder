INSERT INTO database_migration_attempts (
    id, coder_version, initial_schema_version, target_schema_version,
    final_schema_version, started_at, finished_at, lock_wait_ms, applied,
    transaction_id, transaction_status, system_identifier
) VALUES (
    '65000000-0000-4000-8000-000000000001', 'v2.40.0', 650, 651,
    651, '2026-11-26 10:00:00+00', '2026-11-26 10:00:01+00', 0, 1,
    '811', 'committed', 7000000000000000001
);

INSERT INTO database_migration_versions (attempt_id, version, name, duration_ms)
VALUES ('65000000-0000-4000-8000-000000000001', 651, 'database_migration_attempts', 9);
