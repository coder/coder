INSERT INTO template_draft_checks (job_id, chat_id, created_at)
SELECT
    tv.job_id, d.chat_id, now()
FROM
    template_drafts d
    JOIN template_versions tv ON tv.id = d.base_version_id
LIMIT 1;
