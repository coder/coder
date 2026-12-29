ALTER TABLE template_drafts
	ADD COLUMN check_job_id uuid REFERENCES provisioner_jobs (id) ON DELETE SET NULL,
	ADD COLUMN check_fingerprint text NOT NULL DEFAULT '',
	ADD COLUMN hand_edited boolean NOT NULL DEFAULT false,
	ADD COLUMN published_version_id uuid REFERENCES template_versions (id) ON DELETE SET NULL,
	ADD COLUMN closed_at timestamp with time zone;

COMMENT ON COLUMN template_drafts.check_job_id IS 'The import job of the newest check on this draft.';
COMMENT ON COLUMN template_drafts.check_fingerprint IS 'Fingerprint of the files the newest check ran on. Only files with this fingerprint may be published, and only when the check passed.';
COMMENT ON COLUMN template_drafts.hand_edited IS 'True after the user changed the accepted files directly, until the agent has read the files again.';
COMMENT ON COLUMN template_drafts.published_version_id IS 'The template version this draft was published as.';
COMMENT ON COLUMN template_drafts.closed_at IS 'Set when the draft is published. A closed draft cannot change.';
