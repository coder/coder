-- name: GetReplicasUpdatedAfter :many
SELECT * FROM replicas WHERE updated_at > $1 AND stopped_at IS NULL;

-- name: GetReplicaByID :one
SELECT * FROM replicas WHERE id = $1;

-- name: InsertReplica :one
INSERT INTO replicas (
    id,
    created_at,
    started_at,
    updated_at,
    hostname,
    region_id,
    relay_address,
    version,
    database_latency,
	"primary",
    cluster_host,
    nats_port
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING *;

-- name: UpdateReplica :one
UPDATE replicas SET
    updated_at = $2,
    started_at = $3,
    stopped_at = $4,
    relay_address = $5,
    region_id = $6,
    hostname = $7,
    version = $8,
    error = $9,
    database_latency = $10,
	"primary" = $11,
    cluster_host = $12,
    nats_port = $13
WHERE id = $1 RETURNING *;

-- name: DeleteReplicasUpdatedBefore :exec
DELETE FROM replicas WHERE updated_at < $1;

-- name: UpsertReplicaQuotaCommitProtocol :exec
-- Records the workspace quota commit protocol that a replica implements.
-- Replicas from before the protocol record nothing, which reads as 0.
INSERT INTO site_configs (key, value)
VALUES (
	CONCAT('replica_quota_commit_protocol:', sqlc.arg(replica_id)::uuid),
	CAST(sqlc.arg(protocol)::integer AS text)
)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value
WHERE site_configs.value IS DISTINCT FROM EXCLUDED.value;

-- name: DeleteOrphanedReplicaQuotaCommitProtocols :exec
-- Deletes the recorded quota commit protocols of replicas whose rows are gone.
DELETE FROM site_configs
WHERE
	site_configs.key LIKE 'replica_quota_commit_protocol:%'
	AND NOT EXISTS (
		SELECT 1 FROM replicas
		WHERE site_configs.key = 'replica_quota_commit_protocol:' || replicas.id::text
	);

-- name: GetReplicaQuotaCommitProtocols :one
-- Summarizes the quota commit protocol of every replica that might still
-- commit workspace quota. A replica that recorded no protocol counts as 0.
-- Running primary replicas count even when they have stopped updating their
-- row, because a stalled replica can resume. A stopped replica marks itself
-- stopped before its process exits and may still finish a commit, so it
-- counts until stopped_after. Workspace proxies are not primary and never
-- commit quota, but a stopped proxy looks like a stopped coderd replica and
-- counts until stopped_after too.
SELECT
	COUNT(*) AS replicas,
	COALESCE(MIN(
		CASE WHEN site_configs.value ~ '^[0-9]{1,9}$' THEN site_configs.value::integer ELSE 0 END
	), 0)::integer AS min_protocol
FROM
	replicas
LEFT JOIN site_configs ON
	site_configs.key = 'replica_quota_commit_protocol:' || replicas.id::text
WHERE
	(replicas.stopped_at IS NULL AND replicas."primary")
	OR replicas.stopped_at > @stopped_after::timestamptz;
