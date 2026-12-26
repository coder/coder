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
	updated_at = @updated_at
WHERE
	chat_id = @chat_id
	AND proposal_file_id IS NOT DISTINCT FROM sqlc.narg('expected_proposal_file_id') :: uuid
RETURNING *;

-- name: ResolveTemplateDraftProposal :one
-- Accepts or rejects the waiting proposal. No row is returned when no
-- proposal waits.
UPDATE
	template_drafts
SET
	accepted_file_id = CASE
		WHEN @accept :: boolean THEN proposal_file_id
		ELSE accepted_file_id
	END,
	proposal_file_id = NULL,
	updated_at = @updated_at
WHERE
	chat_id = @chat_id
	AND proposal_file_id IS NOT NULL
RETURNING *;

-- name: GetNewestTemplateDraftCheckJobID :one
-- Returns the import job of the newest check that ran on the given files of
-- a template. A check runs in a hidden version, and its job holds the
-- archive it ran on.
SELECT
	provisioner_jobs.id
FROM
	template_versions
JOIN
	provisioner_jobs ON provisioner_jobs.id = template_versions.job_id
WHERE
	template_versions.template_id = @template_id :: uuid
	AND template_versions.hidden
	AND provisioner_jobs.file_id = @file_id :: uuid
ORDER BY
	provisioner_jobs.created_at DESC
LIMIT 1;
