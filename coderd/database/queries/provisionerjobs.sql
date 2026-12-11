-- Acquires the lock for a single job that isn't started, completed,
-- canceled, and that matches an array of provisioner types and an array of
-- job types. A caller that passes no job types acquires nothing.
--
-- SKIP LOCKED is used to jump over locked rows. This prevents
-- multiple provisioners from acquiring the same jobs. See:
-- https://www.postgresql.org/docs/9.5/sql-select.html#SQL-FOR-UPDATE-SHARE
-- name: AcquireProvisionerJob :one
UPDATE
	provisioner_jobs
SET
	started_at = @started_at,
	updated_at = @started_at,
	worker_id = @worker_id
WHERE
	id = (
		SELECT
			id
		FROM
			provisioner_jobs AS potential_job
		WHERE
			potential_job.started_at IS NULL
			AND potential_job.completed_at IS NULL
			AND potential_job.organization_id = @organization_id
			-- Ensure the caller has the correct provisioner.
			AND potential_job.provisioner = ANY(@types :: provisioner_type [ ])
			-- Ensure the caller accepts jobs of this type.
			AND potential_job.type = ANY(@job_types :: provisioner_job_type [ ])
			-- elsewhere, we use the tagset type, but here we use jsonb for backward compatibility
			-- they are aliases and the code that calls this query already relies on a different type
			AND provisioner_tagset_contains(@provisioner_tags :: jsonb, potential_job.tags :: jsonb)
		ORDER BY
			-- Ensure that human-initiated jobs are prioritized over prebuilds.
			potential_job.initiator_id = 'c42fdf75-3097-471c-8c33-fb52454d81c0'::uuid ASC,
			potential_job.created_at ASC
		FOR UPDATE
		SKIP LOCKED
		LIMIT
			1
	) RETURNING *;

-- name: GetProvisionerJobByID :one
SELECT
	*
FROM
	provisioner_jobs
WHERE
	id = $1;

-- name: GetProvisionerJobByIDForUpdate :one
-- Gets a single provisioner job by ID for update.
-- This is used to securely reap jobs that have been hung/pending for a long time.
SELECT
	*
FROM
	provisioner_jobs
WHERE
	id = $1
FOR UPDATE
SKIP LOCKED;

-- name: GetProvisionerJobByIDWithLock :one
-- Gets a provisioner job by ID with exclusive lock.
-- Blocks until the row is available for update.
SELECT
	*
FROM
	provisioner_jobs
WHERE
	id = $1
FOR UPDATE;

-- name: GetProvisionerJobsByIDs :many
-- Fetches provisioner jobs by their IDs without computing queue position or
-- queue size. Callers that do not need the queue position should prefer this
-- over GetProvisionerJobsByIDsWithQueuePosition, whose window functions over
-- pending jobs and provisioner daemons are comparatively expensive.
SELECT
	*
FROM
	provisioner_jobs
WHERE
	id = ANY(@ids :: uuid [ ])
ORDER BY
	created_at;

-- name: GetProvisionerJobsByIDsWithQueuePosition :many
WITH filtered_provisioner_jobs AS (
	-- Step 1: Filter provisioner_jobs
	SELECT
		id, created_at, tags, type
	FROM
		provisioner_jobs
	WHERE
		id = ANY(@ids :: uuid [ ]) -- Apply filter early to reduce dataset size before expensive JOIN
),
pending_jobs AS (
	-- Step 2: Extract only pending jobs
	SELECT
		id, initiator_id, created_at, tags, type
	FROM
		provisioner_jobs
	WHERE
		job_status = 'pending'
),
unique_daemon_tags AS (
	-- Daemons queue the same jobs only if they have the same tags and accept
	-- the same job types.
	SELECT DISTINCT tags, job_types FROM provisioner_daemons pd
	WHERE pd.last_seen_at IS NOT NULL
	  AND pd.last_seen_at >= (NOW() - (@stale_interval_ms::bigint || ' ms')::interval)
),
relevant_daemon_tags AS (
	-- tag_set numbers the tags, and queue the pairs of tags and job types, so
	-- that jobs can be joined and partitioned by a number instead of by jsonb.
	SELECT
		udt.tags,
		udt.job_types,
		DENSE_RANK() OVER (ORDER BY udt.tags) AS tag_set,
		DENSE_RANK() OVER (ORDER BY udt.tags, udt.job_types) AS queue
	FROM unique_daemon_tags udt
	WHERE EXISTS (
		SELECT 1 FROM filtered_provisioner_jobs fpj
		-- The job type only narrows the work here. ranked_jobs applies
		-- the rule.
		WHERE fpj.type = ANY(udt.job_types)
			AND provisioner_tagset_contains(udt.tags, fpj.tags)
	)
),
tag_matched_jobs AS (
	-- Match pending jobs against each tag set once, however many queues
	-- share it. provisioner_tagset_contains is plpgsql, which PostgreSQL
	-- cannot inline.
	SELECT
		pj.id, pj.initiator_id, pj.created_at, pj.type, dt.tag_set
	FROM
		pending_jobs pj
	INNER JOIN
		(SELECT DISTINCT tags, tag_set FROM relevant_daemon_tags) dt
	ON
		provisioner_tagset_contains(dt.tags, pj.tags)
),
ranked_jobs AS (
	-- Step 3: Rank only pending jobs based on provisioner availability
	SELECT
		tmj.id,
		tmj.created_at,
		ROW_NUMBER() OVER (PARTITION BY rdt.queue ORDER BY tmj.initiator_id = 'c42fdf75-3097-471c-8c33-fb52454d81c0'::uuid ASC, tmj.created_at ASC) AS queue_position,
		COUNT(*) OVER (PARTITION BY rdt.queue) AS queue_size
	FROM
		tag_matched_jobs tmj
	INNER JOIN
		relevant_daemon_tags rdt
	ON
		rdt.tag_set = tmj.tag_set
		AND tmj.type = ANY(rdt.job_types)
),
final_jobs AS (
	-- Step 4: Compute best queue position and max queue size per job
	SELECT
		fpj.id,
		fpj.created_at,
		COALESCE(MIN(rj.queue_position), 0) :: BIGINT AS queue_position, -- Best queue position across provisioners
		COALESCE(MAX(rj.queue_size), 0) :: BIGINT AS queue_size -- Max queue size across provisioners
	FROM
		filtered_provisioner_jobs fpj -- Use the pre-filtered dataset instead of full provisioner_jobs
			LEFT JOIN ranked_jobs rj
					ON fpj.id = rj.id -- Join with the ranking jobs CTE to assign a rank to each specified provisioner job.
	GROUP BY
		fpj.id, fpj.created_at
)
SELECT
	-- Step 5: Final SELECT with INNER JOIN provisioner_jobs
	fj.id,
	fj.created_at,
	sqlc.embed(pj),
	fj.queue_position,
	fj.queue_size
FROM
	final_jobs fj
		INNER JOIN provisioner_jobs pj
				ON fj.id = pj.id -- Ensure we retrieve full details from `provisioner_jobs`.
                                 -- JOIN with pj is required for sqlc.embed(pj) to compile successfully.
ORDER BY
	fj.created_at;

-- name: GetProvisionerJobsByOrganizationAndStatusWithQueuePositionAndProvisioner :many
WITH pending_jobs AS (
    SELECT
        id, initiator_id, created_at
    FROM
        provisioner_jobs
    WHERE
        started_at IS NULL
    AND
        canceled_at IS NULL
    AND
        completed_at IS NULL
    AND
        error IS NULL
),
queue_position AS (
    SELECT
        id,
        ROW_NUMBER() OVER (ORDER BY initiator_id = 'c42fdf75-3097-471c-8c33-fb52454d81c0'::uuid ASC, created_at ASC) AS queue_position
    FROM
        pending_jobs
),
queue_size AS (
	SELECT COUNT(*) AS count FROM pending_jobs
)
SELECT
	sqlc.embed(pj),
    COALESCE(qp.queue_position, 0) AS queue_position,
    COALESCE(qs.count, 0) AS queue_size,
	-- Use subquery to utilize ORDER BY in array_agg since it cannot be
	-- combined with FILTER.
	(
		SELECT
			-- Order for stable output.
			array_agg(pd.id ORDER BY pd.created_at ASC)::uuid[]
		FROM
			provisioner_daemons pd
		WHERE
			-- See AcquireProvisionerJob.
			pj.started_at IS NULL
			AND pj.organization_id = pd.organization_id
			AND pj.provisioner = ANY(pd.provisioners)
			AND pj.type = ANY(pd.job_types)
			AND provisioner_tagset_contains(pd.tags, pj.tags)
	) AS available_workers,
	-- Include template and workspace information.
	COALESCE(tv.name, '') AS template_version_name,
	t.id AS template_id,
	COALESCE(t.name, '') AS template_name,
	COALESCE(t.display_name, '') AS template_display_name,
	COALESCE(t.icon, '') AS template_icon,
	w.id AS workspace_id,
	COALESCE(w.name, '') AS workspace_name,
	-- Include the name of the provisioner_daemon associated to the job
	COALESCE(pd.name, '') AS worker_name,
	wb.transition as workspace_build_transition,
	-- Include the foundation of a foundation build job.
	f.id AS foundation_id,
	COALESCE(f.name, '') AS foundation_name
FROM
	provisioner_jobs pj
LEFT JOIN
	queue_position qp ON qp.id = pj.id
LEFT JOIN
	queue_size qs ON TRUE
LEFT JOIN
	workspace_builds wb ON wb.id = CASE WHEN pj.input ? 'workspace_build_id' THEN (pj.input->>'workspace_build_id')::uuid END
LEFT JOIN
	workspaces w ON (
		w.id = wb.workspace_id
		AND w.organization_id = pj.organization_id
	)
LEFT JOIN
	-- We should always have a template version, either explicitly or implicitly via workspace build.
	template_versions tv ON (
		tv.id = CASE WHEN pj.input ? 'template_version_id' THEN (pj.input->>'template_version_id')::uuid ELSE wb.template_version_id END
		AND tv.organization_id = pj.organization_id
	)
LEFT JOIN
	templates t ON (
		t.id = tv.template_id
		AND t.organization_id = pj.organization_id
	)
LEFT JOIN
	-- Join to get the daemon name corresponding to the job's worker_id
	provisioner_daemons pd ON pd.id = pj.worker_id
LEFT JOIN
	-- Join to get the foundation whose build the job runs.
	foundation_builds fb ON (
		fb.job_id = pj.id
		AND fb.organization_id = pj.organization_id
	)
LEFT JOIN
	foundations f ON (
		f.id = fb.foundation_id
		AND f.organization_id = pj.organization_id
	)
WHERE
	pj.organization_id = @organization_id::uuid
	AND (COALESCE(array_length(@ids::uuid[], 1), 0) = 0 OR pj.id = ANY(@ids::uuid[]))
	AND (COALESCE(array_length(@status::provisioner_job_status[], 1), 0) = 0 OR pj.job_status = ANY(@status::provisioner_job_status[]))
	AND (@tags::tagset = 'null'::tagset OR provisioner_tagset_contains(pj.tags::tagset, @tags::tagset))
	AND (@initiator_id::uuid = '00000000-0000-0000-0000-000000000000'::uuid OR pj.initiator_id = @initiator_id::uuid)
GROUP BY
	pj.id,
	qp.queue_position,
	qs.count,
	tv.name,
	t.id,
	t.name,
	t.display_name,
	t.icon,
	w.id,
	w.name,
	pd.name,
	wb.transition,
	f.id,
	f.name
ORDER BY
	pj.created_at DESC
LIMIT
	sqlc.narg('limit')::int;

-- name: GetProvisionerJobsCreatedAfter :many
SELECT * FROM provisioner_jobs WHERE created_at > $1;

-- name: InsertProvisionerJob :one
INSERT INTO
	provisioner_jobs (
		id,
		created_at,
		updated_at,
		organization_id,
		initiator_id,
		provisioner,
		storage_method,
		file_id,
		"type",
		"input",
		tags,
		trace_metadata,
		logs_overflowed
	)
VALUES
	($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING *;

-- name: UpdateProvisionerJobByID :exec
UPDATE
	provisioner_jobs
SET
	updated_at = $2
WHERE
	id = $1;

-- name: UpdateProvisionerJobWithCancelByID :exec
UPDATE
	provisioner_jobs
SET
	canceled_at = $2,
	completed_at = $3
WHERE
	id = $1;

-- name: UpdateProvisionerJobErrorCodeByID :exec
-- Writes the error code of a job and nothing else. NULL clears it.
UPDATE
	provisioner_jobs
SET
	error_code = sqlc.narg('error_code') :: text
WHERE
	id = @id :: uuid;

-- name: UpdateProvisionerJobWithCompleteByID :exec
UPDATE
	provisioner_jobs
SET
	updated_at = $2,
	completed_at = $3,
	error = $4,
	error_code = $5
WHERE
	id = $1;

-- name: UpdateProvisionerJobWithCompleteWithStartedAtByID :exec
UPDATE
	provisioner_jobs
SET
	updated_at = $2,
	completed_at = $3,
	error = $4,
	error_code = $5,
	started_at = $6
WHERE
	id = $1;

-- name: GetProvisionerJobsToBeReaped :many
WITH pending_requirements AS (
	-- Requirement sets of pending jobs past the ordinary timeout. Jobs that
	-- share an organization, provisioner type, job type, and tags have the
	-- same eligible daemons, and jobs usually share a few template tag sets,
	-- so distinct sets are far fewer than pending jobs. Checking daemon
	-- eligibility per set costs sets x daemons calls to the plpgsql
	-- provisioner_tagset_contains function, which Postgres cannot inline,
	-- instead of jobs x daemons.
	SELECT DISTINCT organization_id, provisioner, type, tags
	FROM provisioner_jobs
	WHERE job_status = 'pending'::provisioner_job_status
		AND updated_at < @pending_since
),
protected_requirements AS (
	SELECT pr.organization_id, pr.provisioner, pr.type, pr.tags
	FROM pending_requirements pr
	WHERE EXISTS (
		SELECT 1
		FROM provisioner_daemons pd
		WHERE pd.organization_id = pr.organization_id
			AND pr.provisioner = ANY(pd.provisioners)
			AND pr.type = ANY(pd.job_types)
			AND provisioner_tagset_contains(pd.tags::tagset, pr.tags::tagset)
			AND pd.last_seen_at >= @provisioner_seen_since::timestamptz
			-- The running leg lets builds longer than the window count as
			-- progress. Keep the legs as separate EXISTS so each is a range
			-- scan on provisioner_jobs_worker_id_organization_id_completed_at_idx.
			-- Keep in sync with HasProvisionerDaemonMakingProgress.
			AND (
				EXISTS (
					SELECT 1
					FROM provisioner_jobs wj
					WHERE wj.worker_id = pd.id
						AND wj.organization_id = pd.organization_id
						AND wj.completed_at >= @provisioner_progress_since::timestamptz
				)
				OR EXISTS (
					SELECT 1
					FROM provisioner_jobs wj
					WHERE wj.worker_id = pd.id
						AND wj.organization_id = pd.organization_id
						AND wj.completed_at IS NULL
						AND wj.updated_at >= @hung_since
				)
			)
	)
)
SELECT
	pj.*
FROM
	provisioner_jobs pj
WHERE
	(
		-- If the job has not been started before @pending_since, reap it.
		pj.updated_at < @pending_since
		AND pj.started_at IS NULL
		AND pj.completed_at IS NULL
		-- Unless it is pending and an eligible provisioner is online and
		-- making progress.
		AND NOT (
			pj.job_status = 'pending'::provisioner_job_status
			AND EXISTS (
				SELECT 1
				FROM protected_requirements pr
				WHERE pr.organization_id = pj.organization_id
					AND pr.provisioner = pj.provisioner
					AND pr.type = pj.type
					AND pr.tags = pj.tags
			)
		)
	)
	OR
	(
		-- If the job has been started but not completed before @hung_since, reap it.
		pj.updated_at < @hung_since
		AND pj.started_at IS NOT NULL
		AND pj.completed_at IS NULL
		-- Unless it is the job of an Apply or a Destroy of a foundation,
		-- which is left to its provisioner. Keep in sync with
		-- leftToProvisioner in coderd/jobreaper/detector.go.
		AND NOT (
			pj.type = 'foundation_build'::provisioner_job_type
			AND EXISTS (
				SELECT 1
				FROM foundation_builds fb
				WHERE fb.job_id = pj.id
					AND fb.action IN ('apply'::foundation_build_action, 'destroy'::foundation_build_action)
			)
		)
	)
-- To avoid repeatedly attempting to reap the same jobs, we randomly order and limit to @max_jobs.
ORDER BY random()
LIMIT @max_jobs;

-- name: HasProvisionerDaemonMakingProgress :one
-- Returns true when any of the given daemons is making progress, using the
-- progress rule from GetProvisionerJobsToBeReaped (keep the two in sync). It
-- does not check heartbeat or eligibility, so callers must pass only online,
-- eligible daemons.
SELECT EXISTS (
	SELECT 1
	FROM provisioner_daemons pd
	WHERE pd.id = ANY(@daemon_ids::uuid[])
		AND (
			EXISTS (
				SELECT 1
				FROM provisioner_jobs wj
				WHERE wj.worker_id = pd.id
					AND wj.organization_id = pd.organization_id
					AND wj.completed_at >= @provisioner_progress_since::timestamptz
			)
			OR EXISTS (
				SELECT 1
				FROM provisioner_jobs wj
				WHERE wj.worker_id = pd.id
					AND wj.organization_id = pd.organization_id
					AND wj.completed_at IS NULL
					AND wj.updated_at >= @hung_since::timestamptz
			)
		)
)::bool AS making_progress;

-- name: InsertProvisionerJobTimings :many
INSERT INTO provisioner_job_timings (job_id, started_at, ended_at, stage, source, action, resource)
SELECT
    @job_id::uuid AS provisioner_job_id,
    unnest(@started_at::timestamptz[]),
    unnest(@ended_at::timestamptz[]),
    unnest(@stage::provisioner_job_timing_stage[]),
    unnest(@source::text[]),
    unnest(@action::text[]),
    unnest(@resource::text[])
RETURNING *;

-- name: GetProvisionerJobTimingsByJobID :many
SELECT * FROM provisioner_job_timings
WHERE job_id = $1
ORDER BY started_at ASC;
