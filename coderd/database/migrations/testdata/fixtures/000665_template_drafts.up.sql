INSERT INTO template_drafts (chat_id, template_id, base_version_id, accepted_file_id, created_at, updated_at)
SELECT
    c.id, v.template_id, v.id, v.file_id, now(), now()
FROM
    (SELECT id FROM chats ORDER BY created_at, id LIMIT 1) AS c,
    (
        SELECT tv.id, tv.template_id, pj.file_id
        FROM template_versions tv
        JOIN provisioner_jobs pj ON pj.id = tv.job_id
        JOIN files f ON f.id = pj.file_id
        WHERE tv.template_id IS NOT NULL
        ORDER BY tv.created_at, tv.id
        LIMIT 1
    ) AS v;
