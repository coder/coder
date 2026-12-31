INSERT INTO template_version_documents (template_version_id, name, content)
SELECT tv.id, 'RDP.md', '# Remote desktop'
FROM (SELECT id FROM template_versions ORDER BY created_at, id LIMIT 1) AS tv;
