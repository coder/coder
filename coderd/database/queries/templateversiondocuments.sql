-- name: GetTemplateVersionDocumentsByTemplateVersionID :many
-- Returns the documents published by a template version, ordered by name
-- using byte order so that the order does not depend on the database
-- collation.
SELECT
	*
FROM
	template_version_documents
WHERE
	template_version_id = @template_version_id
ORDER BY
	name COLLATE "C" ASC;

-- name: InsertTemplateVersionDocuments :exec
INSERT INTO
	template_version_documents (template_version_id, name, content)
SELECT
	@template_version_id :: uuid,
	unnest(@names :: text[]),
	unnest(@contents :: text[]);
