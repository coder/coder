CREATE TABLE template_version_documents (
    template_version_id uuid NOT NULL REFERENCES template_versions(id) ON DELETE CASCADE,
    name text NOT NULL,
    content text NOT NULL,
    PRIMARY KEY (template_version_id, name)
);

COMMENT ON TABLE template_version_documents IS 'Markdown documents published from the root of a template version source archive, excluding README.md. Rows exist only when the README.md front matter of the version sets coder_publish_root_markdown to true when the version is created.';
