-- name: InsertTemplateDraft :one
INSERT INTO
	template_drafts (
		chat_id,
		template_id,
		base_version_id,
		accepted_file_id,
		created_at,
		updated_at
	)
VALUES
	(@chat_id, @template_id, @base_version_id, @accepted_file_id, @created_at, @created_at)
RETURNING *;

-- name: GetTemplateDraftByChatID :one
SELECT
	*
FROM
	template_drafts
WHERE
	chat_id = @chat_id;

-- name: SetTemplateDraftProposal :one
-- Stores a proposal only when the draft still holds the proposal the caller
-- read, which is NULL when the caller expects none to wait. No row is
-- returned when another writer changed it first.
UPDATE
	template_drafts
SET
	proposal_file_id = @proposal_file_id :: uuid,
	proposal_summary = @proposal_summary,
	updated_at = @updated_at
WHERE
	chat_id = @chat_id
	AND proposal_file_id IS NOT DISTINCT FROM sqlc.narg('expected_proposal_file_id') :: uuid
	AND closed_at IS NULL
RETURNING *;

-- name: ResolveTemplateDraftProposal :one
-- Accepts or rejects the waiting proposal. No row is returned when no
-- proposal waits. A proposal holds one summary on each line, one for every
-- edit that was made to it.
UPDATE
	template_drafts
SET
	accepted_file_id = CASE
		WHEN @accept :: boolean THEN proposal_file_id
		ELSE accepted_file_id
	END,
	proposal_file_id = NULL,
	accepted_summaries = CASE
		WHEN @accept :: boolean AND proposal_summary <> '' THEN accepted_summaries || string_to_array(proposal_summary, E'\n')
		ELSE accepted_summaries
	END,
	proposal_summary = '',
	accepted_proposals = accepted_proposals + CASE
		WHEN @accept :: boolean THEN 1
		ELSE 0
	END,
	updated_at = @updated_at
WHERE
	chat_id = @chat_id
	AND proposal_file_id IS NOT NULL
	AND closed_at IS NULL
RETURNING *;

-- name: SetTemplateDraftAcceptedFiles :one
-- Stores files the user edited by hand as the accepted files. It applies
-- only when the draft still holds the accepted files the caller read and no
-- proposal waits. No row is returned otherwise.
UPDATE
	template_drafts
SET
	accepted_file_id = @accepted_file_id :: uuid,
	hand_edited = true,
	updated_at = @updated_at
WHERE
	chat_id = @chat_id
	AND accepted_file_id = @expected_accepted_file_id :: uuid
	AND proposal_file_id IS NULL
	AND closed_at IS NULL
RETURNING *;

-- name: SetTemplateDraftCheck :exec
-- Records the newest check and the fingerprint of the files it runs on.
UPDATE
	template_drafts
SET
	check_job_id = @check_job_id :: uuid,
	check_fingerprint = @check_fingerprint,
	updated_at = @updated_at
WHERE
	chat_id = @chat_id;

-- name: ClearTemplateDraftHandEdited :exec
UPDATE
	template_drafts
SET
	hand_edited = false
WHERE
	chat_id = @chat_id;

-- name: CloseTemplateDraft :one
-- Closes the draft once it is published. No row is returned when it was
-- already closed.
UPDATE
	template_drafts
SET
	published_version_id = @published_version_id :: uuid,
	closed_at = @closed_at :: timestamptz,
	updated_at = @closed_at :: timestamptz
WHERE
	chat_id = @chat_id
	AND closed_at IS NULL
RETURNING *;

-- name: InsertTemplateDraftCheck :exec
INSERT INTO
	template_draft_checks (job_id, chat_id, created_at)
VALUES
	(@job_id, @chat_id, @created_at);

-- name: GetTemplateWritingSessionsForTelemetry :many
-- One row per template writing session, with counts only. Error text is
-- left out because it can quote the template. The error code of a failed
-- check says what kind of failure it was.
SELECT
	d.chat_id,
	d.template_id,
	d.created_at,
	d.accepted_proposals,
	d.published_version_id,
	(
		SELECT
			COUNT(*)
		FROM
			chat_messages m
		WHERE
			m.chat_id = d.chat_id
			AND m.role = 'user'
	) :: bigint AS prompts,
	COUNT(pj.id) FILTER (
		WHERE
			pj.completed_at IS NOT NULL
			AND COALESCE(pj.error, '') = ''
	) :: bigint AS checks_passed,
	COUNT(pj.id) FILTER (
		WHERE
			COALESCE(pj.error, '') <> ''
	) :: bigint AS checks_failed,
	COALESCE(
		ARRAY_AGG(DISTINCT COALESCE(NULLIF(pj.error_code, ''), 'unknown')) FILTER (
			WHERE
				COALESCE(pj.error, '') <> ''
		),
		'{}'
	) :: text [] AS check_error_kinds
FROM
	template_drafts d
	LEFT JOIN template_draft_checks c ON c.chat_id = d.chat_id
	LEFT JOIN provisioner_jobs pj ON pj.id = c.job_id
WHERE
	-- A session is reported again each time its draft changes, so a long
	-- session is not left with the counts of its first hour.
	d.updated_at > @updated_after
GROUP BY
	d.chat_id;

-- name: GetTemplateDraftCheckJobIDsCreatedAfter :many
SELECT
	job_id
FROM
	template_draft_checks
WHERE
	created_at > @created_after;

-- name: GetNewestTemplateDraftCheckJobID :one
-- Returns the import job of the newest check that a draft ran on the given
-- files. A check runs in a hidden version, and its job holds the archive it
-- ran on. A check that another draft ran on the same files is left out, so
-- every draft has to pass its own check before it can be published.
SELECT
	provisioner_jobs.id
FROM
	template_draft_checks
JOIN
	provisioner_jobs ON provisioner_jobs.id = template_draft_checks.job_id
JOIN
	template_versions ON template_versions.job_id = provisioner_jobs.id
WHERE
	template_draft_checks.chat_id = @chat_id :: uuid
	AND template_versions.template_id = @template_id :: uuid
	AND template_versions.hidden
	AND provisioner_jobs.file_id = @file_id :: uuid
ORDER BY
	provisioner_jobs.created_at DESC
LIMIT 1;
