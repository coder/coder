ALTER TABLE template_drafts
	DROP COLUMN closed_at,
	DROP COLUMN published_version_id,
	DROP COLUMN hand_edited,
	DROP COLUMN check_fingerprint,
	DROP COLUMN check_job_id;
