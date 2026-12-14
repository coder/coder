CREATE TABLE database_migration_attempts (
    id                     uuid        PRIMARY KEY,
    coder_version          text        NOT NULL,
    initial_schema_version bigint      NOT NULL,
    target_schema_version  bigint      NOT NULL,
    final_schema_version   bigint,
    started_at             timestamptz NOT NULL,
    finished_at            timestamptz,
    lock_wait_ms           bigint      NOT NULL DEFAULT 0,
    applied                integer     NOT NULL DEFAULT 0,
    failed_version         bigint,
    failed_sqlstate        text,
    transaction_id         xid8,
    transaction_status     text,
    system_identifier      bigint      NOT NULL
);

COMMENT ON TABLE database_migration_attempts IS 'One row per Coder start that applied database migrations. Written outside the migration transaction, so failed attempts are kept. An empty finished_at means the instance was stopped during the attempt.';
COMMENT ON COLUMN database_migration_attempts.initial_schema_version IS 'Schema version before the attempt, 0 on an empty database.';
COMMENT ON COLUMN database_migration_attempts.final_schema_version IS 'Schema version saved in PostgreSQL after the attempt. NULL when unknown.';
COMMENT ON COLUMN database_migration_attempts.transaction_id IS 'ID of the migration transaction, used to find out how an interrupted attempt ended.';
COMMENT ON COLUMN database_migration_attempts.system_identifier IS 'pg_control_system().system_identifier of the server that ran the migration. transaction_id is only looked up on that server.';
COMMENT ON COLUMN database_migration_attempts.transaction_status IS 'pg_xact_status of the migration transaction. NULL until known.';

CREATE TABLE database_migration_versions (
    attempt_id  uuid   NOT NULL REFERENCES database_migration_attempts (id) ON DELETE CASCADE,
    version     bigint NOT NULL,
    name        text   NOT NULL,
    duration_ms bigint NOT NULL,
    PRIMARY KEY (attempt_id, version)
);

COMMENT ON TABLE database_migration_versions IS 'Duration of each migration that a committed attempt applied.';
